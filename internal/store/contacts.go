package store

import (
	"context"
	"fmt"
	"math"
	"sort"
	"strings"
	"time"
)

// This file is the recipient autocomplete read (026, SPEC §12.5): a prefix
// match over the addresses table, ranked by the network of sent and received
// mail and decayed by how long ago each address was last seen. It is a pure read
// of the cache — received addresses were already filtered to exclude junk and
// trash at ingest (addressDirection) — and never dials.

// ContactLimit is the most autocomplete results a query returns (SPEC §12.5).
const ContactLimit = 10

// contactHalfLifeDays is the age at which a contact's weight halves. A concrete,
// monotonic decay keeps ranking stable and testable: an address last seen now
// scores its full weight, one a half-life old scores half, and so on.
const contactHalfLifeDays = 90

// Contact is one autocomplete result: the display name, the address, and the
// score the ranking used (so a test can pin the order without recomputing it).
type Contact struct {
	Name  string
	Addr  string
	Score float64
}

// Contacts returns up to ContactLimit addresses whose name or address starts
// with q, ranked by (3×sent + recv) decayed by the age of last_seen against now.
// An empty or whitespace-only query returns an empty list. The match is a plain
// prefix on either field, so "ann" finds both "Ann Lee" and "ann@example.com".
func (c *Cache) Contacts(ctx context.Context, q string, now time.Time, limit int) ([]Contact, error) {
	q = strings.TrimSpace(q)
	if q == "" {
		return []Contact{}, nil
	}

	if limit <= 0 {
		limit = ContactLimit
	}

	// LIKE with a literal prefix; the escape character is backslash so a user
	// query containing '%' or '_' matches literally rather than as a wildcard.
	pattern := escapeLike(q) + "%"

	rows, err := c.db.QueryContext(ctx, `
		SELECT addr, name, sent_count, recv_count, last_seen
		FROM addresses
		WHERE addr LIKE ? ESCAPE '\' OR name LIKE ? ESCAPE '\'
		LIMIT 200`, pattern, pattern)
	if err != nil {
		return nil, fmt.Errorf("store: contacts query: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make([]Contact, 0, limit)

	for rows.Next() {
		var (
			addr     string
			name     string
			sent     int
			recv     int
			lastSeen int64
		)

		if err := rows.Scan(&addr, &name, &sent, &recv, &lastSeen); err != nil {
			return nil, fmt.Errorf("store: scan contact: %w", err)
		}

		score := contactScore(sent, recv, time.Unix(lastSeen, 0).UTC(), now)
		out = append(out, Contact{Name: name, Addr: addr, Score: score})
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: contacts rows: %w", err)
	}

	sort.SliceStable(out, func(i, j int) bool {
		if out[i].Score == out[j].Score {
			return out[i].Addr < out[j].Addr
		}

		return out[i].Score > out[j].Score
	})

	if len(out) > limit {
		out = out[:limit]
	}

	return out, nil
}

// contactScore is (3×sent + recv) halved for every contactHalfLifeDays the
// address has gone unseen. A future or equal last_seen counts as age zero.
func contactScore(sent, recv int, lastSeen, now time.Time) float64 {
	weight := float64(3*sent + recv)

	ageDays := now.Sub(lastSeen).Hours() / 24
	if ageDays < 0 {
		ageDays = 0
	}

	return weight * math.Pow(0.5, ageDays/contactHalfLifeDays)
}

// escapeLike backslash-escapes the LIKE metacharacters so a query is treated as
// a literal prefix (paired with ESCAPE '\').
func escapeLike(s string) string {
	replacer := strings.NewReplacer(`\`, `\\`, `%`, `\%`, `_`, `\_`)

	return replacer.Replace(s)
}
