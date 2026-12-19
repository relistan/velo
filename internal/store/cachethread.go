package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"
	"time"
)

// sqlThreadByRef and sqlThreadCount are the hot thread-read statements (plan
// 3.1), hoisted so the cache reuses the parsed program; the store index issues
// ThreadByRef once per ingested message.
const (
	sqlThreadByRef = `
		SELECT t.id, t.key, t.subject_norm, t.last_date, t.message_count
		FROM thread_refs r JOIN threads t ON t.id = r.thread_id
		WHERE r.ref_id = ?`

	sqlThreadCount = `SELECT count(*) FROM threads`

	sqlFTSCount = `SELECT count(*) FROM message_fts WHERE message_fts MATCH ?`
)

// ThreadByRef returns the thread a Message-ID maps to through thread_refs, if
// any. It is the store-backed thread.Index's ByRef (plan 2.7).
func (c *Cache) ThreadByRef(ctx context.Context, refID string) (Thread, bool, error) {
	st, err := c.prepared(ctx, sqlThreadByRef)
	if err != nil {
		return Thread{}, false, fmt.Errorf("store: thread by ref: %w", err)
	}

	t, err := scanThread(st.QueryRowContext(ctx, refID))
	if errors.Is(err, sql.ErrNoRows) {
		return Thread{}, false, nil
	}

	if err != nil {
		return Thread{}, false, fmt.Errorf("store: thread by ref: %w", err)
	}

	return t, true, nil
}

// NewestThreadBySubjectParticipant returns the newest thread whose normalized
// subject matches, that shares one of the participants, and whose last activity
// is not before since. Ties go to the greater id. Participants are matched
// against each message's from_addr and its to_json/cc_json addresses, so no
// participants table is needed (plan 2.7, SPEC §10 rule 5).
func (c *Cache) NewestThreadBySubjectParticipant(
	ctx context.Context, subjectNorm string, participants []string, since time.Time,
) (Thread, bool, error) {
	participants = normalizeParticipants(participants)
	if len(participants) == 0 || subjectNorm == "" {
		return Thread{}, false, nil
	}

	args := make([]any, 0, 2+3*len(participants))
	args = append(args, subjectNorm, since.Unix())

	for _, p := range participants {
		args = append(args, p)
	}

	// The same participant list feeds three IN(...) groups.
	for range 2 {
		for _, p := range participants {
			args = append(args, p)
		}
	}

	st, err := c.prepared(ctx, newestThreadSQL(len(participants)))
	if err != nil {
		return Thread{}, false, fmt.Errorf("store: newest thread by subject: %w", err)
	}

	row := st.QueryRowContext(ctx, args...)

	t, err := scanThread(row)
	if errors.Is(err, sql.ErrNoRows) {
		return Thread{}, false, nil
	}

	if err != nil {
		return Thread{}, false, fmt.Errorf("store: newest thread by subject: %w", err)
	}

	return t, true, nil
}

// newestThreadSQL returns the statement text for a participant IN(...) group of
// n entries; each distinct n is a distinct prepared statement key.
func newestThreadSQL(n int) string {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", n), ",")

	return `
		SELECT t.id, t.key, t.subject_norm, t.last_date, t.message_count
		FROM threads t
		WHERE t.subject_norm = ?
		  AND t.last_date >= ?
		  AND EXISTS (
			SELECT 1 FROM messages m
			WHERE m.thread_id = t.id AND (
				lower(m.from_addr) IN (` + placeholders + `)
				OR EXISTS (
					SELECT 1 FROM json_each(CASE WHEN json_valid(m.to_json) THEN m.to_json ELSE '[]' END) j
					WHERE lower(COALESCE(json_extract(j.value, '$.addr'), '')) IN (` + placeholders + `))
				OR EXISTS (
					SELECT 1 FROM json_each(CASE WHEN json_valid(m.cc_json) THEN m.cc_json ELSE '[]' END) j
					WHERE lower(COALESCE(json_extract(j.value, '$.addr'), '')) IN (` + placeholders + `))
			)
		)
		ORDER BY t.last_date DESC, t.id DESC
		LIMIT 1`
}

// ThreadCount returns the number of live thread rows. It is the store-backed
// index's LiveThreads for the corpus re-run.
func (c *Cache) ThreadCount(ctx context.Context) (int, error) {
	st, err := c.prepared(ctx, sqlThreadCount)
	if err != nil {
		return 0, fmt.Errorf("store: count threads: %w", err)
	}

	var n int

	if err := st.QueryRowContext(ctx).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count threads: %w", err)
	}

	return n, nil
}

// scanThread reads one thread row from a query.
func scanThread(s interface{ Scan(...any) error }) (Thread, error) {
	var (
		t        Thread
		lastDate int64
	)

	if err := s.Scan(&t.ID, &t.Key, &t.SubjectNorm, &lastDate, &t.MessageCount); err != nil {
		return Thread{}, err
	}

	t.LastDate = time.Unix(lastDate, 0).UTC()

	return t, nil
}

// normalizeParticipants lowercases, trims, de-duplicates and drops empty
// participant addresses.
func normalizeParticipants(participants []string) []string {
	seen := make(map[string]struct{}, len(participants))

	out := make([]string, 0, len(participants))

	for _, p := range participants {
		p = strings.ToLower(strings.TrimSpace(p))
		if p == "" {
			continue
		}

		if _, ok := seen[p]; ok {
			continue
		}

		seen[p] = struct{}{}

		out = append(out, p)
	}

	return out
}

// FTSCount returns how many messages match a raw FTS query. It is a test and
// diagnostic hook over the index; the search API (029) builds richer queries.
func (c *Cache) FTSCount(ctx context.Context, match string) (int, error) {
	st, err := c.prepared(ctx, sqlFTSCount)
	if err != nil {
		return 0, fmt.Errorf("store: fts count: %w", err)
	}

	var n int

	if err := st.QueryRowContext(ctx, match).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: fts count: %w", err)
	}

	return n, nil
}
