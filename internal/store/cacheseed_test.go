package store

import (
	"context"
	"strconv"
	"testing"
)

// TestSeedCacheProducesCurrentSchema proves the test helper copies a cache that
// OpenCache keeps as-is: the prepared file already carries every required
// object and the current schema version, so a test's first open only probes it
// instead of parsing and creating the schema (TESTING §7).
func TestSeedCacheProducesCurrentSchema(t *testing.T) {
	t.Parallel()

	paths, hash := newCachePaths(t)

	if err := SeedCache(context.Background(), paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(context.Background(), paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	names := tableNames(t, c.db)
	for _, want := range cacheRequiredObjects() {
		if !names[want] {
			t.Errorf("seeded cache missing %q", want)
		}
	}

	var version string
	if err := c.db.QueryRow(`SELECT value FROM meta WHERE key = 'schema_version'`).Scan(&version); err != nil {
		t.Fatalf("read schema_version: %v", err)
	}

	if version != strconv.Itoa(cacheSchemaVersion) {
		t.Errorf("schema_version = %q, want %d", version, cacheSchemaVersion)
	}
}

// TestSeedCacheRefusesForgedHash proves the helper validates the user hash
// before touching the filesystem, like the other cache entry points.
func TestSeedCacheRefusesForgedHash(t *testing.T) {
	t.Parallel()

	paths, _ := newCachePaths(t)

	if err := SeedCache(context.Background(), paths, UserHash("../escape")); err == nil {
		t.Fatal("SeedCache(../escape) = nil, want an error")
	}
}
