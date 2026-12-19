package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"strings"

	"velo/internal/thread"
)

// This file owns the write and lookup helpers the search execution pass needs
// (029, SPEC §11.2): storing a hit's bounded body text without disturbing a
// cached raw message, the cached-UID set of a folder, and resolving a stale
// (merged) thread key to its conversation's current key.
//
// Matching itself is not here: ListThreads/ListMessages execute a
// SearchPredicate embedded beside the pending filter, so search rows, ordering,
// paging and folder chips are identical to a list's (029 plan §1).

// PutSearchText stores a message's bounded body text and snippet, re-indexing
// its FTS row through the bodies triggers so a local query matches the message
// afterwards (029 plan §2.3). It never erases a cached raw message: an existing
// bodies.mime is left untouched, and a body_state of full is not downgraded to
// text (a hit that happens to be cached in full stays openable). The message row
// must exist.
func (c *Cache) PutSearchText(ctx context.Context, messageRowID int64, text, snippet string) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: put search text: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	// The upsert only writes text, so a deflated raw message in mime survives;
	// the bodies triggers re-index the message with this text.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO bodies (message_rowid, text) VALUES (?, ?)
		ON CONFLICT(message_rowid) DO UPDATE SET text = excluded.text`,
		messageRowID, text); err != nil {
		return fmt.Errorf("store: put search text: %w", err)
	}

	res, err := tx.ExecContext(ctx, `
		UPDATE messages
		SET body_state = CASE WHEN body_state = ? THEN body_state ELSE ? END,
		    snippet = ?
		WHERE id = ?`, BodyStateFull, BodyStateText, snippet, messageRowID)
	if err != nil {
		return fmt.Errorf("store: put search text: %w", err)
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: put search text %d: %w", messageRowID, ErrNotFound)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: put search text: %w", err)
	}

	return nil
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

// CachedUIDSet returns the set of UIDs cached for a folder, so the search pass
// fetches only messages the cache has never seen (029 plan §1).
func (c *Cache) CachedUIDSet(ctx context.Context, folderID int64) (map[uint32]struct{}, error) {
	rows, err := c.db.QueryContext(ctx, `SELECT uid FROM messages WHERE folder_id = ?`, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: cached uid set: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make(map[uint32]struct{})

	for rows.Next() {
		var uid uint32
		if err := rows.Scan(&uid); err != nil {
			return nil, fmt.Errorf("store: scan cached uid: %w", err)
		}

		out[uid] = struct{}{}
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: cached uid set: %w", err)
	}

	return out, nil
}

// CachedMissingText returns the folder's cached messages that still have no
// searchable text, keyed by UID and carrying the message row id the text write
// needs (029 review B3/B6). There are two ways a cached row becomes
// cached-but-unsearchable, and both must be listed or the pass silently drops a
// hit IMAP matched:
//
//   - sync caches headers only, so the common hit is a row whose body holds the
//     only match (body_state none, no bodies row);
//   - opening a message stores its raw bytes with no extracted text, so the row
//     is body_state full/text with a bodies row whose text is still unset.
//
// "No searchable text" is therefore independent of body_state: a row is listed
// while no bodies row holds a text value (NULL means "never searched"). Every
// text writer sets it — PutSearchText stores the text, MarkSearchChecked stores
// the empty string for a hit with no text part — so a processed hit is not
// retried forever, while EvictBodies (which deletes the bodies row) puts a body
// back in reach for a later pass.
func (c *Cache) CachedMissingText(ctx context.Context, folderID int64) (map[uint32]int64, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT m.uid, m.id FROM messages m
		WHERE m.folder_id = ?
		  AND NOT EXISTS (
			SELECT 1 FROM bodies b WHERE b.message_rowid = m.id AND b.text IS NOT NULL)`,
		folderID)
	if err != nil {
		return nil, fmt.Errorf("store: cached missing text: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make(map[uint32]int64)

	for rows.Next() {
		var (
			uid   uint32
			rowID int64
		)

		if err := rows.Scan(&uid, &rowID); err != nil {
			return nil, fmt.Errorf("store: scan missing text row: %w", err)
		}

		out[uid] = rowID
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: cached missing text: %w", err)
	}

	return out, nil
}

// MarkSearchChecked records that a search hit was fetched and has no searchable
// text part, so the pass does not re-fetch it every run (029 review B4). It
// writes an empty (not NULL) bodies text — the "searched, nothing to index"
// marker CachedMissingText looks past — while leaving body_state, a cached raw
// mime and any existing text untouched. A text-less hit is not stranded: its
// IMAP match came from its headers, already indexed. The message row must
// exist.
func (c *Cache) MarkSearchChecked(ctx context.Context, messageRowID int64) error {
	// Only touch a row with no body yet: a cached raw message or an existing
	// text keeps its bodies row and body_state exactly as they are.
	if _, err := c.db.ExecContext(ctx, `
		INSERT INTO bodies (message_rowid, text) VALUES (?, '')
		ON CONFLICT(message_rowid) DO UPDATE SET text = COALESCE(bodies.text, '')`,
		messageRowID); err != nil {
		return fmt.Errorf("store: mark search checked: %w", err)
	}

	return nil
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
