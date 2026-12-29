package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"strings"
)

// This file holds the cache writes the optimistic-action executor needs (021,
// SPEC §8.4–§8.5): the pending marker a move/expunge round-trip raises, the
// in-place move-repoint, deletes, and flag/keyword mutation. Reads exclude any
// row carrying a pending marker (a moved or expunged row must not flicker through
// a list while its IMAP command is in flight).

// PendingMove is the marker a move sets for the round-trip. The value is opaque
// to reads (any non-empty marker hides the row); it names the intent for logs.
const PendingMove = "move"

// PendingExpunge is the marker an expunge/delete-forever round-trip sets.
const PendingExpunge = "expunge"

// ActionMessage is one cache row resolved for the action planner (021). Flags is
// the merged system-flag and keyword set so a planner that reads membership sees
// both (the cache splits them into two columns; the planner does not).
type ActionMessage struct {
	ID        int64
	FolderID  int64
	Folder    string
	Role      string
	UID       uint32
	Flags     []string
	MessageID string
}

// ActionMove repoints one message row to a new folder and UID.
type ActionMove struct {
	ID       int64
	FolderID int64
	UID      uint32
}

// SetPending marks the named rows with marker (a move/expunge round-trip). It
// preserves every other column. Missing rows are skipped (a raced delete).
func (c *Cache) SetPending(ctx context.Context, ids []int64, marker string) error {
	if len(ids) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin set pending: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE messages SET pending = ? WHERE id = ?`, marker, id); err != nil {
			return fmt.Errorf("store: set pending: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit set pending: %w", err)
	}

	return nil
}

// ClearPending clears the pending marker on the named rows. Missing rows are
// skipped.
func (c *Cache) ClearPending(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin clear pending: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, id := range ids {
		if _, err := tx.ExecContext(ctx,
			`UPDATE messages SET pending = '' WHERE id = ?`, id); err != nil {
			return fmt.Errorf("store: clear pending: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit clear pending: %w", err)
	}

	return nil
}

// RelocateMessages repoints each row to a new folder and UID and clears its
// pending marker, in one transaction. A row that no longer exists is skipped.
func (c *Cache) RelocateMessages(ctx context.Context, moves []ActionMove) error {
	if len(moves) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin relocate: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, m := range moves {
		if _, err := tx.ExecContext(ctx,
			`UPDATE messages SET folder_id = ?, uid = ?, pending = '' WHERE id = ?`,
			m.FolderID, m.UID, m.ID); err != nil {
			return fmt.Errorf("store: relocate message %d: %w", m.ID, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit relocate: %w", err)
	}

	return nil
}

// DeleteMessages removes the named message rows (an expunge, or a move the
// server gave no COPYUID for) and, by cascade, their bodies, parts and FTS rows.
// Missing rows are skipped.
func (c *Cache) DeleteMessages(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin delete messages: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, id := range ids {
		if _, err := tx.ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, id); err != nil {
			return fmt.Errorf("store: delete message %d: %w", id, err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit delete messages: %w", err)
	}

	return nil
}

// UpdateFlags adds or removes the given flags on the named rows. System flags
// (backslash-prefixed) live in the flags column, keywords such as $Junk in the
// keywords column; the split mirrors how ingest stores them. Missing rows are
// skipped. Other flags are preserved.
func (c *Cache) UpdateFlags(ctx context.Context, ids []int64, add bool, flags []string) error {
	if len(ids) == 0 || len(flags) == 0 {
		return nil
	}

	var system, keyword []string
	for _, f := range flags {
		if strings.HasPrefix(f, `\`) {
			system = append(system, f)
		} else {
			keyword = append(keyword, f)
		}
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin update flags: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, id := range ids {
		var rawFlags, rawKeywords string

		err := tx.QueryRowContext(ctx,
			`SELECT flags, keywords FROM messages WHERE id = ?`, id).Scan(&rawFlags, &rawKeywords)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			return fmt.Errorf("store: read flags: %w", err)
		}

		nextFlags, err := mutateFlagJSON(rawFlags, system, add)
		if err != nil {
			return err
		}

		nextKeywords, err := mutateFlagJSON(rawKeywords, keyword, add)
		if err != nil {
			return err
		}

		if _, err := tx.ExecContext(ctx,
			`UPDATE messages SET flags = ?, keywords = ? WHERE id = ?`,
			nextFlags, nextKeywords, id); err != nil {
			return fmt.Errorf("store: update flags: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit update flags: %w", err)
	}

	return nil
}

// mutateFlagJSON adds or removes flags from a JSON-array string, preserving
// order and every other entry. An empty result encodes as "[]".
func mutateFlagJSON(raw string, flags []string, add bool) (string, error) {
	var current []string
	if raw != "" {
		if err := json.Unmarshal([]byte(raw), &current); err != nil {
			current = nil
		}
	}

	if len(flags) == 0 {
		encoded, _ := json.Marshal(current)
		return string(encoded), nil
	}

	if add {
		for _, f := range flags {
			if !flagListHas(current, f) {
				current = append(current, f)
			}
		}
	} else {
		kept := current[:0:0]
		for _, existing := range current {
			if !flagListHas(flags, existing) {
				kept = append(kept, existing)
			}
		}

		current = kept
	}

	encoded, err := json.Marshal(current)
	if err != nil {
		return "", fmt.Errorf("store: encode flags: %w", err)
	}

	return string(encoded), nil
}

// flagListHas reports whether list contains want case-insensitively.
func flagListHas(list []string, want string) bool {
	for _, f := range list {
		if strings.EqualFold(f, want) {
			return true
		}
	}

	return false
}

// MessagesByID loads the named rows as ActionMessages, joined to their folders.
// A missing id is skipped.
func (c *Cache) MessagesByID(ctx context.Context, ids []int64) ([]ActionMessage, error) {
	out := make([]ActionMessage, 0, len(ids))

	for _, id := range ids {
		am, ok, err := c.actionMessage(ctx, `
			SELECT m.id, m.folder_id, f.name, f.role, m.uid, m.flags, m.keywords, m.message_id
			FROM messages m JOIN folders f ON f.id = m.folder_id
			WHERE m.id = ? AND m.pending = ''`, id)
		if err != nil {
			return nil, err
		}

		if ok {
			out = append(out, am)
		}
	}

	return out, nil
}

// ThreadMessages loads a conversation's visible rows (minus junk/trash by the
// view's display predicate) as ActionMessages. An unknown key yields ErrNotFound.
func (c *Cache) ThreadMessages(ctx context.Context, key string, v View) ([]ActionMessage, error) {
	var threadID int64

	err := c.db.QueryRowContext(ctx, `SELECT id FROM threads WHERE key = ?`, key).Scan(&threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: thread %q: %w", key, ErrNotFound)
	}

	if err != nil {
		return nil, fmt.Errorf("store: thread by key: %w", err)
	}

	display, err := c.detailDisplay(ctx, v)
	if err != nil {
		return nil, err
	}

	q := `
		SELECT m.id, m.folder_id, f.name, f.role, m.uid, m.flags, m.keywords, m.message_id
		FROM messages m JOIN folders f ON f.id = m.folder_id
		WHERE m.thread_id = ? AND ` + display.sql + `
		ORDER BY m.id ASC`

	args := append([]any{threadID}, display.args...)

	rows, err := c.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list thread action rows: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []ActionMessage

	for rows.Next() {
		am, err := scanActionMessage(rows)
		if err != nil {
			return nil, err
		}

		out = append(out, am)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list thread action rows: %w", err)
	}

	return out, nil
}

// actionMessage runs a single-row query shaped like scanActionMessage's.
func (c *Cache) actionMessage(ctx context.Context, q string, args ...any) (ActionMessage, bool, error) {
	am, err := scanActionMessage(c.db.QueryRowContext(ctx, q, args...))
	if errors.Is(err, sql.ErrNoRows) {
		return ActionMessage{}, false, nil
	}

	if err != nil {
		return ActionMessage{}, false, err
	}

	return am, true, nil
}

// scanActionMessage reads one action row, merging the system-flag and keyword
// columns into one slice.
func scanActionMessage(s interface{ Scan(...any) error }) (ActionMessage, error) {
	var (
		am       ActionMessage
		role     sql.NullString
		flags    string
		keywords string
	)

	if err := s.Scan(&am.ID, &am.FolderID, &am.Folder, &role, &am.UID, &flags, &keywords, &am.MessageID); err != nil {
		return ActionMessage{}, err
	}

	if role.Valid {
		am.Role = role.String
	}

	if flags != "" {
		if err := json.Unmarshal([]byte(flags), &am.Flags); err != nil {
			am.Flags = nil
		}
	}

	if keywords != "" {
		var kws []string
		if err := json.Unmarshal([]byte(keywords), &kws); err != nil {
			kws = nil
		}

		am.Flags = append(am.Flags, kws...)
	}

	return am, nil
}

// RowIDsByUIDs maps each UID in folderID to its cache row id. UIDs with no row
// are omitted. It is the executor's way to translate a planned op's UIDs into
// the rows its cache write targets, and a search's way to match a server
// answer, so it is one query however many UIDs there are.
func (c *Cache) RowIDsByUIDs(ctx context.Context, folderID int64, uids []uint32) (map[uint32]int64, error) {
	out := make(map[uint32]int64, len(uids))
	if len(uids) == 0 {
		return out, nil
	}

	list, err := json.Marshal(uids)
	if err != nil {
		return nil, fmt.Errorf("store: row ids for uids: %w", err)
	}

	rows, err := c.db.QueryContext(ctx, `
		SELECT uid, id FROM messages
		WHERE folder_id = ? AND uid IN (SELECT value FROM json_each(?))`, folderID, string(list))
	if err != nil {
		return nil, fmt.Errorf("store: row ids for uids: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var (
			uid uint32
			id  int64
		)

		if err := rows.Scan(&uid, &id); err != nil {
			return nil, fmt.Errorf("store: scan row id: %w", err)
		}

		out[uid] = id
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: row ids for uids: %w", err)
	}

	return out, nil
}

// ThreadKeys returns the conversation key of each named row. Missing and
// unthreaded rows are skipped.
func (c *Cache) ThreadKeys(ctx context.Context, ids []int64) ([]string, error) {
	out := make([]string, 0, len(ids))

	for _, id := range ids {
		var key string

		err := c.db.QueryRowContext(ctx,
			`SELECT t.key FROM messages m JOIN threads t ON t.id = m.thread_id WHERE m.id = ?`, id).Scan(&key)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			return nil, fmt.Errorf("store: thread key for row: %w", err)
		}

		out = append(out, key)
	}

	return out, nil
}

// SetRowFlags replaces one row's flags, splitting the merged list into the
// system-flag and keyword columns (the inverse of scanActionMessage). Missing
// rows are skipped.
func (c *Cache) SetRowFlags(ctx context.Context, id int64, flags []string) error {
	system := make([]string, 0, len(flags))
	keyword := make([]string, 0, len(flags))

	for _, f := range flags {
		if strings.HasPrefix(f, `\`) {
			system = append(system, f)
		} else {
			keyword = append(keyword, f)
		}
	}

	encodedSystem, err := json.Marshal(system)
	if err != nil {
		return fmt.Errorf("store: encode flags: %w", err)
	}

	encodedKeywords, err := json.Marshal(keyword)
	if err != nil {
		return fmt.Errorf("store: encode keywords: %w", err)
	}

	if _, err := c.db.ExecContext(ctx,
		`UPDATE messages SET flags = ?, keywords = ? WHERE id = ?`,
		string(encodedSystem), string(encodedKeywords), id); err != nil {
		return fmt.Errorf("store: set row flags: %w", err)
	}

	return nil
}
