package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"velo/internal/thread"
)

// This file owns the lookup helpers search needs (029, SPEC §11.2): whether the
// cache holds every header, which folder names reach junk or trash, and
// resolving a stale (merged) thread key to its conversation's current key.
//
// Matching itself is not here: ListThreads/ListMessages execute a
// SearchPredicate embedded beside the pending filter, so search rows, ordering,
// paging and folder chips are identical to a list's (029 plan §1).

// BackfillComplete reports whether every folder's headers are all cached. A
// failed STATUS stores a zero total, so a zero over cached mail is unknown and
// only a finished cursor counts.
func (c *Cache) BackfillComplete(ctx context.Context) (bool, error) {
	var complete bool

	err := c.db.QueryRowContext(ctx, `
		SELECT NOT EXISTS (
			SELECT 1 FROM folders f
			WHERE f.oldest_synced_uid <> 1
			  AND (f.total > 0 OR EXISTS (SELECT 1 FROM messages m WHERE m.folder_id = f.id)))`).
		Scan(&complete)
	if err != nil {
		return false, fmt.Errorf("store: backfill complete: %w", err)
	}

	return complete, nil
}

// LabelsReachJunkTrash reports whether any of the given folder names (the
// query's positive `label:` scopes) is a cached folder whose role is junk or
// trash (029 review B2). The api resolves a `label:`/`in:<name>` scope onto a
// folder here, after opening the cache, because the search package is pure and
// knows no roles: without this a `label:Junk` search would match its rows while
// the display aggregate still excluded them, answering a nonzero total with an
// empty page (SPEC §11.1: `label:` means the same as the folder views).
//
// Names compare exactly, case-insensitively, exactly as the compiled scope
// predicate compares them.
func (c *Cache) LabelsReachJunkTrash(ctx context.Context, labels []string) (bool, error) {
	if len(labels) == 0 {
		return false, nil
	}

	placeholders := make([]string, 0, len(labels))
	args := make([]any, 0, len(labels)+2)

	for _, l := range labels {
		placeholders = append(placeholders, "?")
		args = append(args, strings.ToLower(l))
	}

	args = append(args, RoleJunk, RoleTrash)

	q := `SELECT 1 FROM folders WHERE lower(name) IN (` + strings.Join(placeholders, ", ") +
		`) AND role IN (?, ?) LIMIT 1`

	var one int

	err := c.db.QueryRowContext(ctx, q, args...).Scan(&one)
	switch {
	case errors.Is(err, sql.ErrNoRows):
		return false, nil
	case err != nil:
		return false, fmt.Errorf("store: label roles: %w", err)
	}

	return true, nil
}

// CanonicalThreadKey resolves key to the conversation's current key, or
// reports ok=false when nothing in this user's cache matches (SPEC §10, §14.1).
//
// A key that is still a live threads.key resolves to itself. A stale key is the
// key a merged conversation used to carry: a merge re-points the losing
// conversation's refs to the winner and deletes the loser's row, so the old key
// is no longer in threads but the Message-ID it hashed is in thread_refs. The
// stale case therefore streams thread_refs and hashes each ref with thread.Key;
// it runs once per stale bookmark, never on the list path, and is bounded by the
// user's thread_refs count (one row per distinct Message-ID).
func (c *Cache) CanonicalThreadKey(ctx context.Context, key string) (string, bool, error) {
	if key == "" {
		return "", false, nil
	}

	var current string

	err := c.db.QueryRowContext(ctx, `SELECT key FROM threads WHERE key = ?`, key).Scan(&current)
	switch {
	case err == nil:
		return current, true, nil
	case !errors.Is(err, sql.ErrNoRows):
		return "", false, fmt.Errorf("store: canonical thread key: %w", err)
	}

	rows, err := c.db.QueryContext(ctx, `
		SELECT r.ref_id, t.key FROM thread_refs r JOIN threads t ON t.id = r.thread_id`)
	if err != nil {
		return "", false, fmt.Errorf("store: canonical thread key: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			refID     string
			threadKey string
		)

		if err := rows.Scan(&refID, &threadKey); err != nil {
			return "", false, fmt.Errorf("store: scan thread ref: %w", err)
		}

		if thread.Key(refID) == key {
			return threadKey, true, nil
		}
	}

	if err := rows.Err(); err != nil {
		return "", false, fmt.Errorf("store: canonical thread key: %w", err)
	}

	return "", false, nil
}
