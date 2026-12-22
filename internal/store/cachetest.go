package store

import (
	"context"
	"io"
	"os"
	"path/filepath"
	"sync"
	"time"
)

// The unit tier opens hundreds of caches, and every OpenCache on an empty file
// pays for SQLite parsing the whole schema (TESTING §7: "SQLite databases are
// created from a prepared schema rather than by running migrations per test").
// cacheTemplateDir holds one schema-built cache.db, made once per process, and
// SeedCache copies it into a test's data directory so its first OpenCache only
// probes the already-current schema. SeedCache is a test-facing helper; no
// production path calls it.
type cacheTemplate struct {
	once sync.Once
	dir  string
	err  error
}

var veloTemplate cacheTemplate //nolint:gochecknoglobals // one migrated velo.db per test process, built once by sync.Once

var seedTemplate cacheTemplate //nolint:gochecknoglobals // one prepared schema per test process, built once by sync.Once

// SeedCache copies the prepared, current-schema cache.db into paths for h, so a
// test's following OpenCache keeps it instead of rebuilding the schema. The copy
// is empty of rows; OpenCache stamps meta.last_used. Each caller seeds its own
// paths, so concurrent tests never share a file.
func SeedCache(ctx context.Context, paths Paths, h UserHash) error {
	seedTemplate.once.Do(func() {
		seedTemplate.dir, seedTemplate.err = buildCacheTemplate(ctx)
	})

	if seedTemplate.err != nil {
		return seedTemplate.err
	}

	if _, err := ParseUserHash(string(h)); err != nil {
		return err
	}

	if err := paths.EnsureUserDir(h); err != nil {
		return err
	}

	src, err := os.Open(filepath.Join(seedTemplate.dir, "cache.db"))
	if err != nil {
		return err
	}

	defer func() { _ = src.Close() }()

	if err := paths.ensureCacheDB(h); err != nil {
		return err
	}

	dst, err := os.OpenFile(paths.CacheDB(h), os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()

		return err
	}

	return dst.Close()
}

// buildCacheTemplate creates a temporary data directory and opens a cache so the
// real schema path runs, then closes it and returns the user directory holding
// cache.db. A clean close checkpoints the WAL, leaving the schema in cache.db
// alone. The directory lives for the process (the OS cleans it up), so it never
// races a test copying it.
func buildCacheTemplate(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "velo-cache-template-")
	if err != nil {
		return "", err
	}

	paths := NewPaths(dir)
	h := UserKey{IMAPHost: "template.invalid", IMAPPort: 993, Username: "template"}.Hash()

	c, err := OpenCache(ctx, paths, h, nil, time.Unix(1, 0).UTC())
	if err != nil {
		return "", err
	}

	if err := c.Close(); err != nil {
		return "", err
	}

	return paths.UserDir(h), nil
}

// SeedVelo copies a prepared, fully migrated velo.db into dataDir, so the test's
// following Open finds the schema current and skips every migration step. Like
// SeedCache it is a test-facing helper; no production path calls it, and each
// caller seeds its own directory.
func SeedVelo(ctx context.Context, dataDir string) error {
	veloTemplate.once.Do(func() {
		veloTemplate.dir, veloTemplate.err = buildVeloTemplate(ctx)
	})

	if veloTemplate.err != nil {
		return veloTemplate.err
	}

	paths := NewPaths(dataDir)

	if err := paths.ensureBase(); err != nil {
		return err
	}

	src, err := os.Open(NewPaths(veloTemplate.dir).VeloDB())
	if err != nil {
		return err
	}

	defer func() { _ = src.Close() }()

	dst, err := os.OpenFile(paths.VeloDB(), os.O_WRONLY|os.O_CREATE|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	if _, err := io.Copy(dst, src); err != nil {
		_ = dst.Close()

		return err
	}

	return dst.Close()
}

// buildVeloTemplate runs the real Open against a temporary data directory, then
// closes it so the WAL is checkpointed into velo.db, and returns the directory.
func buildVeloTemplate(ctx context.Context) (string, error) {
	dir, err := os.MkdirTemp("", "velo-db-template-")
	if err != nil {
		return "", err
	}

	v, err := Open(ctx, dir, nil)
	if err != nil {
		return "", err
	}

	if err := v.Close(); err != nil {
		return "", err
	}

	return dir, nil
}
