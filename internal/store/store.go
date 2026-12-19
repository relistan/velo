// Package store is Velo's velo.db layer and the on-disk layout beneath
// data_dir (SPEC.md §9.1, §17).
//
// A user is identified by UserKey{IMAPHost, IMAPPort, Username}. UserKey.Hash
// encodes a canonical, separator-safe form of that key — the IMAP host
// lowercased, the decimal port, and the username verbatim, joined with NUL
// bytes — and returns its SHA-256 as 64 lowercase hex characters. That hash is
// a stability contract: it keys a user's settings, sessions and image-sender
// list, and it forms the only path segment Velo ever derives from user input
// (users/<hash>/). Changing the canonical form silently orphans every user's
// settings, so it must not change without a migration.
//
// The package never reads the clock and never sees a plaintext mail password:
// timestamps are supplied by the caller and session credentials are opaque
// sealed blobs, so the vault's policy and AES-GCM code live in internal/vault
// (004). It is the only importer of modernc.org/sqlite.
package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"path/filepath"
	"sync"

	_ "modernc.org/sqlite" // registers the "sqlite" driver
)

// ErrNotFound reports that a requested user, session or secret does not exist.
// Callers test it with errors.Is; the returned errors wrap it with context.
var ErrNotFound = errors.New("store: not found")

// Velo owns one velo.db handle: the database itself plus the directory layout
// it lives in. It is safe for concurrent use.
type Velo struct {
	db    *sql.DB
	paths Paths
	log   *slog.Logger

	// mu serialises EnsureSecret's create path within the process so
	// concurrent callers never race on the read-after-insert. Across processes
	// the database's own uniqueness settles it.
	mu sync.Mutex
}

// Open creates data_dir (and users/) if needed, pre-creates velo.db with mode
// 0600, opens it with WAL and foreign keys on, and migrates it to the current
// schema. It is idempotent. logger may be nil; the store logs only user-key
// hash prefixes, never usernames, hosts or blob contents (SPEC §16, P2/P4).
func Open(ctx context.Context, dataDir string, logger *slog.Logger) (*Velo, error) {
	return openWithSteps(ctx, dataDir, migrations(), logger)
}

// openWithSteps is Open with an explicit migration list, so a test can create a
// pre-current schema (025's backfill test). A nil logger discards.
func openWithSteps(ctx context.Context, dataDir string, steps []migration, logger ...*slog.Logger) (*Velo, error) {
	if dataDir == "" {
		return nil, errors.New("store: data dir is empty")
	}

	log := slog.New(slog.DiscardHandler)
	if len(logger) > 0 && logger[0] != nil {
		log = logger[0]
	}

	abs, err := filepath.Abs(dataDir)
	if err != nil {
		return nil, fmt.Errorf("store: resolve data dir: %w", err)
	}

	paths := NewPaths(abs)
	if err := paths.ensureBase(); err != nil {
		return nil, err
	}

	if err := paths.ensureVeloDB(); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dataSourceName(paths.VeloDB()))
	if err != nil {
		return nil, fmt.Errorf("store: open velo.db: %w", err)
	}

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()

		return nil, fmt.Errorf("store: connect velo.db: %w", err)
	}

	if err := migrate(ctx, db, steps); err != nil {
		_ = db.Close()

		return nil, err
	}

	return &Velo{db: db, paths: paths, log: log}, nil
}

// Close releases the database handle.
func (v *Velo) Close() error {
	return v.db.Close()
}

// Paths returns the data-directory layout this store was opened with, so the
// cache layer (009) uses one definition of it.
func (v *Velo) Paths() Paths {
	return v.paths
}

// dataSourceName builds the modernc.org/sqlite DSN with net/url, so a data_dir
// containing spaces, '?', '#', '%' or non-ASCII still opens (SPEC §4, §9.1).
// The path is made absolute first: SQLite reads a relative "file://rel/db" as
// a URI authority and refuses it.
func dataSourceName(path string) string {
	if abs, err := filepath.Abs(path); err == nil {
		path = abs
	}

	u := url.URL{Scheme: "file", Path: path}
	q := url.Values{}
	// busy_timeout first (the driver sorts it first anyway), then the rest.
	q.Add("_pragma", "busy_timeout(5000)")
	q.Add("_pragma", "foreign_keys(1)")
	q.Add("_pragma", "journal_mode(WAL)")
	q.Add("_pragma", "synchronous(NORMAL)")
	q.Set("_txlock", "immediate")
	u.RawQuery = q.Encode()

	return u.String()
}

// userHash looks a user's key hash up by id. Writes log it as the only
// identifier of the user (P2/P4).
func (v *Velo) userHash(ctx context.Context, userID int64) (UserHash, error) {
	var hash string

	err := v.db.QueryRowContext(ctx, `SELECT key_hash FROM users WHERE id = ?`, userID).Scan(&hash)
	if errors.Is(err, sql.ErrNoRows) {
		return "", fmt.Errorf("store: user id %d: %w", userID, ErrNotFound)
	}

	if err != nil {
		return "", fmt.Errorf("store: look up user id %d: %w", userID, err)
	}

	return UserHash(hash), nil
}

func boolInt(b bool) int {
	if b {
		return 1
	}

	return 0
}
