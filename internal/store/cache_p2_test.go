package store

import (
	"context"
	"log/slog"
	"os"
	"strings"
	"testing"

	"velo/internal/testsupport"
)

// TestCacheP2NoCanaryInLogs is the standing P2/P4 check for cache writes: a
// subject, sender address or body canary must never reach the log, which may
// carry only the user-key hash prefix.
func TestCacheP2NoCanaryInLogs(t *testing.T) {
	t.Parallel()

	const (
		subjectCanary = "P2-CANARY-subject-do-not-log"
		addrCanary    = "p2-canary-addr@example.test"
		bodyCanary    = "P2-CANARY-body-do-not-log"
	)

	handler := testsupport.NewRecordingHandler()
	logger := slog.New(handler)

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	c, err := OpenCache(ctx, paths, hash, logger, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	msgID, err := c.SaveMessage(ctx, CachedMessage{
		FolderID: folderID, UID: 1, Subject: subjectCanary, FromAddr: addrCanary,
		InternalDate: testNow(),
	})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	if err := c.PutBody(ctx, msgID, Body{Text: bodyCanary}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	text := handler.Text()
	for _, canary := range []string{subjectCanary, addrCanary, bodyCanary} {
		if strings.Contains(text, canary) {
			t.Errorf("P2/P4: canary %q leaked into logs: %q", canary, text)
		}
	}

	if !strings.Contains(text, hash.prefix()) {
		t.Errorf("log does not carry the user hash prefix: %q", text)
	}
}

// TestCacheDisposable proves the P1 disposability contract: deleting cache.db
// and reopening yields an empty cache with the same schema, and velo.db settings
// are unaffected.
func TestCacheDisposable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	// A velo.db with a user and settings, to prove the cache is separate.
	if err := SeedVelo(ctx, paths.DataDir()); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	velo, err := Open(ctx, paths.DataDir(), nil)
	if err != nil {
		t.Fatalf("Open velo: %v", err)
	}

	t.Cleanup(func() { _ = velo.Close() })

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}
	user, err := velo.UpsertUser(ctx, key, testNow())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	settings := DefaultSettings()
	settings.Signature = "keep me"
	if err := velo.SaveSettings(ctx, user.ID, settings); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	// Populate the cache, then delete it.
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

	if err := c.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	for _, path := range []string{paths.CacheDB(hash), paths.CacheDB(hash) + "-wal", paths.CacheDB(hash) + "-shm"} {
		_ = os.Remove(path)
	}

	reopened, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("reopen after delete: %v", err)
	}

	t.Cleanup(func() { _ = reopened.Close() })

	folders, err := reopened.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 0 {
		t.Errorf("cache not empty after delete+reopen: %d folders", len(folders))
	}

	names := tableNames(t, reopened.db)
	for _, want := range cacheRequiredObjects() {
		if !names[want] {
			t.Errorf("rebuilt cache missing %q", want)
		}
	}

	// velo.db settings survive.
	got, err := velo.Settings(ctx, user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.Signature != "keep me" {
		t.Errorf("settings lost when cache was deleted: signature = %q", got.Signature)
	}
}
