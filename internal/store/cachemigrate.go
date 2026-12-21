package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
)

// MigrateUser adopts one identity onto another after the operator moves the
// mail server (SPEC §9.1): when a user signs in to the configured new endpoint,
// the settings, image-sender list and folder-role overrides of the old identity
// are carried onto the new one, the old user row is deleted (cascading its
// sessions) and the old cache directory is removed. Two keys never map to the
// same live user afterwards.
//
// from and to are full keys; the caller builds them from the host/port move and
// the signing-in username. A different username is never adopted — it is a
// different mailbox — and an unknown from key is a no-op.
//
// Copying never clobbers what the new identity already has: settings move only
// when the new row has none, and senders and roles use ON CONFLICT DO NOTHING.
// A failure is logged (hash prefix only) and returned; the caller treats it as
// best-effort because the adoption is idempotent and retries on the next
// sign-in.
func (v *Velo) MigrateUser(ctx context.Context, from, to UserKey) error {
	if from.Username != to.Username {
		return nil
	}

	fromHash, toHash := from.Hash(), to.Hash()
	if fromHash == toHash {
		return nil
	}

	fromID, err := v.userID(ctx, fromHash)
	if errors.Is(err, ErrNotFound) {
		return nil
	}

	if err != nil {
		return err
	}

	toID, err := v.userID(ctx, toHash)
	if err != nil {
		// The new identity must exist: SignIn upserts it before migrating. A
		// missing `to` is a caller error, not a silent no-op.
		v.log.Warn("store: user migration: target missing", "user_hash", fromHash.prefix())

		return fmt.Errorf("store: migrate user: target %s: %w", toHash.prefix(), err)
	}

	if err := v.migrateRows(ctx, fromID, toID); err != nil {
		v.log.Warn("store: user migration failed", "user_hash", fromHash.prefix())

		return err
	}

	// The old cache and any draft uploads belong to an identity nobody can sign
	// in to again, so the whole directory goes (draft attachments are already
	// unreachable). A failure here leaves a stray directory the sweep skips, so
	// it is not fatal.
	if err := removeUserDir(v.paths, fromHash); err != nil {
		v.log.Warn("store: user migration: cache removal failed", "user_hash", fromHash.prefix())

		return err
	}

	v.log.Info("store: user migrated", "user_hash", toHash.prefix())

	return nil
}

// migrateRows copies the old identity's rows onto the new one and deletes the
// old user, all in one transaction.
func (v *Velo) migrateRows(ctx context.Context, fromID, toID int64) error {
	tx, err := v.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin user migration: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	// Settings move only when the new identity has none.
	if _, err := tx.ExecContext(ctx, `
		INSERT INTO settings
			(user_id, signature, sender_name, sender_address, conversation_view, density, page_size,
			 undo_send_seconds, images, theme, shortcuts)
		SELECT ?, signature, sender_name, sender_address, conversation_view, density, page_size,
			undo_send_seconds, images, theme, shortcuts
		FROM settings
		WHERE user_id = ? AND NOT EXISTS (SELECT 1 FROM settings WHERE user_id = ?)`,
		toID, fromID, toID); err != nil {
		return fmt.Errorf("store: migrate settings: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO image_senders (user_id, addr)
		SELECT ?, addr FROM image_senders WHERE user_id = ?
		ON CONFLICT DO NOTHING`, toID, fromID); err != nil {
		return fmt.Errorf("store: migrate image senders: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `
		INSERT INTO folder_roles (user_id, role, folder_name)
		SELECT ?, role, folder_name FROM folder_roles WHERE user_id = ?
		ON CONFLICT DO NOTHING`, toID, fromID); err != nil {
		return fmt.Errorf("store: migrate folder roles: %w", err)
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, fromID); err != nil {
		return fmt.Errorf("store: delete old user: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit user migration: %w", err)
	}

	return nil
}

// userID looks a user id up by key hash, wrapping ErrNotFound.
func (v *Velo) userID(ctx context.Context, hash UserHash) (int64, error) {
	var id int64

	err := v.db.QueryRowContext(ctx, `SELECT id FROM users WHERE key_hash = ?`, string(hash)).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: user %s: %w", hash.prefix(), ErrNotFound)
	}

	if err != nil {
		return 0, fmt.Errorf("store: look up user %s: %w", hash.prefix(), err)
	}

	return id, nil
}
