package store

import (
	"context"
	"database/sql"
	"fmt"
	"time"
)

// This file holds the two limits on cached bodies (SPEC §9.2, "metadata
// outranks bytes"): body_disk_mb and body_days. Both remove only bodies rows,
// never headers, threads or parts, and both return the message to body_state
// none. The bodies delete trigger keeps the header terms in the search index.

// Eviction reports what EvictBodies removed.
type Eviction struct {
	Count int
	// Newest is the latest internal date among the evicted bodies' messages,
	// zero when none were evicted.
	Newest time.Time
}

// EvictBodies holds cached bodies to maxBytes of text and raw MIME. Over it,
// they go oldest first (internal_date, then rowid) until nine tenths of maxBytes
// remain, so the scan of every body is paid once per tenth of the cap. keep,
// when non-zero, names a message whose body is spared. A non-positive maxBytes
// evicts every other body.
func (c *Cache) EvictBodies(ctx context.Context, maxBytes, keep int64) (Eviction, error) {
	if c.bodiesWithin(maxBytes) {
		return Eviction{}, nil
	}

	candidates, total, err := c.bodiesByAge(ctx)
	if err != nil {
		return Eviction{}, err
	}

	if total <= maxBytes {
		c.setBodyBytes(total)

		return Eviction{}, nil
	}

	target := maxBytes - maxBytes/10

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return Eviction{}, fmt.Errorf("store: begin eviction: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var out Eviction

	for _, cand := range candidates {
		if total <= target {
			break
		}

		if cand.rowid == keep {
			continue
		}

		if err := dropBody(ctx, tx, cand.rowid); err != nil {
			return Eviction{}, err
		}

		total -= cand.size
		out.Count++
		out.Newest = time.Unix(cand.internalDate, 0).UTC()
	}

	if err := tx.Commit(); err != nil {
		return Eviction{}, fmt.Errorf("store: commit eviction: %w", err)
	}

	c.setBodyBytes(total)

	if out.Count > 0 {
		c.log.Info("store: cache bodies evicted", "user_hash", c.hash.prefix(), "count", out.Count)
	}

	return out, nil
}

// EvictBodiesBefore removes the cached bodies of messages whose internal date is
// before cutoff, returning how many went.
func (c *Cache) EvictBodiesBefore(ctx context.Context, cutoff time.Time) (int, error) {
	// CROSS JOIN makes the few bodies drive the query, not every message.
	const expired = `SELECT b.message_rowid FROM bodies b
		CROSS JOIN messages m ON m.id = b.message_rowid WHERE m.internal_date < ?`

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: begin expiry: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx,
		`UPDATE messages SET body_state = ? WHERE id IN (`+expired+`)`,
		BodyStateNone, cutoff.Unix()); err != nil {
		return 0, fmt.Errorf("store: expire bodies: %w", err)
	}

	res, err := tx.ExecContext(ctx,
		`DELETE FROM bodies WHERE message_rowid IN (`+expired+`)`, cutoff.Unix())
	if err != nil {
		return 0, fmt.Errorf("store: expire bodies: %w", err)
	}

	n, err := res.RowsAffected()
	if err != nil {
		return 0, fmt.Errorf("store: expire bodies: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: commit expiry: %w", err)
	}

	if n > 0 {
		c.log.Info("store: cache bodies expired", "user_hash", c.hash.prefix(), "count", n)
	}

	return int(n), nil
}

type bodyCandidate struct {
	rowid        int64
	size         int64
	internalDate int64
}

// bodiesByAge lists every cached body oldest first, with their total size.
func (c *Cache) bodiesByAge(ctx context.Context) ([]bodyCandidate, int64, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT b.message_rowid,
		       COALESCE(length(CAST(b.text AS BLOB)), 0) + COALESCE(length(b.mime), 0),
		       m.internal_date
		FROM bodies b
		JOIN messages m ON m.id = b.message_rowid
		ORDER BY m.internal_date ASC, b.message_rowid ASC`)
	if err != nil {
		return nil, 0, fmt.Errorf("store: list bodies for eviction: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var (
		out   []bodyCandidate
		total int64
	)

	for rows.Next() {
		var cand bodyCandidate
		if err := rows.Scan(&cand.rowid, &cand.size, &cand.internalDate); err != nil {
			return nil, 0, fmt.Errorf("store: scan body size: %w", err)
		}

		out = append(out, cand)
		total += cand.size
	}

	if err := rows.Err(); err != nil {
		return nil, 0, fmt.Errorf("store: list bodies for eviction: %w", err)
	}

	return out, total, nil
}

// dropBody deletes one body and returns its message to body_state none.
func dropBody(ctx context.Context, tx *sql.Tx, rowid int64) error {
	if _, err := tx.ExecContext(ctx, `DELETE FROM bodies WHERE message_rowid = ?`, rowid); err != nil {
		return fmt.Errorf("store: evict body: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE messages SET body_state = ? WHERE id = ?`, BodyStateNone, rowid); err != nil {
		return fmt.Errorf("store: evict body: %w", err)
	}

	return nil
}

func (c *Cache) bodiesWithin(maxBytes int64) bool {
	c.bodyMu.Lock()
	defer c.bodyMu.Unlock()

	return c.bodyKnown && c.bodyBytes <= maxBytes
}

func (c *Cache) setBodyBytes(n int64) {
	c.bodyMu.Lock()
	defer c.bodyMu.Unlock()

	c.bodyBytes, c.bodyKnown = n, true
}

func (c *Cache) noteBodyWrite(n int) {
	c.bodyMu.Lock()
	defer c.bodyMu.Unlock()

	c.bodyBytes += int64(n)
}
