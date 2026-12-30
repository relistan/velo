package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// A snippet is header-like metadata (SPEC §9.2): it outlives the body it came
// from, and a header re-sync, which has none, leaves it alone. It goes only with
// its message row, so a UIDVALIDITY change drops it.

// SetSnippets fills the empty snippets of a folder's messages, keyed by UID. It
// returns how many it wrote and the keys of the conversations they belong to.
func (c *Cache) SetSnippets(ctx context.Context, folderID int64, snippets map[uint32]string) (int, []string, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, nil, fmt.Errorf("store: begin set snippets: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	var (
		written int
		keys    []string
	)

	for uid, snippet := range snippets {
		if snippet == "" {
			continue
		}

		var key sql.NullString

		err := tx.QueryRowContext(ctx, `
			UPDATE messages SET snippet = ? WHERE folder_id = ? AND uid = ? AND snippet = ''
			RETURNING (SELECT key FROM threads WHERE threads.id = messages.thread_id)`,
			snippet, folderID, uid).Scan(&key)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			return 0, nil, fmt.Errorf("store: set snippet: %w", err)
		}

		written++

		if key.Valid {
			keys = append(keys, key.String)
		}
	}

	if err := tx.Commit(); err != nil {
		return 0, nil, fmt.Errorf("store: commit set snippets: %w", err)
	}

	return written, keys, nil
}
