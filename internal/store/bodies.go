package store

import (
	"bytes"
	"compress/flate"
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
)

// This file owns the raw-message half of bodies.mime (SPEC §9.2, §9.4; 016 plan
// §2.5). The column carries two encodings under one name:
//
//   - PutBody stores raw bytes byte-transparently. 009's tests and the future
//     FTS/text writers use it, and it never compresses.
//   - PutRawMessage stores the full RFC 5322 message deflated, because an open
//     fetches up to 2 MiB and mail compresses well. RawMessage inflates it.
//
// No path mixes the two: a reader that expects deflated bytes (RawMessage) is
// never handed a PutBody value, and a body that fails to inflate is treated as
// uncached by the caller, never a 500. bodies.text is untouched by
// PutRawMessage, so a second store does not clobber the search text.
//
// bodies.text NULL means no text was extracted, and search relies on that: a
// negated word only matches a row whose text the index holds.
// PutRawMessage/PutTextBody therefore insert NULL, not the empty string. The
// worker fills it afterwards with SetBodyText, where the empty string means the
// body holds no words.

// Body-state values recorded in messages.body_state. "none" is the ingest
// default (spec'd by the schema); "full" means a complete raw message is cached
// (SPEC §9.4); "text" marks a text-only body (PutTextBody).
const (
	BodyStateNone = "none"
	BodyStateText = "text"
	BodyStateFull = "full"
)

// PutRawMessage stores the raw RFC 5322 message for a cached message, deflated,
// and marks the message's body_state full in the same transaction. An existing
// non-empty bodies.text is preserved (an open must not erase it),
// and any stale mime is replaced. It is a no-op-free write: the message row must
// exist.
func (c *Cache) PutRawMessage(ctx context.Context, messageRowID int64, raw []byte) error {
	deflated, err := deflateBody(raw)
	if err != nil {
		return err
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: put raw message: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO bodies (message_rowid, text, mime) VALUES (?, NULL, ?)
		ON CONFLICT(message_rowid) DO UPDATE SET mime = excluded.mime`,
		messageRowID, deflated); err != nil {
		return fmt.Errorf("store: put raw message: %w", err)
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE messages SET body_state = ? WHERE id = ?`, BodyStateFull, messageRowID)
	if err != nil {
		return fmt.Errorf("store: put raw message: %w", err)
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: put raw message %d: %w", messageRowID, ErrNotFound)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: put raw message: %w", err)
	}

	c.noteBodyWrite(len(deflated))

	c.log.Info("store: cache raw message saved", "user_hash", c.hash.prefix())

	return nil
}

// RawMessage reads and inflates the deflated raw message PutRawMessage stored.
// ok is false when no body row or no mime bytes exist. A mime that cannot be
// inflated is an error the caller treats as uncached (never a 500).
func (c *Cache) RawMessage(ctx context.Context, messageRowID int64) ([]byte, bool, error) {
	var mime []byte

	err := c.db.QueryRowContext(ctx,
		`SELECT mime FROM bodies WHERE message_rowid = ?`, messageRowID).Scan(&mime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("store: read raw message: %w", err)
	}

	if len(mime) == 0 {
		return nil, false, nil
	}

	raw, err := inflateBody(mime)
	if err != nil {
		return nil, false, fmt.Errorf("store: inflate raw message: %w", err)
	}

	return raw, true, nil
}

// UnindexedBody reads the stored message of a body whose search text has not
// been extracted. ok is false when there is nothing to do.
func (c *Cache) UnindexedBody(ctx context.Context, messageRowID int64) ([]byte, bool, error) {
	var mime []byte

	err := c.db.QueryRowContext(ctx,
		`SELECT mime FROM bodies WHERE message_rowid = ? AND text IS NULL AND mime IS NOT NULL`,
		messageRowID).Scan(&mime)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, fmt.Errorf("store: read unindexed body: %w", err)
	}

	raw, err := inflateBody(mime)
	if err != nil {
		return nil, false, fmt.Errorf("store: inflate unindexed body: %w", err)
	}

	return raw, true, nil
}

// UnindexedBodies lists the messages whose cached body has no search text,
// newest first.
func (c *Cache) UnindexedBodies(ctx context.Context) ([]int64, error) {
	// CROSS JOIN makes the few bodies drive the query, not every message.
	rows, err := c.db.QueryContext(ctx, `
		SELECT b.message_rowid FROM bodies b
		CROSS JOIN messages m ON m.id = b.message_rowid
		WHERE b.text IS NULL AND b.mime IS NOT NULL
		ORDER BY m.internal_date DESC`)
	if err != nil {
		return nil, fmt.Errorf("store: list unindexed bodies: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var ids []int64

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan unindexed body: %w", err)
		}

		ids = append(ids, id)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list unindexed bodies: %w", err)
	}

	return ids, nil
}

// SetBodyText stores a cached body's search text, which indexes it. A body that
// has gone in the meantime is left gone.
func (c *Cache) SetBodyText(ctx context.Context, messageRowID int64, text string) error {
	if _, err := c.db.ExecContext(ctx,
		`UPDATE bodies SET text = ? WHERE message_rowid = ?`, text, messageRowID); err != nil {
		return fmt.Errorf("store: set body text: %w", err)
	}

	c.noteBodyWrite(len(text))

	return nil
}

// PutTextBody stores a reduced (text-only) RFC 5322 message for a cached
// message, deflated, and marks body_state text in one transaction (017,
// SPEC §9.4). Unlike PutRawMessage it preserves an existing bodies.text, so a
// later open of an over-cap message never clobbers its searchable text. The
// message row must exist.
func (c *Cache) PutTextBody(ctx context.Context, messageRowID int64, raw []byte) error {
	deflated, err := deflateBody(raw)
	if err != nil {
		return err
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: put text body: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO bodies (message_rowid, text, mime) VALUES (?, NULL, ?)
		ON CONFLICT(message_rowid) DO UPDATE SET mime = excluded.mime`,
		messageRowID, deflated); err != nil {
		return fmt.Errorf("store: put text body: %w", err)
	}

	res, err := tx.ExecContext(ctx,
		`UPDATE messages SET body_state = ? WHERE id = ?`, BodyStateText, messageRowID)
	if err != nil {
		return fmt.Errorf("store: put text body: %w", err)
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: put text body %d: %w", messageRowID, ErrNotFound)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: put text body: %w", err)
	}

	c.noteBodyWrite(len(deflated))

	c.log.Info("store: cache text body saved", "user_hash", c.hash.prefix())

	return nil
}

// SetMessageBodyState records the body state of a cached message.
func (c *Cache) SetMessageBodyState(ctx context.Context, messageRowID int64, state string) error {
	res, err := c.db.ExecContext(ctx,
		`UPDATE messages SET body_state = ? WHERE id = ?`, state, messageRowID)
	if err != nil {
		return fmt.Errorf("store: set body state: %w", err)
	}

	if n, _ := res.RowsAffected(); n == 0 {
		return fmt.Errorf("store: set body state %d: %w", messageRowID, ErrNotFound)
	}

	return nil
}

// deflateBody compresses raw with DEFLATE.
func deflateBody(raw []byte) ([]byte, error) {
	var buf bytes.Buffer

	w, err := flate.NewWriter(&buf, flate.DefaultCompression)
	if err != nil {
		return nil, fmt.Errorf("store: deflate: %w", err)
	}

	if _, err := w.Write(raw); err != nil {
		return nil, fmt.Errorf("store: deflate: %w", err)
	}

	if err := w.Close(); err != nil {
		return nil, fmt.Errorf("store: deflate: %w", err)
	}

	return buf.Bytes(), nil
}

// inflateBody reverses deflateBody. It returns an error for corrupt bytes.
func inflateBody(deflated []byte) ([]byte, error) {
	r := flate.NewReader(bytes.NewReader(deflated))

	defer func() { _ = r.Close() }()

	raw, err := io.ReadAll(r)
	if err != nil {
		return nil, fmt.Errorf("store: inflate: %w", err)
	}

	return raw, nil
}
