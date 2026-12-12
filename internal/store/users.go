package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"time"
)

// User is a stored user: its row id, the key it was created with and when.
type User struct {
	ID        int64
	Key       UserKey
	CreatedAt time.Time
}

// UpsertUser creates the user for key if it does not exist and returns it,
// preserving the original row (id, created_at and stored key text) for an
// existing user. The DO UPDATE is a deliberate no-op: RETURNING yields a row
// only for an insert or update, so a no-op update is how the existing id comes
// back atomically. It is safe for concurrent callers: the same key always
// yields the same id.
func (v *Velo) UpsertUser(ctx context.Context, key UserKey, now time.Time) (User, error) {
	hash := key.Hash()

	row := v.db.QueryRowContext(ctx, `
		INSERT INTO users (key_hash, imap_host, imap_port, username, created_at)
		VALUES (?, ?, ?, ?, ?)
		ON CONFLICT(key_hash) DO UPDATE SET key_hash = excluded.key_hash
		RETURNING id, created_at`,
		string(hash), key.IMAPHost, key.IMAPPort, key.Username, now.Unix())

	var (
		id      int64
		created int64
	)

	if err := row.Scan(&id, &created); err != nil {
		return User{}, fmt.Errorf("store: upsert user: %w", err)
	}

	v.log.Info("store: user upserted", "user_hash", hash.prefix())

	return User{ID: id, Key: key, CreatedAt: time.Unix(created, 0).UTC()}, nil
}

// User looks a user up by key. It returns ErrNotFound when no user has it.
func (v *Velo) User(ctx context.Context, key UserKey) (User, error) {
	var (
		id       int64
		host     string
		port     int
		username string
		created  int64
	)

	err := v.db.QueryRowContext(ctx, `
		SELECT id, imap_host, imap_port, username, created_at
		FROM users WHERE key_hash = ?`, string(key.Hash())).
		Scan(&id, &host, &port, &username, &created)
	if errors.Is(err, sql.ErrNoRows) {
		return User{}, fmt.Errorf("store: user %s: %w", key.Hash().prefix(), ErrNotFound)
	}

	if err != nil {
		return User{}, fmt.Errorf("store: look up user: %w", err)
	}

	return User{
		ID:        id,
		Key:       UserKey{IMAPHost: host, IMAPPort: port, Username: username},
		CreatedAt: time.Unix(created, 0).UTC(),
	}, nil
}

// DeleteUser removes a user and everything that cascades from it: sessions,
// settings, folder roles and image senders (SPEC §9.1). Deleting an unknown
// user is not an error.
func (v *Velo) DeleteUser(ctx context.Context, id int64) error {
	if _, err := v.db.ExecContext(ctx, `DELETE FROM users WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: delete user: %w", err)
	}

	return nil
}
