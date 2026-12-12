package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"io"
)

// EnsureSecret returns the named server secret, generating it from rand the
// first time and returning the same bytes on every later call (SPEC §17). The
// randomness source is injected because crypto/rand is lint-forbidden outside
// internal/testsupport (TESTING §11.5). It is safe for concurrent use: every
// caller sees one value.
func (v *Velo) EnsureSecret(ctx context.Context, name string, size int, rand io.Reader) ([]byte, error) {
	if name == "" {
		return nil, errors.New("store: ensure secret: empty name")
	}

	if size <= 0 {
		return nil, fmt.Errorf("store: ensure secret %s: invalid size %d", name, size)
	}

	v.mu.Lock()
	defer v.mu.Unlock()

	if existing, err := v.secret(ctx, name); err == nil {
		return existing, nil
	} else if !errors.Is(err, ErrNotFound) {
		return nil, err
	}

	buf := make([]byte, size)
	if _, err := io.ReadFull(rand, buf); err != nil {
		return nil, fmt.Errorf("store: ensure secret %s: generate: %w", name, err)
	}

	// The create race is settled by DO NOTHING then SELECT: a concurrent
	// writer's bytes win, and every caller reads the same value back.
	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO secrets (name, value) VALUES (?, ?)
		ON CONFLICT(name) DO NOTHING`, name, buf); err != nil {
		return nil, fmt.Errorf("store: ensure secret %s: insert: %w", name, err)
	}

	stored, err := v.secret(ctx, name)
	if err != nil {
		return nil, fmt.Errorf("store: ensure secret %s: %w", name, err)
	}

	return stored, nil
}

// secret reads one named secret, wrapping ErrNotFound when absent.
func (v *Velo) secret(ctx context.Context, name string) ([]byte, error) {
	var value []byte

	err := v.db.QueryRowContext(ctx, `SELECT value FROM secrets WHERE name = ?`, name).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return nil, fmt.Errorf("store: secret %s: %w", name, ErrNotFound)
	}

	if err != nil {
		return nil, fmt.Errorf("store: read secret %s: %w", name, err)
	}

	return value, nil
}
