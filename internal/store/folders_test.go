package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// TestUpsertUserConnectionRefreshesMode proves a returning user's re-sign-in
// refreshes imap_security/imap_trusted while keeping id and created_at, and that
// UserByID returns both columns (013, plan §2.1).
func TestUpsertUserConnectionRefreshesMode(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 143, Username: "ann"}

	first, err := v.UpsertUserConnection(ctx, key, testNow(), "starttls", false)
	if err != nil {
		t.Fatalf("first UpsertUserConnection: %v", err)
	}

	if first.IMAPSecurity != "starttls" || first.IMAPTrusted {
		t.Errorf("first user mode = %q/%v, want starttls/false", first.IMAPSecurity, first.IMAPTrusted)
	}

	second, err := v.UpsertUserConnection(ctx, key, testNow().Add(time.Hour), "tls", true)
	if err != nil {
		t.Fatalf("second UpsertUserConnection: %v", err)
	}

	if second.ID != first.ID {
		t.Errorf("id changed on re-upsert: %d then %d", first.ID, second.ID)
	}

	if !second.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("created_at changed: %v then %v", first.CreatedAt, second.CreatedAt)
	}

	if second.IMAPSecurity != "tls" || !second.IMAPTrusted {
		t.Errorf("refreshed mode = %q/%v, want tls/true", second.IMAPSecurity, second.IMAPTrusted)
	}

	byID, err := v.UserByID(ctx, first.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if byID.Key != key || byID.IMAPSecurity != "tls" || !byID.IMAPTrusted {
		t.Errorf("UserByID = %+v, want refreshed tls/true", byID)
	}

	_, err = v.UserByID(ctx, first.ID+1000)
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("UserByID(unknown) = %v, want ErrNotFound", err)
	}
}

// TestOpenCacheReadNeverWritesOrRebuilds proves a read-only open of a missing
// cache is ErrCacheMissing and of a live cache does not stamp last_used (013,
// plan §2.2).
func TestOpenCacheReadNeverWritesOrRebuilds(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	paths, hash := newCachePaths(t)

	// Missing cache: ErrCacheMissing, no file created.
	if _, err := OpenCacheRead(ctx, paths, hash, nil); !errors.Is(err, ErrCacheMissing) {
		t.Fatalf("OpenCacheRead(missing) = %v, want ErrCacheMissing", err)
	}

	w, err := OpenCache(ctx, paths, hash, nil, testNow())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = w.Close() })

	rc, err := OpenCacheRead(ctx, paths, hash, nil)
	if err != nil {
		t.Fatalf("OpenCacheRead: %v", err)
	}

	// A read-only handle reads folders.
	if _, err := rc.Folders(ctx); err != nil {
		t.Fatalf("read folders: %v", err)
	}

	// A write fails (mode=ro), which is the point: readers never write.
	if _, err := rc.SaveFolder(ctx, CachedFolder{Name: "X"}); err == nil {
		t.Error("read-only cache accepted a write")
	}

	// The reader sees the last_used OpenCache stamped, and reading did not move
	// it (a reader can never keep an idle cache warm).
	got, ok, err := rc.LastUsed(ctx)
	if err != nil {
		t.Fatalf("LastUsed: %v", err)
	}

	if !ok || !got.Equal(testNow()) {
		t.Errorf("last_used = %v (ok=%v), want %v", got, ok, testNow())
	}

	if err := rc.Close(); err != nil {
		t.Fatalf("close read cache: %v", err)
	}
}

// TestRenameFolderRewritesSubtree proves a rename rewrites the folder and its
// descendants in place, leaving message ids and counters intact (013, plan §2.5).
func TestRenameFolderRewritesSubtree(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	rootID, err := c.SaveFolder(ctx, CachedFolder{Name: "Projects", Delim: "/", Total: 3, Unread: 1})
	if err != nil {
		t.Fatalf("SaveFolder root: %v", err)
	}

	childID, err := c.SaveFolder(ctx, CachedFolder{Name: "Projects/2020", Delim: "/", ParentID: &rootID})
	if err != nil {
		t.Fatalf("SaveFolder child: %v", err)
	}

	grandID, err := c.SaveFolder(ctx, CachedFolder{Name: "Projects/2020/Q1", Delim: "/", ParentID: &childID})
	if err != nil {
		t.Fatalf("SaveFolder grandchild: %v", err)
	}

	// A message in the child proves ids and counters survive the rewrite.
	if _, err := c.SaveMessage(ctx, CachedMessage{
		FolderID: childID, UID: 1, Subject: "keep me", InternalDate: testNow(),
	}); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	if err := c.RenameFolder(ctx, rootID, "Projects", "Work", "/", nil); err != nil {
		t.Fatalf("RenameFolder: %v", err)
	}

	folders, err := c.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	byName := map[string]CachedFolder{}
	for _, f := range folders {
		byName[f.Name] = f
	}

	if _, ok := byName["Work"]; !ok {
		t.Fatalf("renamed folder missing; got %v", byName)
	}

	if _, ok := byName["Work/2020"]; !ok {
		t.Fatalf("subtree child not renamed; got %v", byName)
	}

	if _, ok := byName["Work/2020/Q1"]; !ok {
		t.Fatalf("subtree grandchild not renamed; got %v", byName)
	}

	if _, ok := byName["Projects"]; ok {
		t.Fatalf("old name survived the rename: %v", byName)
	}

	// Ids stable.
	if byName["Work"].ID != rootID || byName["Work/2020/Q1"].ID != grandID {
		t.Error("rename changed folder ids")
	}

	// The root's counters survive.
	if byName["Work"].Total != 3 || byName["Work"].Unread != 1 {
		t.Errorf("counters changed by rename: %+v", byName["Work"])
	}

	// The child's message survives.
	if n, err := c.CountFolderMessages(ctx, childID); err != nil || n != 1 {
		t.Errorf("child messages = %d (%v), want 1", n, err)
	}
}

// TestRenameFolderRefusesStaleName proves a rename whose old name disagrees with
// the stored row is not applied.
func TestRenameFolderRefusesStaleName(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	id, err := c.SaveFolder(ctx, CachedFolder{Name: "Real", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if err := c.RenameFolder(ctx, id, "Stale", "New", "/", nil); !errors.Is(err, ErrNotFound) {
		t.Fatalf("RenameFolder(stale) = %v, want ErrNotFound", err)
	}
}

// TestRenameFolderMoveSetsParent proves a rename-move sets parent_id on the moved
// row in the same transaction, so the immediate PATCH reply carries the right
// parentId rather than waiting for a later sync (013, review B2).
func TestRenameFolderMoveSetsParent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	archiveID, err := c.SaveFolder(ctx, CachedFolder{Name: "Archive", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder Archive: %v", err)
	}

	projectsID, err := c.SaveFolder(ctx, CachedFolder{Name: "Projects", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder Projects: %v", err)
	}

	if err := c.RenameFolder(ctx, projectsID, "Projects", "Archive/Projects", "/", &archiveID); err != nil {
		t.Fatalf("RenameFolder(move): %v", err)
	}

	moved, err := c.Folder(ctx, projectsID)
	if err != nil {
		t.Fatalf("Folder: %v", err)
	}

	if moved.Name != "Archive/Projects" {
		t.Errorf("name = %q, want Archive/Projects", moved.Name)
	}

	if moved.ParentID == nil || *moved.ParentID != archiveID {
		t.Errorf("parentID = %v, want %d (Archive)", moved.ParentID, archiveID)
	}
}

// TestRenameFolderMoveToTopLevelClearsParent proves a move to the top level
// (nil parent) clears parent_id (013, review B2).
func TestRenameFolderMoveToTopLevelClearsParent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	archiveID, err := c.SaveFolder(ctx, CachedFolder{Name: "Archive", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder Archive: %v", err)
	}

	childID, err := c.SaveFolder(ctx, CachedFolder{Name: "Archive/Projects", Delim: "/", ParentID: &archiveID})
	if err != nil {
		t.Fatalf("SaveFolder child: %v", err)
	}

	if err := c.RenameFolder(ctx, childID, "Archive/Projects", "Projects", "/", nil); err != nil {
		t.Fatalf("RenameFolder(top): %v", err)
	}

	moved, err := c.Folder(ctx, childID)
	if err != nil {
		t.Fatalf("Folder: %v", err)
	}

	if moved.ParentID != nil {
		t.Errorf("parentID = %v, want nil after moving to top level", *moved.ParentID)
	}
}

// TestCountChildAndMessageFolders proves the delete guards' counts (013).
func TestCountChildAndMessageFolders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	parentID, err := c.SaveFolder(ctx, CachedFolder{Name: "Parent", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder parent: %v", err)
	}

	childID, err := c.SaveFolder(ctx, CachedFolder{Name: "Parent/Child", Delim: "/", ParentID: &parentID})
	if err != nil {
		t.Fatalf("SaveFolder child: %v", err)
	}

	if n, err := c.CountChildFolders(ctx, parentID); err != nil || n != 1 {
		t.Errorf("children = %d (%v), want 1", n, err)
	}

	if n, err := c.CountChildFolders(ctx, childID); err != nil || n != 0 {
		t.Errorf("leaf children = %d (%v), want 0", n, err)
	}

	for uid := uint32(1); uid <= 3; uid++ {
		if _, err := c.SaveMessage(ctx, CachedMessage{
			FolderID: childID, UID: uid, InternalDate: testNow(),
		}); err != nil {
			t.Fatalf("SaveMessage: %v", err)
		}
	}

	if n, err := c.CountFolderMessages(ctx, childID); err != nil || n != 3 {
		t.Errorf("messages = %d (%v), want 3", n, err)
	}
}
