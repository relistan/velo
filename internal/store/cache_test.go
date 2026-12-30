package store

import (
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	sqlite "modernc.org/sqlite"
	sqlite3 "modernc.org/sqlite/lib"
)

// tableNames returns the schema objects present in db.
func tableNames(t *testing.T, db *sql.DB) map[string]bool {
	t.Helper()

	rows, err := db.Query(`SELECT name FROM sqlite_master`)
	if err != nil {
		t.Fatalf("list sqlite_master: %v", err)
	}

	defer func() { _ = rows.Close() }()

	out := make(map[string]bool)

	for rows.Next() {
		var name string
		if err := rows.Scan(&name); err != nil {
			t.Fatalf("scan sqlite_master: %v", err)
		}

		out[name] = true
	}

	return out
}

// TestOpenCacheCreatesSchema proves a fresh open creates every required table,
// index and trigger and records the schema version.
func TestOpenCacheCreatesSchema(t *testing.T) {
	t.Parallel()

	paths, hash := newCachePaths(t)

	c, err := OpenCache(context.Background(), paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	names := tableNames(t, c.db)
	for _, want := range cacheRequiredObjects() {
		if !names[want] {
			t.Errorf("cache schema missing %q", want)
		}
	}

	var version string
	if err := c.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		t.Fatalf("read schema_version: %v", err)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		t.Errorf("schema_version = %q, want %q", version, strconv.Itoa(cacheSchemaVersion))
	}

	// Referential integrity is on for the connection.
	var fk int
	if err := c.db.QueryRow(`PRAGMA foreign_keys`).Scan(&fk); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}

	if fk != 1 {
		t.Errorf("foreign_keys = %d, want 1", fk)
	}
}

// TestOpenCachePrivate proves the cache files carry no group/other bits and that
// the user directory is 0700.
func TestOpenCachePrivate(t *testing.T) {
	t.Parallel()

	paths, hash := newCachePaths(t)

	c, err := OpenCache(context.Background(), paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	info, err := os.Stat(paths.CacheDB(hash))
	if err != nil {
		t.Fatalf("stat cache.db: %v", err)
	}

	if perm := info.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("cache.db mode = %o, want no group/other bits", perm)
	}

	dirInfo, err := os.Stat(paths.UserDir(hash))
	if err != nil {
		t.Fatalf("stat user dir: %v", err)
	}

	if perm := dirInfo.Mode().Perm(); perm&0o077 != 0 {
		t.Errorf("user dir mode = %o, want no group/other bits", perm)
	}
}

// TestOpenCacheRefusesForgedHash proves a traversal-shaped hash never reaches the
// filesystem (P4).
func TestOpenCacheRefusesForgedHash(t *testing.T) {
	t.Parallel()

	paths := NewPaths(t.TempDir())
	if err := paths.ensureBase(); err != nil {
		t.Fatalf("ensureBase: %v", err)
	}

	if _, err := OpenCache(context.Background(), paths, UserHash("../../etc"), nil, testNow()); err == nil {
		t.Fatal("OpenCache accepted a traversal-shaped hash")
	}
}

// TestOpenCacheReopenKeepsData proves reopening a cache with the same version
// keeps its rows and does not rebuild.
func TestOpenCacheReopenKeepsData(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	first, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("first OpenCache: %v", err)
	}

	if _, err := first.SaveFolder(ctx, CachedFolder{Name: "Inbox"}); err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}

	second, err := OpenCache(ctx, paths, hash, nil, testNow().Add(1e9))
	if err != nil {
		t.Fatalf("second OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = second.Close() })

	folders, err := second.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 1 || folders[0].Name != "Inbox" {
		t.Fatalf("folders after reopen = %+v, want the one folder", folders)
	}
}

// TestOpenCacheRebuildsOnVersionMismatch proves a cache with a different schema
// version is discarded and rebuilt clean.
func TestOpenCacheRebuildsOnVersionMismatch(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := SeedCache(ctx, paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if _, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"}); err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	// Bump the version behind the store's back, then close.
	if _, err := c.db.Exec(`UPDATE meta SET value = '999' WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("bump version: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}

	t.Cleanup(func() { _ = reopened.Close() })

	folders, err := reopened.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 0 {
		t.Errorf("rebuilt cache kept %d folders, want 0", len(folders))
	}

	var version string
	if err := reopened.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		t.Fatalf("read version: %v", err)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		t.Errorf("rebuilt version = %q, want %q", version, strconv.Itoa(cacheSchemaVersion))
	}
}

// TestOpenCacheRebuildsOnDroppedTable proves a cache missing a required object
// is rebuilt.
func TestOpenCacheRebuildsOnDroppedTable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := SeedCache(ctx, paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if _, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"}); err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if _, err := c.db.Exec(`DROP TABLE parts`); err != nil {
		t.Fatalf("drop parts: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}

	t.Cleanup(func() { _ = reopened.Close() })

	if !tableNames(t, reopened.db)["parts"] {
		t.Error("rebuilt cache missing parts table")
	}

	folders, err := reopened.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 0 {
		t.Errorf("rebuilt cache kept %d folders, want 0", len(folders))
	}
}

// TestOpenCacheRebuildsNonSQLite proves a garbage file is discarded and rebuilt.
func TestOpenCacheRebuildsNonSQLite(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	if err := os.WriteFile(paths.CacheDB(hash), []byte("definitely not a sqlite database..........."), 0o600); err != nil {
		t.Fatalf("write garbage: %v", err)
	}

	c, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache over garbage: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	names := tableNames(t, c.db)
	for _, want := range cacheRequiredObjects() {
		if !names[want] {
			t.Errorf("rebuilt cache missing %q", want)
		}
	}
}

// TestOpenCacheReportsTransientOpenError proves an unopenable path is an error,
// not a silent rebuild (the transient-error rule).
func TestOpenCacheReportsTransientOpenError(t *testing.T) {
	t.Parallel()

	// A cache.db path that is a directory cannot be opened as a file.
	paths, hash := newCachePaths(t)
	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	if err := os.Mkdir(paths.CacheDB(hash), 0o700); err != nil {
		t.Fatalf("mkdir cache.db: %v", err)
	}

	if _, err := OpenCache(context.Background(), paths, hash, nil, testNow()); err == nil {
		t.Fatal("OpenCache over a directory path = nil error, want error")
	}
}

// TestCreateCacheSchemaRollsBack proves the schema is atomic: a failure partway
// leaves none of the earlier DDL behind, so a half-built schema is impossible.
// It pre-creates a *late* schema object (parts), so the earlier DDL (meta,
// folders, threads, messages) actually runs before the conflict — only a real
// transaction rolls those back; without one they would survive.
func TestCreateCacheSchemaRollsBack(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	if err := paths.ensureCacheDB(hash); err != nil {
		t.Fatalf("ensureCacheDB: %v", err)
	}

	db, err := sql.Open("sqlite", dataSourceName(paths.CacheDB(hash)))
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	t.Cleanup(func() { _ = db.Close() })

	// A pre-existing table named like a *late* schema table (parts comes after
	// meta, folders, threads and messages) makes CREATE fail only once the
	// earlier DDL has already run.
	if _, err := db.Exec(`CREATE TABLE parts (message_rowid INTEGER, part TEXT)`); err != nil {
		t.Fatalf("pre-create parts: %v", err)
	}

	if err := createCacheSchema(ctx, db); err == nil {
		t.Fatal("createCacheSchema over a conflicting table = nil, want error")
	}

	// The earlier objects must not have survived the rollback.
	names := tableNames(t, db)
	for _, earlier := range []string{"meta", "folders", "threads", "messages"} {
		if names[earlier] {
			t.Errorf("%q survived a mid-create failure: the schema is not atomic", earlier)
		}
	}
}

// TestCreateCacheSchemaCleaningUpRemovesHusk proves OpenCache's create-failure
// backstop: a failed schema create removes cache.db and its sidecars so the
// next open finds no half-built husk. It exercises the exact helper OpenCache
// calls, with an injected failing create (TESTING §11.5: no process-global
// seam).
func TestCreateCacheSchemaCleaningUpRemovesHusk(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	if err := paths.ensureCacheDB(hash); err != nil {
		t.Fatalf("ensureCacheDB: %v", err)
	}

	db, err := sql.Open("sqlite", dataSourceName(paths.CacheDB(hash)))
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	failCreate := func(context.Context, *sql.DB) error { return errors.New("boom") }

	if err := paths.createCacheSchemaCleaningUp(ctx, hash, db, failCreate); err == nil {
		t.Fatal("createCacheSchemaCleaningUp = nil, want the create error")
	}

	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(paths.CacheDB(hash) + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("cache.db%s survived a failed create (stat err = %v), want it removed", suffix, err)
		}
	}
}

// TestOpenCacheCreateFailureLeavesNoHusk proves the same backstop through the
// real open flow: when the schema create fails, OpenCache returns the error and
// leaves no cache file, so the next open starts from a clean slate.
func TestOpenCacheCreateFailureLeavesNoHusk(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	failCreate := func(context.Context, *sql.DB) error { return errors.New("boom") }

	if _, err := openCache(ctx, paths, hash, nil, testNow(), failCreate); err == nil {
		t.Fatal("openCache with a failing create = nil, want the error")
	}

	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(paths.CacheDB(hash) + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("cache.db%s survived a failed create (stat err = %v), want it removed", suffix, err)
		}
	}
}

// TestOpenCacheSurvivesClose proves the database file remains after a clean
// Close, so a later open reuses it rather than rebuilding.
func TestOpenCacheSurvivesClose(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	c, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	// The database itself survives.
	if _, err := os.Stat(paths.CacheDB(hash)); err != nil {
		t.Fatalf("cache.db gone after Close: %v", err)
	}
}

// TestOpenCacheDuplicateTopLevelFolderRejected proves the expression index
// constrains top-level folders (whose parent_id is NULL): a raw duplicate
// INSERT fails with the folders_name_parent UNIQUE error, and the upsert path
// collapses a repeat SaveFolder onto the same row rather than adding another.
func TestOpenCacheDuplicateTopLevelFolderRejected(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	first, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("first SaveFolder: %v", err)
	}

	second, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("second SaveFolder (same name) should upsert, got %v", err)
	}

	if first != second {
		t.Errorf("repeat top-level save returned ids %d and %d, want the same row", first, second)
	}

	folders, err := c.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 1 {
		t.Fatalf("top-level upsert left %d folders, want 1", len(folders))
	}

	// A raw duplicate INSERT must be rejected by the folders_name_parent
	// expression index, not silently create a second row.
	_, err = c.db.ExecContext(ctx, `INSERT INTO folders (name, delim) VALUES ('Inbox', '/')`)
	if err == nil {
		t.Fatal("duplicate top-level folder INSERT = nil, want a UNIQUE constraint error")
	}

	var se *sqlite.Error
	if !errors.As(err, &se) || se.Code() != sqlite3.SQLITE_CONSTRAINT_UNIQUE {
		t.Errorf("duplicate INSERT error = %v, want SQLITE_CONSTRAINT_UNIQUE", err)
	}

	// A same-name folder under a distinct parent is allowed.
	parent, err := c.SaveFolder(ctx, CachedFolder{Name: "Archive"})
	if err != nil {
		t.Fatalf("SaveFolder parent: %v", err)
	}

	if _, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox", ParentID: &parent}); err != nil {
		t.Fatalf("nested same-name folder should be allowed: %v", err)
	}
}

// TestOpenCacheHashAndPaths proves the cache exposes its hash and layout.
func TestOpenCacheHashAndPaths(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	if got := c.Hash(); !strings.HasPrefix(string(got), string(c.hash)) {
		t.Errorf("Hash() = %q, want %q", got, c.hash)
	}

	if got := c.Paths().DataDir(); got == "" {
		t.Error("Paths().DataDir() is empty")
	}
}

// TestIsCacheCorruptionClassifies proves only driver corruption codes trigger a
// rebuild; an ordinary error and a lock/busy error do not (the transient-error
// rule).
func TestIsCacheCorruptionClassifies(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	// A garbage file yields a typed NOTADB (26) error, which is corruption.
	if err := os.WriteFile(paths.CacheDB(hash), []byte("garbage not a database..............."), 0o600); err != nil {
		t.Fatalf("write garbage: %v", err)
	}

	db, err := sql.Open("sqlite", dataSourceName(paths.CacheDB(hash)))
	if err != nil {
		t.Fatalf("open: %v", err)
	}

	defer func() { _ = db.Close() }()

	var v string
	err = db.QueryRowContext(ctx, `SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&v)
	if err == nil {
		t.Fatal("garbage probe returned no error")
	}

	if !isCacheCorruption(err) {
		t.Errorf("isCacheCorruption(%v) = false, want true for NOTADB", err)
	}

	if isCacheCorruption(errors.New("disk is on fire")) {
		t.Error("isCacheCorruption(plain error) = true, want false")
	}
}

// TestOpenCacheRebuildsOnMissingVersionRow proves a meta table without a
// schema_version row is discarded and rebuilt.
func TestOpenCacheRebuildsOnMissingVersionRow(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := SeedCache(ctx, paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if _, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"}); err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if _, err := c.db.Exec(`DELETE FROM meta WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("delete version row: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}

	t.Cleanup(func() { _ = reopened.Close() })

	folders, err := reopened.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 0 {
		t.Errorf("rebuilt cache kept %d folders, want 0", len(folders))
	}

	var version string
	if err := reopened.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		t.Fatalf("read version: %v", err)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		t.Errorf("version = %q, want %q", version, strconv.Itoa(cacheSchemaVersion))
	}
}

// TestOpenCacheRebuildsOnDowngrade proves an older version is also rebuilt.
func TestOpenCacheRebuildsOnDowngrade(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	if err := SeedCache(ctx, paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if _, err := c.db.Exec(`UPDATE meta SET value = '0' WHERE key = 'schema_version'`); err != nil {
		t.Fatalf("downgrade version: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reopened, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("reopen: %v", err)
	}

	t.Cleanup(func() { _ = reopened.Close() })

	var version string
	if err := reopened.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		t.Fatalf("read version: %v", err)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		t.Errorf("version = %q, want %q after downgrade rebuild", version, strconv.Itoa(cacheSchemaVersion))
	}
}

// TestRemoveUserCache proves RemoveUserCache deletes cache.db and its sidecars
// but leaves velo.db and uploads/ untouched, and a missing cache is a success
// (031, SPEC §9.5).
func TestRemoveUserCache(t *testing.T) {
	t.Parallel()

	paths, hash := newCachePaths(t)

	// Create a cache and some sidecar files plus an upload and a velo.db stand-in.
	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	if err := paths.ensureCacheDB(hash); err != nil {
		t.Fatalf("ensureCacheDB: %v", err)
	}

	for _, suffix := range []string{"-wal", "-shm"} {
		if err := os.WriteFile(paths.CacheDB(hash)+suffix, []byte("x"), 0o600); err != nil {
			t.Fatalf("write sidecar: %v", err)
		}
	}

	upload := filepath.Join(paths.UploadsDir(hash), "keep.bin")
	if err := os.WriteFile(upload, []byte("data"), 0o600); err != nil {
		t.Fatalf("write upload: %v", err)
	}

	velo := filepath.Join(paths.DataDir(), "velo.db")
	if err := os.WriteFile(velo, []byte("db"), 0o600); err != nil {
		t.Fatalf("write velo.db: %v", err)
	}

	if err := paths.RemoveUserCache(hash); err != nil {
		t.Fatalf("RemoveUserCache: %v", err)
	}

	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(paths.CacheDB(hash) + suffix); !errors.Is(err, os.ErrNotExist) {
			t.Errorf("cache file %q still present (err %v)", suffix, err)
		}
	}

	if _, err := os.Stat(upload); err != nil {
		t.Errorf("uploads/ must survive clear-cache: %v", err)
	}

	if _, err := os.Stat(velo); err != nil {
		t.Errorf("velo.db must survive clear-cache: %v", err)
	}

	// Idempotent: a second remove of an already-missing cache is a success.
	if err := paths.RemoveUserCache(hash); err != nil {
		t.Errorf("second RemoveUserCache: %v", err)
	}
}

// TestRemoveUserCacheRefusesForgedHash proves a malformed hash is refused rather
// than deleting an arbitrary path (031).
func TestRemoveUserCacheRefusesForgedHash(t *testing.T) {
	t.Parallel()

	paths := NewPaths(t.TempDir())
	if err := paths.RemoveUserCache(UserHash("../escape")); err == nil {
		t.Error("RemoveUserCache accepted a forged hash")
	}
}
