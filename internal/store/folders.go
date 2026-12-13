package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// This file holds the folder reads and in-place mutations the folder-management
// API needs (013, plan §2.5): a single folder read, the message count that gates
// a forced delete, a child count that refuses deleting a parent, and the
// rename/move rewrite that renames the folder and its subtree without touching
// ids, messages, threads or counters.

// Folder reads one folder by row id. An unknown id yields ErrNotFound.
func (c *Cache) Folder(ctx context.Context, id int64) (CachedFolder, error) {
	var (
		f      CachedFolder
		role   sql.NullString
		parent sql.NullInt64
	)

	err := c.db.QueryRowContext(ctx, `
		SELECT id, name, delim, role, parent_id, subscribed, uidvalidity, uidnext,
		       highestmodseq, total, unread, oldest_synced_uid
		FROM folders WHERE id = ?`, id).
		Scan(&f.ID, &f.Name, &f.Delim, &role, &parent, &f.Subscribed,
			&f.UIDValidity, &f.UIDNext, &f.HighestModSeq, &f.Total, &f.Unread,
			&f.OldestSyncedUID)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedFolder{}, fmt.Errorf("store: folder %d: %w", id, ErrNotFound)
	}

	if err != nil {
		return CachedFolder{}, fmt.Errorf("store: read folder: %w", err)
	}

	if role.Valid {
		f.Role = &role.String
	}

	if parent.Valid {
		f.ParentID = &parent.Int64
	}

	return f, nil
}

// CountFolderMessages returns how many messages a folder holds. It gates the
// delete endpoint's non-empty refusal without loading the rows (013).
func (c *Cache) CountFolderMessages(ctx context.Context, folderID int64) (int, error) {
	var n int
	if err := c.db.QueryRowContext(ctx,
		`SELECT count(*) FROM messages WHERE folder_id = ?`, folderID).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count folder messages: %w", err)
	}

	return n, nil
}

// CountChildFolders returns how many folders have folderID as their parent. A
// non-zero count refuses deleting the folder (§8.2: Velo never attempts a
// server-side subtree delete).
func (c *Cache) CountChildFolders(ctx context.Context, folderID int64) (int, error) {
	var n int
	if err := c.db.QueryRowContext(ctx,
		`SELECT count(*) FROM folders WHERE parent_id = ?`, folderID).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count child folders: %w", err)
	}

	return n, nil
}

// RenameFolder rewrites a folder's name and parent and renames its whole subtree
// in one transaction (013, plan §2.5). The rename is in place: ids, messages,
// threads and counters are untouched (a vanish-and-reingest would reverse or
// re-add address counters and drop cached bodies). oldName is the folder's
// current full name and newName its new full name under delim; every descendant
// named "oldName<delim>suffix" becomes "newName<delim>suffix". newParent is the
// resolved parent row id for the moved folder (nil means top level); it is set
// on the folder in the same transaction as the name rewrite, so a rename-move's
// parentId is correct immediately rather than only after a later sync. Role
// overrides are not rewritten: §8.2 re-assigns by name on the next sync. It
// returns ErrNotFound if the folder is gone.
func (c *Cache) RenameFolder(
	ctx context.Context, id int64, oldName, newName, delim string, newParent *int64,
) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin folder rename: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	f, err := folderInTx(ctx, tx, id)
	if err != nil {
		return err
	}

	if f.Name != oldName {
		// The caller named a stale folder; refuse rather than rename the wrong row.
		return fmt.Errorf("store: rename folder %d: name %q is not %q: %w", id, f.Name, oldName, ErrNotFound)
	}

	// Rename the folder itself and set its parent (a rename-move) first, so a
	// subtree prefix rewrite below can rely on the new name being present. The
	// moved row is the only one whose parent changes: its children keep pointing
	// at its (unchanged) id.
	if _, err := tx.ExecContext(ctx,
		`UPDATE folders SET name = ?, parent_id = ? WHERE id = ?`,
		newName, nullableInt(newParent), id); err != nil {
		return fmt.Errorf("store: rename folder: %w", err)
	}

	if delim != "" {
		prefix := oldName + delim
		// Re-point children. A single statement keeps the transaction small and
		// the substring replacement exact: only names that begin with the old
		// prefix are rewritten, and newName+delim+rest preserves depth.
		if _, err := tx.ExecContext(ctx, `
			UPDATE folders
			SET name = ? || substr(name, ?)
			WHERE id <> ? AND substr(name, 1, ?) = ?`,
			newName+delim, len(prefix)+1, id, len(prefix), prefix); err != nil {
			return fmt.Errorf("store: rename folder subtree: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit folder rename: %w", err)
	}

	return nil
}

// folderInTx reads one folder inside tx, or ErrNotFound.
func folderInTx(ctx context.Context, tx *sql.Tx, id int64) (CachedFolder, error) {
	var (
		f      CachedFolder
		role   sql.NullString
		parent sql.NullInt64
	)

	err := tx.QueryRowContext(ctx, `
		SELECT id, name, delim, role, parent_id, subscribed, uidvalidity, uidnext,
		       highestmodseq, total, unread, oldest_synced_uid
		FROM folders WHERE id = ?`, id).
		Scan(&f.ID, &f.Name, &f.Delim, &role, &parent, &f.Subscribed,
			&f.UIDValidity, &f.UIDNext, &f.HighestModSeq, &f.Total, &f.Unread,
			&f.OldestSyncedUID)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedFolder{}, fmt.Errorf("store: folder %d: %w", id, ErrNotFound)
	}

	if err != nil {
		return CachedFolder{}, fmt.Errorf("store: read folder: %w", err)
	}

	if role.Valid {
		f.Role = &role.String
	}

	if parent.Valid {
		f.ParentID = &parent.Int64
	}

	return f, nil
}
