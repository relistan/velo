package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"velo/internal/testsupport"
)

// openTestStore opens a fresh velo.db inside a t.TempDir()-rooted data
// directory and closes it in t.Cleanup (TESTING.md §11.2).
func openTestStore(t *testing.T) *Velo {
	t.Helper()

	dataDir := t.TempDir()
	if err := SeedVelo(context.Background(), dataDir); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	v, err := Open(context.Background(), dataDir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	return v
}

// testNow is a fixed instant, so store tests never read the clock.
func testNow() time.Time {
	return time.Unix(1_700_000_000, 0).UTC()
}

// mustUser upserts a user with a generated key and returns it.
func mustUser(t *testing.T, v *Velo) User {
	t.Helper()

	rand := testsupport.Random(t)
	key := UserKey{
		IMAPHost: "imap.example.com",
		IMAPPort: 993,
		Username: "user-" + strconv.FormatInt(rand.Int63(), 36),
	}

	u, err := v.UpsertUser(context.Background(), key, testNow())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	return u
}

// newCachePaths returns a fresh paths layout and user hash for a cache test.
func newCachePaths(t *testing.T) (Paths, UserHash) {
	t.Helper()

	paths := NewPaths(t.TempDir())
	if err := paths.ensureBase(); err != nil {
		t.Fatalf("ensureBase: %v", err)
	}

	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}.Hash()

	return paths, hash
}

// openTestCache opens a fresh cache for a new user and closes it in cleanup.
func openTestCache(t *testing.T) *Cache {
	t.Helper()

	return openTestCacheAt(t, testNow())
}

// openTestCacheAt is openTestCache with an explicit last_used instant.
func openTestCacheAt(t *testing.T, now time.Time) *Cache {
	t.Helper()

	paths, hash := newCachePaths(t)

	if err := SeedCache(context.Background(), paths, hash); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}

	c, err := OpenCache(context.Background(), paths, hash, nil, now)
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() {
		if err := c.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	return c
}

// openTestStoreSteps opens a fresh velo.db in a t.TempDir() and migrates it
// through exactly steps, so a test can create a pre-current schema (025's
// migration backfill test). Cleanup closes it.
func openTestStoreSteps(t *testing.T, steps []migration) *Velo {
	t.Helper()

	v, err := openWithSteps(context.Background(), t.TempDir(), steps)
	if err != nil {
		t.Fatalf("openWithSteps: %v", err)
	}

	t.Cleanup(func() {
		if cerr := v.Close(); cerr != nil {
			t.Errorf("Close: %v", cerr)
		}
	})

	return v
}
