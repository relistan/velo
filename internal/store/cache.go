package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"log/slog"
	"net/url"
	"os"
	"strconv"
	"sync"
	"time"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// Cache owns one user's cache.db handle: the per-user mail cache and search
// index (SPEC §9.2). It is disposable (P1): any cache that is not in the
// current schema is deleted and rebuilt, and deleting users/<hash>/ loses only
// sync time. It shares the data directory layout with Velo via Paths.
//
// Like Velo it never reads the clock: OpenCache and every write that needs a
// timestamp take the caller's instant. It is safe for concurrent use by the
// account worker (one writer) and API readers; WAL plus busy_timeout is the
// only locking.
type Cache struct {
	db    *sql.DB
	paths Paths
	hash  UserHash
	log   *slog.Logger

	// stmtsMu guards stmts, the per-handle cache of prepared statements keyed by
	// their exact SQL text (plan 3.1). Parsing/re-preparing hot statements on
	// every ingest dominated the corpus cost; preparing once and reusing through
	// tx.StmtContext halves the per-message work. The mutex is held only while
	// reading or inserting the map, never while a statement executes.
	stmtsMu sync.Mutex
	stmts   map[string]*sql.Stmt

	// bodyBytes is an upper bound on the bytes cached bodies occupy, so a write
	// that stays under body_disk_mb costs no scan. It is unknown until the first
	// EvictBodies; deletes and overwrites leave it high until the next scan.
	bodyMu    sync.Mutex
	bodyBytes int64
	bodyKnown bool
}

// OpenCache opens or creates a user's cache.db and returns a ready handle: the
// directory created private, the current schema applied, meta.schema_version
// recorded and meta.last_used stamped with now. A cache with a different
// schema version, a missing table or a non-SQLite/corrupt file is discarded and
// rebuilt in place because the cache is disposable (SPEC §9.2, P1). velo.db is
// never touched.
//
// logger may be nil; the cache logs only the user-key hash prefix and operation
// names, never subjects, addresses or bodies (SPEC §16, P2/P4).
func OpenCache(ctx context.Context, paths Paths, h UserHash, logger *slog.Logger, now time.Time) (*Cache, error) {
	return openCache(ctx, paths, h, logger, now, createCacheSchema)
}

// openCache is OpenCache with the schema-create step injected, so the
// create-failure cleanup can be exercised through the real open flow without a
// process-global seam (TESTING §11.5).
func openCache(
	ctx context.Context, paths Paths, h UserHash, logger *slog.Logger, now time.Time,
	create func(context.Context, *sql.DB) error,
) (*Cache, error) {
	if _, err := ParseUserHash(string(h)); err != nil {
		return nil, fmt.Errorf("store: open cache: %w", err)
	}

	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	if err := paths.EnsureUserDir(h); err != nil {
		return nil, err
	}

	if err := paths.ensureCacheDB(h); err != nil {
		return nil, err
	}

	db, err := sql.Open("sqlite", dataSourceName(paths.CacheDB(h)))
	if err != nil {
		return nil, fmt.Errorf("store: open cache: %w", err)
	}

	rebuild, err := cacheNeedsRebuild(ctx, db)
	if err != nil {
		_ = db.Close()

		return nil, err
	}

	if rebuild {
		_ = db.Close()

		// A zero-length file is a first open, not a discard; the log says so.
		fresh := isEmptyFile(paths.CacheDB(h))

		if err := paths.removeCacheFiles(h); err != nil {
			return nil, err
		}

		if err := paths.ensureCacheDB(h); err != nil {
			return nil, err
		}

		db, err = sql.Open("sqlite", dataSourceName(paths.CacheDB(h)))
		if err != nil {
			return nil, fmt.Errorf("store: reopen cache: %w", err)
		}

		if err := paths.createCacheSchemaCleaningUp(ctx, h, db, create); err != nil {
			return nil, err
		}

		if fresh {
			logger.Info("store: cache created", "user_hash", h.prefix())
		} else {
			logger.Info("store: cache rebuilt", "user_hash", h.prefix())
		}
	}

	c := &Cache{db: db, paths: paths, hash: h, log: logger}

	if err := c.Touch(ctx, now); err != nil {
		_ = db.Close()

		return nil, err
	}

	return c, nil
}

// Close releases the cache's prepared statements and its database handle.
func (c *Cache) Close() error {
	c.stmtsMu.Lock()

	for _, st := range c.stmts {
		_ = st.Close()
	}

	c.stmts = nil

	c.stmtsMu.Unlock()

	return c.db.Close()
}

// prepared returns the statement prepared for sqlText, preparing and caching it
// the first time. The returned statement belongs to the pool-backed *sql.DB, so
// it is safe for concurrent use; an in-transaction caller binds it to its own
// transaction with tx.StmtContext (plan 3.1).
func (c *Cache) prepared(ctx context.Context, sqlText string) (*sql.Stmt, error) {
	c.stmtsMu.Lock()

	if st, ok := c.stmts[sqlText]; ok {
		c.stmtsMu.Unlock()

		return st, nil
	}

	c.stmtsMu.Unlock()

	st, err := c.db.PrepareContext(ctx, sqlText)
	if err != nil {
		return nil, err
	}

	c.stmtsMu.Lock()
	defer c.stmtsMu.Unlock()

	// A concurrent caller may have prepared the same text first; keep theirs and
	// drop ours so the cache holds one statement per text.
	if existing, ok := c.stmts[sqlText]; ok {
		_ = st.Close()

		return existing, nil
	}

	if c.stmts == nil {
		c.stmts = make(map[string]*sql.Stmt)
	}

	c.stmts[sqlText] = st

	return st, nil
}

// txStmt binds sqlText's cached statement to tx, so the transaction reuses the
// parsed program instead of re-parsing the SQL. The returned statement is
// closed when the transaction ends (database/sql owns it), so callers never
// close it.
func (c *Cache) txStmt(ctx context.Context, tx *sql.Tx, sqlText string) (*sql.Stmt, error) {
	st, err := c.prepared(ctx, sqlText)
	if err != nil {
		return nil, err
	}

	return tx.StmtContext(ctx, st), nil
}

// execTx runs a write statement from the cache bound to tx (plan 3.1).
func (c *Cache) execTx(ctx context.Context, tx *sql.Tx, sqlText string, args ...any) (sql.Result, error) {
	st, err := c.txStmt(ctx, tx, sqlText)
	if err != nil {
		return nil, err
	}

	return st.ExecContext(ctx, args...)
}

// Hash returns the user-key hash this cache belongs to.
func (c *Cache) Hash() UserHash {
	return c.hash
}

// Paths returns the data-directory layout this cache lives in.
func (c *Cache) Paths() Paths {
	return c.paths
}

// cacheNeedsRebuild probes the file and reports whether it must be discarded
// and rebuilt. An equal schema version with every required object present is
// kept; a missing meta/schema_version, a different version, a dropped table and
// a non-SQLite/corrupt file are all rebuilds. A transient error (lock, I/O) is
// returned so a live cache is never destroyed to paper over it.
func cacheNeedsRebuild(ctx context.Context, db *sql.DB) (bool, error) {
	var version string

	err := db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version)
	if err != nil {
		// An absent schema_version row is a cache we cannot trust: rebuild.
		if errors.Is(err, sql.ErrNoRows) || isCacheCorruption(err) {
			return true, nil
		}

		return false, fmt.Errorf("store: probe cache: %w", err)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		return true, nil
	}

	// One scan of sqlite_master rather than a query per required object: every
	// open pays for the probe, and a warm cache opens on the hot path hundreds of
	// times a minute (TESTING §7 treats open cost as a budget).
	present := make(map[string]bool, len(cacheRequiredObjects()))

	rows, err := db.QueryContext(ctx, `SELECT name, type FROM sqlite_master`)
	if err != nil {
		return false, fmt.Errorf("store: inspect cache schema: %w", err)
	}

	defer func() { _ = rows.Close() }()

	for rows.Next() {
		var name, kind string

		if err := rows.Scan(&name, &kind); err != nil {
			return false, fmt.Errorf("store: inspect cache schema: %w", err)
		}

		present[name] = true
	}

	if err := rows.Err(); err != nil {
		return false, fmt.Errorf("store: inspect cache schema: %w", err)
	}

	for _, name := range cacheRequiredObjects() {
		if !present[name] {
			return true, nil
		}
	}

	return false, nil
}

// isCacheCorruption reports whether err means the file is not a usable cache:
// SQLITE_NOTADB or SQLITE_CORRUPT, or SQLITE_ERROR from the first probe, which
// on a fresh/empty file is "no such table: meta". Lock, busy and I/O errors are
// not corruption and must be returned, never swallowed by a rebuild.
func isCacheCorruption(err error) bool {
	var se *sqlite.Error
	if !errors.As(err, &se) {
		return false
	}

	switch se.Code() {
	case sqlite3.SQLITE_NOTADB, sqlite3.SQLITE_CORRUPT, sqlite3.SQLITE_ERROR:
		return true
	default:
		return false
	}
}

// createCacheSchemaCleaningUp runs create over db and, on failure, closes the
// handle and removes cache.db and its sidecars so no half-created husk can
// survive; the next open then retries cleanly. create is a parameter so the
// failure path is testable without a process-global seam (TESTING §11.5).
func (p Paths) createCacheSchemaCleaningUp(
	ctx context.Context, h UserHash, db *sql.DB, create func(context.Context, *sql.DB) error,
) error {
	if err := create(ctx, db); err != nil {
		_ = db.Close()
		// A half-created schema rolls back to an empty file; remove it so the
		// next open retries cleanly rather than tripping on a husk.
		_ = p.removeCacheFiles(h)

		return err
	}

	return nil
}

// createCacheSchema applies the whole schema and records the version in one
// transaction, so DDL, the FTS virtual table and the version commit together.
func createCacheSchema(ctx context.Context, db *sql.DB) error {
	tx, err := db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin cache schema: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if _, err := tx.ExecContext(ctx, cacheSchema); err != nil {
		return fmt.Errorf("store: create cache schema: %w", err)
	}

	if _, err := tx.ExecContext(ctx,
		`INSERT INTO meta (key, value) VALUES ('schema_version', ?)`,
		strconv.Itoa(cacheSchemaVersion)); err != nil {
		return fmt.Errorf("store: record cache schema version: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit cache schema: %w", err)
	}

	return nil
}

// Touch stamps meta.last_used with now, so the idle sweep can see when the
// cache was last used. It is how a cache opened or written by the worker stays
// warm (SPEC §9.5). The caller owns the clock.
func (c *Cache) Touch(ctx context.Context, now time.Time) error {
	if _, err := c.db.ExecContext(ctx, `
		INSERT INTO meta (key, value) VALUES ('last_used', ?)
		ON CONFLICT(key) DO UPDATE SET value = excluded.value`,
		strconv.FormatInt(now.Unix(), 10)); err != nil {
		return fmt.Errorf("store: touch cache: %w", err)
	}

	return nil
}

// LastUsed returns the cache's last_used marker and whether one is present.
func (c *Cache) LastUsed(ctx context.Context) (time.Time, bool, error) {
	var value string

	err := c.db.QueryRowContext(ctx,
		`SELECT value FROM meta WHERE key = 'last_used'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false, nil
	}

	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: read cache last_used: %w", err)
	}

	secs, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		return time.Time{}, false, fmt.Errorf("store: parse cache last_used: %w", err)
	}

	return time.Unix(secs, 0).UTC(), true, nil
}

// ensureCacheDB pre-creates cache.db with mode 0600 so SQLite's own creation
// (which follows the umask) cannot leave it group- or world-readable. SQLite
// then creates -wal and -shm with the same mode.
func (p Paths) ensureCacheDB(h UserHash) error {
	f, err := os.OpenFile(p.CacheDB(h), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("store: create cache.db: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("store: close cache.db: %w", err)
	}

	return nil
}

// isEmptyFile reports whether path is a zero-length file (a fresh open).
func isEmptyFile(path string) bool {
	info, err := os.Stat(path)
	if err != nil {
		return false
	}

	return info.Size() == 0
}

// removeCacheFiles deletes one user's cache.db and its WAL sidecars. It leaves
// uploads/ and velo.db untouched: drafts are not cache, and velo.db is shared.
func (p Paths) removeCacheFiles(h UserHash) error {
	base := p.CacheDB(h)

	for _, path := range []string{base, base + "-wal", base + "-shm"} {
		if err := os.Remove(path); err != nil && !errors.Is(err, os.ErrNotExist) {
			return fmt.Errorf("store: remove cache file: %w", err)
		}
	}

	return nil
}

// RemoveUserCache deletes one user's cache.db and its WAL sidecars (031, SPEC
// §9.5). It leaves uploads/ and velo.db untouched, and a missing cache is a
// success (idempotent), so DELETE /api/cache can retry safely. The caller must
// stop the user's worker first so no writer recreates the file mid-remove; the
// next cache open rebuilds it.
func (p Paths) RemoveUserCache(h UserHash) error {
	if _, err := ParseUserHash(string(h)); err != nil {
		return fmt.Errorf("store: remove cache: %w", err)
	}

	return p.removeCacheFiles(h)
}

// cacheReadOnlyDSN builds the read-only DSN the idle sweep uses to probe
// last_used. It writes nothing (so it never refreshes the marker); SQLite may
// still create -wal/-shm sidecars, which the delete path removes.
func cacheReadOnlyDSN(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	u.RawQuery = url.Values{"mode": []string{"ro"}}.Encode()

	return u.String()
}

// ErrCacheMissing reports that a read-only cache open found no cache.db: the
// worker has not created it yet, so the API answers 503 syncing (013). It is a
// distinct sentinel so a handler can tell "not synced yet" from a real error.
var ErrCacheMissing = errors.New("store: cache missing")

// OpenCacheRead opens a user's cache read-only for an API read request (013,
// plan §2.2). It never creates, rebuilds or touches the file: a missing cache is
// ErrCacheMissing (a 503, never a write), and meta.last_used is left alone so a
// reader cannot keep an idle cache warm. The returned handle shares the Cache
// read methods; writes fail at SQLite. It is the reader half of the worker's
// single-writer split.
func OpenCacheRead(ctx context.Context, paths Paths, h UserHash, logger *slog.Logger) (*Cache, error) {
	if _, err := ParseUserHash(string(h)); err != nil {
		return nil, fmt.Errorf("store: open cache read: %w", err)
	}

	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	path := paths.CacheDB(h)
	if _, err := os.Stat(path); err != nil {
		if errors.Is(err, os.ErrNotExist) {
			return nil, fmt.Errorf("store: open cache read: %w", ErrCacheMissing)
		}

		return nil, fmt.Errorf("store: stat cache: %w", err)
	}

	// A zero-length or non-SQLite file is a cache the worker has not finished
	// creating: report it missing rather than letting a query fail confusingly.
	if isEmptyFile(path) {
		return nil, fmt.Errorf("store: open cache read: %w", ErrCacheMissing)
	}

	db, err := sql.Open("sqlite", cacheReadOnlyDSN(path))
	if err != nil {
		return nil, fmt.Errorf("store: open cache read: %w", err)
	}

	if err := db.PingContext(ctx); err != nil {
		_ = db.Close()

		// A file that is not yet a usable cache (still being written, or
		// corrupt) is treated as missing so the API can retry, never rebuild.
		return nil, fmt.Errorf("store: open cache read: %w", ErrCacheMissing)
	}

	c := &Cache{db: db, paths: paths, hash: h, log: logger}

	// A read handle must observe the schema-version row; a cache mid-creation
	// (no meta table) is "not yet synced".
	var version string
	if err := db.QueryRowContext(ctx,
		`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		_ = db.Close()

		return nil, fmt.Errorf("store: open cache read: %w", ErrCacheMissing)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		_ = db.Close()

		return nil, fmt.Errorf("store: open cache read: schema %s is not current: %w", version, ErrCacheMissing)
	}

	return c, nil
}
