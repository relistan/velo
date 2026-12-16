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
// PutRawMessage, so 029's body-text work is not clobbered by a later open.
//
// bodies.text has three states, and 029's pass depends on the difference: NULL
// means "this body has never been searched for text" (a header-only sync row,
// or a row an open cached raw bytes for), the empty string means "searched and
// there is no text part" (MarkSearchChecked), and any other value is the
// extracted text the local FTS query matches. PutRawMessage/PutTextBody
// therefore insert NULL, not the empty string, so opening a message never makes
// it look already searched and hides it from search for good.

// Body-state values recorded in messages.body_state. "none" is the ingest
// default (spec'd by the schema); "full" means a complete raw message is cached
// (SPEC §9.4); "text" marks a text-only body stored by the search path (029).
const (
	BodyStateNone = "none"
	BodyStateText = "text"
	BodyStateFull = "full"
)

// PutRawMessage stores the raw RFC 5322 message for a cached message, deflated,
// and marks the message's body_state full in the same transaction. An existing
// non-empty bodies.text is preserved (029 fills it; an open must not erase it),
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

// PutTextBody stores a reduced (text-only) RFC 5322 message for a cached
// message, deflated, and marks body_state text in one transaction (017,
// SPEC §9.4). Unlike PutRawMessage it preserves an existing bodies.text, so a
// later open of an over-cap message never clobbers 029's searchable text. The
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
