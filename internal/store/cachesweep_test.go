package store

import (
	"context"
	"os"
	"testing"
	"time"
)

// openCacheFor opens a cache for hash with a given last_used instant. Seeded,
// because parallel schema creation contends on SQLite's global allocator lock.
func openCacheFor(t *testing.T, paths Paths, hash UserHash, now time.Time) {
	t.Helper()

	if err := SeedCache(context.Background(), paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(context.Background(), paths, hash, nil, now)
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}
}

// cacheExists reports whether a user's cache.db is present.
func cacheExists(paths Paths, hash UserHash) bool {
	_, err := os.Stat(paths.CacheDB(hash))

	return err == nil
}

// TestSweepCachesRemovesIdle proves a cache older than idleFor is removed, a
// fresh one is kept, and uploads/ and velo.db survive.
func TestSweepCachesRemovesIdle(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, _ := newCachePaths(t)

	// A real velo.db in the same data dir, to prove the sweep never touches it.
	if err := SeedVelo(ctx, paths.DataDir()); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	velo, err := Open(ctx, paths.DataDir(), nil)
	if err != nil {
		t.Fatalf("Open velo: %v", err)
	}

	t.Cleanup(func() { _ = velo.Close() })

	idleHash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "idle"}.Hash()
	freshHash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "fresh"}.Hash()

	now := testNow()
	idle := now.Add(-40 * 24 * time.Hour)
	openCacheFor(t, paths, idleHash, idle)
	openCacheFor(t, paths, freshHash, now)

	// Give the idle user an uploads file to prove it survives.
	if err := os.WriteFile(paths.UploadsDir(idleHash)+"/draft.bin", []byte("x"), 0o600); err != nil {
		t.Fatalf("cannot write uploads marker: %v", err)
	}

	removed, err := SweepCaches(ctx, paths, now, 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("SweepCaches: %v", err)
	}

	if len(removed) != 1 || removed[0] != idleHash {
		t.Errorf("removed = %v, want [%s]", removed, idleHash)
	}

	if cacheExists(paths, idleHash) {
		t.Error("idle cache survived the sweep")
	}

	if !cacheExists(paths, freshHash) {
		t.Error("fresh cache was removed")
	}

	// uploads/ survives the cache delete.
	if _, err := os.Stat(paths.UploadsDir(idleHash) + "/draft.bin"); err != nil {
		t.Errorf("uploads removed by cache sweep: %v", err)
	}

	// velo.db is untouched.
	if _, err := os.Stat(paths.VeloDB()); err != nil {
		t.Errorf("velo.db removed by cache sweep: %v", err)
	}
}

// TestSweepCachesKeepsJustBeforeCutoff proves a cache right at the edge is kept.
func TestSweepCachesKeepsJustBeforeCutoff(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, _ := newCachePaths(t)

	now := testNow()
	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "edge"}.Hash()

	// 29 days old, with a 30-day cutoff: kept.
	openCacheFor(t, paths, hash, now.Add(-29*24*time.Hour))

	removed, err := SweepCaches(ctx, paths, now, 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("SweepCaches: %v", err)
	}

	if len(removed) != 0 {
		t.Errorf("removed = %v, want none (just before cutoff)", removed)
	}

	if !cacheExists(paths, hash) {
		t.Error("cache just before the cutoff was removed")
	}
}

// TestSweepCachesSkipsInUse proves an in-use cache is kept even when idle.
func TestSweepCachesSkipsInUse(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, _ := newCachePaths(t)

	now := testNow()
	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "busy"}.Hash()

	openCacheFor(t, paths, hash, now.Add(-100*24*time.Hour))

	removed, err := SweepCaches(ctx, paths, now, 30*24*time.Hour, func(h UserHash) bool { return h == hash })
	if err != nil {
		t.Fatalf("SweepCaches: %v", err)
	}

	if len(removed) != 0 {
		t.Errorf("removed = %v, want none (in use)", removed)
	}

	if !cacheExists(paths, hash) {
		t.Error("in-use cache was removed")
	}
}

// TestSweepCachesSkipsUndatable proves a cache whose marker cannot be read is
// skipped, not guessed idle.
func TestSweepCachesSkipsUndatable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, _ := newCachePaths(t)

	now := testNow()
	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "broken"}.Hash()

	// A directory that is not a valid cache at all.
	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	if err := os.WriteFile(paths.CacheDB(hash), []byte("not a database"), 0o600); err != nil {
		t.Fatalf("write garbage: %v", err)
	}

	removed, err := SweepCaches(ctx, paths, now, 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("SweepCaches: %v", err)
	}

	if len(removed) != 0 {
		t.Errorf("removed = %v, want none (undatable)", removed)
	}

	if !cacheExists(paths, hash) {
		t.Error("undatable cache was removed instead of skipped")
	}
}

// TestSweepCachesIdempotent proves a second sweep with the same now removes
// nothing new.
func TestSweepCachesIdempotent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, _ := newCachePaths(t)

	now := testNow()
	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "once"}.Hash()

	openCacheFor(t, paths, hash, now.Add(-100*24*time.Hour))

	first, err := SweepCaches(ctx, paths, now, 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("first SweepCaches: %v", err)
	}

	if len(first) != 1 {
		t.Fatalf("first sweep removed %d, want 1", len(first))
	}

	second, err := SweepCaches(ctx, paths, now, 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("second SweepCaches: %v", err)
	}

	if len(second) != 0 {
		t.Errorf("second sweep removed %d, want 0 (idempotent)", len(second))
	}
}

// TestSweepCachesSkipsNonHashNames proves a directory that is not a user hash is
// ignored.
func TestSweepCachesSkipsNonHashNames(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, _ := newCachePaths(t)

	if err := os.MkdirAll(paths.UsersDir()+"/not-a-hash", 0o700); err != nil {
		t.Fatalf("MkdirAll: %v", err)
	}

	removed, err := SweepCaches(ctx, paths, testNow(), 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("SweepCaches: %v", err)
	}

	if len(removed) != 0 {
		t.Errorf("removed = %v, want none", removed)
	}
}

// TestSweepCachesMissingUsersDir proves a missing users/ is not an error.
func TestSweepCachesMissingUsersDir(t *testing.T) {
	t.Parallel()

	paths := NewPaths(t.TempDir())

	removed, err := SweepCaches(context.Background(), paths, testNow(), 30*24*time.Hour, nil)
	if err != nil {
		t.Fatalf("SweepCaches(no users dir) = %v, want nil", err)
	}

	if len(removed) != 0 {
		t.Errorf("removed = %v, want none", removed)
	}
}
