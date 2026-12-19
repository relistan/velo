package store_test

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"testing"
	"time"

	"velo/internal/store"
)

// newUploadPaths returns a fresh data directory with one user's uploads/ ready,
// plus that user's hash. It is created the way production does (EnsureUserDir).
func newUploadPaths(t *testing.T) (store.Paths, store.UserHash) {
	t.Helper()

	paths := store.NewPaths(t.TempDir())
	hash := store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "up@example.test"}.Hash()

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	return paths, hash
}

// uploadID is a valid hex id of the minimum length.
func uploadID(seed string) string {
	id := seed
	for len(id) < 16 {
		id += "a"
	}

	return id[:16]
}

// TestUploadsRoundTrip proves an upload's bytes and metadata survive a save and
// load, and that delete removes both files (024, plan §5).
func TestUploadsRoundTrip(t *testing.T) {
	t.Parallel()

	paths, hash := newUploadPaths(t)
	id := uploadID("0011")

	data := []byte("attachment bytes")
	meta := store.Upload{ID: id, Name: "notes.txt", Type: "text/plain"}

	if err := paths.SaveUpload(hash, meta, data); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	got, bytes, err := paths.LoadUpload(hash, id)
	if err != nil {
		t.Fatalf("LoadUpload: %v", err)
	}

	if string(bytes) != string(data) {
		t.Errorf("bytes = %q, want %q", bytes, data)
	}

	if got.ID != id || got.Name != "notes.txt" || got.Type != "text/plain" {
		t.Errorf("upload = %+v, want the saved metadata", got)
	}

	if got.Size != int64(len(data)) {
		t.Errorf("size = %d, want %d", got.Size, len(data))
	}

	// The bytes live inside uploads/ under the id, never a user-supplied path.
	path, _ := paths.UploadPath(hash, id)
	if filepath.Dir(path) != paths.UploadsDir(hash) {
		t.Errorf("upload path = %q, want it under %q", path, paths.UploadsDir(hash))
	}

	if err := paths.DeleteUpload(hash, id); err != nil {
		t.Fatalf("DeleteUpload: %v", err)
	}

	if _, _, err := paths.LoadUpload(hash, id); !errors.Is(err, store.ErrUploadNotFound) {
		t.Errorf("LoadUpload after delete = %v, want ErrUploadNotFound", err)
	}

	// Deleting again is idempotent.
	if err := paths.DeleteUpload(hash, id); err != nil {
		t.Errorf("second DeleteUpload = %v, want nil", err)
	}
}

// TestUploadsRejectBadID proves path-traversal and malformed ids never resolve
// to a path outside uploads/ (P4).
func TestUploadsRejectBadID(t *testing.T) {
	t.Parallel()

	paths, hash := newUploadPaths(t)

	bad := []string{
		"",
		"../etc/passwd",
		"..",
		"0a/1b",
		"0A1B2C3D4E5F6071",      // uppercase
		"zzzzzzzzzzzzzzzz",      // not hex
		"short",                 // too short
		"0a1b2c3d4e5f60718",     // odd length
		"0a1b2c3d4e5f6071extra", // too long
	}

	for _, id := range bad {
		if _, err := paths.UploadPath(hash, id); !errors.Is(err, store.ErrUploadID) {
			t.Errorf("UploadPath(%q) = %v, want ErrUploadID", id, err)
		}

		if _, _, err := paths.LoadUpload(hash, id); err == nil {
			t.Errorf("LoadUpload(%q) = nil error, want a refusal", id)
		}
	}
}

// TestSweepUploadsAge proves the sweep removes an old upload with its sidecar,
// keeps a fresh one, and is idempotent (024, plan §5, TESTING §3.1).
func TestSweepUploadsAge(t *testing.T) {
	t.Parallel()

	paths, hash := newUploadPaths(t)
	now := time.Unix(1_700_000_000, 0).UTC()

	oldID := uploadID("01")
	freshID := uploadID("02")

	if err := paths.SaveUpload(hash, store.Upload{ID: oldID, Name: "old.txt"}, []byte("old")); err != nil {
		t.Fatalf("SaveUpload(old): %v", err)
	}

	if err := paths.SaveUpload(hash, store.Upload{ID: freshID, Name: "new.txt"}, []byte("new")); err != nil {
		t.Fatalf("SaveUpload(fresh): %v", err)
	}

	// Backdate the old upload's bytes and sidecar past 24 hours.
	oldPath, _ := paths.UploadPath(hash, oldID)
	past := now.Add(-48 * time.Hour)

	if err := os.Chtimes(oldPath, past, past); err != nil {
		t.Fatalf("Chtimes(old): %v", err)
	}

	if err := os.Chtimes(oldPath+".json", past, past); err != nil {
		t.Fatalf("Chtimes(old sidecar): %v", err)
	}

	// The fresh upload keeps now's mtime.
	freshPath, _ := paths.UploadPath(hash, freshID)
	if err := os.Chtimes(freshPath, now, now); err != nil {
		t.Fatalf("Chtimes(fresh): %v", err)
	}

	removed, err := store.SweepUploads(context.Background(), paths, now, 24*time.Hour)
	if err != nil {
		t.Fatalf("SweepUploads: %v", err)
	}

	if removed != 1 {
		t.Errorf("removed = %d, want 1", removed)
	}

	if _, _, err := paths.LoadUpload(hash, oldID); !errors.Is(err, store.ErrUploadNotFound) {
		t.Errorf("old upload survived the sweep: %v", err)
	}

	if _, err := os.Stat(oldPath + ".json"); !os.IsNotExist(err) {
		t.Errorf("old sidecar survived the sweep: %v", err)
	}

	if _, _, err := paths.LoadUpload(hash, freshID); err != nil {
		t.Errorf("fresh upload was swept: %v", err)
	}

	// Idempotent: a second run removes nothing.
	again, err := store.SweepUploads(context.Background(), paths, now, 24*time.Hour)
	if err != nil {
		t.Fatalf("SweepUploads(again): %v", err)
	}

	if again != 0 {
		t.Errorf("second sweep removed %d, want 0", again)
	}
}

// TestSweepUploadsKeepsTouched proves touching an upload keeps it alive, which
// is how a save that references it prevents the sweep (SPEC §12.1).
func TestSweepUploadsKeepsTouched(t *testing.T) {
	t.Parallel()

	paths, hash := newUploadPaths(t)
	now := time.Unix(1_700_000_000, 0).UTC()
	id := uploadID("03")

	if err := paths.SaveUpload(hash, store.Upload{ID: id, Name: "n.txt"}, []byte("x")); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	path, _ := paths.UploadPath(hash, id)
	past := now.Add(-72 * time.Hour)

	if err := os.Chtimes(path, past, past); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	if err := paths.TouchUpload(hash, id, now); err != nil {
		t.Fatalf("TouchUpload: %v", err)
	}

	removed, err := store.SweepUploads(context.Background(), paths, now, 24*time.Hour)
	if err != nil {
		t.Fatalf("SweepUploads: %v", err)
	}

	if removed != 0 {
		t.Errorf("removed = %d, want 0 (the upload was touched)", removed)
	}
}

// TestSweepUploadsHonoursContext proves a cancelled sweep stops between users
// rather than finishing a long pass during shutdown.
func TestSweepUploadsHonoursContext(t *testing.T) {
	t.Parallel()

	paths, hash := newUploadPaths(t)
	now := time.Unix(1_700_000_000, 0).UTC()

	id := uploadID("05")
	if err := paths.SaveUpload(hash, store.Upload{ID: id, Name: "x"}, []byte("x")); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	if _, err := store.SweepUploads(ctx, paths, now, 24*time.Hour); err == nil {
		t.Fatal("SweepUploads(cancelled) = nil error, want the context error")
	}

	// Nothing was removed because the sweep stopped before touching a file.
	if _, _, err := paths.LoadUpload(hash, id); err != nil {
		t.Errorf("upload removed despite cancellation: %v", err)
	}
}

// TestSweepUploadsSkipsNonHashDirs proves a directory whose name is not a user
// hash is left alone rather than swept by accident.
func TestSweepUploadsSkipsNonHashDirs(t *testing.T) {
	t.Parallel()

	paths := store.NewPaths(t.TempDir())
	now := time.Unix(1_700_000_000, 0).UTC()

	usersDir := paths.UsersDir()
	if err := os.MkdirAll(filepath.Join(usersDir, "not-a-hash", "uploads"), 0o700); err != nil {
		t.Fatalf("mkdir: %v", err)
	}

	stray := filepath.Join(usersDir, "not-a-hash", "uploads", uploadID("04"))

	if err := os.WriteFile(stray, []byte("x"), 0o600); err != nil {
		t.Fatalf("write: %v", err)
	}

	past := now.Add(-72 * time.Hour)
	if err := os.Chtimes(stray, past, past); err != nil {
		t.Fatalf("Chtimes: %v", err)
	}

	removed, err := store.SweepUploads(context.Background(), paths, now, 24*time.Hour)
	if err != nil {
		t.Fatalf("SweepUploads: %v", err)
	}

	if removed != 0 {
		t.Errorf("removed = %d, want 0", removed)
	}

	if _, err := os.Stat(stray); err != nil {
		t.Errorf("stray file was removed: %v", err)
	}
}
