package worker

import (
	"context"
	"errors"
	"testing"

	"velo/internal/imapc"
	"velo/internal/store"
)

// TestCreateFolderReachesServerAndCache proves a create job issues CREATE, then
// lands the (empty) folder in the cache (013, plan §2.5).
func TestCreateFolderReachesServerAndCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.start()

	j := NewJob(JobCreate)
	j.Name = "Projects"

	res, err := h.mgr.Submit(context.Background(), h.userID, j, func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(create): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("create result error = %v", res.Err)
	}

	if res.Folder.Name != "Projects" || res.Folder.ID == 0 {
		t.Errorf("created folder = %+v, want Projects with an id", res.Folder)
	}

	// The fake server saw a CREATE and now lists the folder.
	if !commandSeen(h.mail.Commands(), "CREATE Projects") {
		t.Errorf("CREATE not issued; commands = %v", h.mail.Commands())
	}

	h.settle()

	if _, ok := folderByName(h.cacheFolders(), "Projects"); !ok {
		t.Errorf("Projects not in the cache after create")
	}
}

// TestCreateFolderDuplicateRefused proves a duplicate CREATE maps to
// ErrFolderExists (013).
func TestCreateFolderDuplicateRefused(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Projects")
	h.start()

	j := NewJob(JobCreate)
	j.Name = "Projects"

	res, err := h.mgr.Submit(context.Background(), h.userID, j, nil)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if !errors.Is(res.Err, ErrFolderExists) {
		t.Fatalf("create duplicate = %v, want ErrFolderExists", res.Err)
	}
}

// TestRenameFolderRewritesCacheInPlace proves a rename reaches the server and
// rewrites the cache without dropping messages (013, plan §2.5).
func TestRenameFolderRewritesCacheInPlace(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Old")
	h.start()

	old := findFolder(t, h.cacheFolders(), "Old")

	j := NewJob(JobRename)
	j.ID = old.ID
	j.Name = "New"

	res, err := h.mgr.Submit(context.Background(), h.userID, j, nil)
	if err != nil {
		t.Fatalf("Submit(rename): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("rename result error = %v", res.Err)
	}

	if res.Folder.Name != "New" || res.Folder.ID != old.ID {
		t.Errorf("renamed folder = %+v, want New with id %d", res.Folder, old.ID)
	}

	if !commandSeen(h.mail.Commands(), "RENAME Old New") {
		t.Errorf("RENAME not issued; commands = %v", h.mail.Commands())
	}

	h.settle()

	folders := h.cacheFolders()
	if _, ok := folderByName(folders, "Old"); ok {
		t.Errorf("Old still cached after rename: %+v", folders)
	}

	if _, ok := folderByName(folders, "New"); !ok {
		t.Errorf("New not cached after rename: %+v", folders)
	}
}

// TestDeleteFolderRefusesNonEmpty proves a delete of a folder with messages is
// refused without force (013, §8.2); with force it is deleted.
func TestDeleteFolderRefusesNonEmpty(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Keep")
	h.mail.Append("Keep", []byte("Subject: hi\r\n\r\nbody"))
	h.start()

	keep := findFolder(t, h.cacheFolders(), "Keep")

	j := NewJob(JobDelete)
	j.ID = keep.ID

	res, err := h.mgr.Submit(context.Background(), h.userID, j, nil)
	if err != nil {
		t.Fatalf("Submit(delete): %v", err)
	}

	if !errors.Is(res.Err, ErrFolderNotEmpty) {
		t.Fatalf("delete non-empty = %v, want ErrFolderNotEmpty", res.Err)
	}

	// With force it goes through.
	j = NewJob(JobDelete)
	j.ID = keep.ID
	j.Force = true

	res, err = h.mgr.Submit(context.Background(), h.userID, j, nil)
	if err != nil {
		t.Fatalf("Submit(delete force): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("forced delete error = %v", res.Err)
	}

	if !commandSeen(h.mail.Commands(), "DELETE Keep") {
		t.Errorf("DELETE not issued; commands = %v", h.mail.Commands())
	}
}

// TestDeleteFolderRefusesChildren proves a delete of a folder with subfolders is
// refused even with force (013, §8.2).
func TestDeleteFolderRefusesChildren(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Parent")
	h.mail.SeedFolder("Parent/Child")
	h.start()

	parent := findFolder(t, h.cacheFolders(), "Parent")

	j := NewJob(JobDelete)
	j.ID = parent.ID
	j.Force = true

	res, err := h.mgr.Submit(context.Background(), h.userID, j, nil)
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if !errors.Is(res.Err, ErrFolderHasChildren) {
		t.Fatalf("delete with children = %v, want ErrFolderHasChildren", res.Err)
	}
}

// TestSubmitStartsWorkerOnDemand proves a job submitted with no live worker
// starts one through ensure (013, plan §4).
func TestSubmitStartsWorkerOnDemand(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	if h.workers() != 0 {
		t.Fatalf("workers = %d before submit, want 0", h.workers())
	}

	j := NewJob(JobCreate)
	j.Name = "Fresh"

	res, err := h.mgr.Submit(context.Background(), h.userID, j, func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit: %v", err)
	}

	if res.Err != nil {
		t.Fatalf("create result error = %v", res.Err)
	}

	if h.workers() != 1 {
		t.Errorf("workers = %d after submit, want 1", h.workers())
	}
}

// TestSubmitContextCancelled proves a cancelled submit returns ctx's error rather
// than blocking, while the command still runs to completion and its buffered
// reply is discarded without wedging the worker (013, plan §3).
func TestSubmitContextCancelled(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	// Ensure a live worker so the submit reaches the loop rather than reporting
	// ErrNoWorker, and drain its initial sync so the next recorded sync is the
	// one the create job requests on completion.
	h.start()

	for {
		select {
		case <-h.syncs:
			continue
		default:
		}

		break
	}

	j := NewJob(JobCreate)
	j.Name = "Nope"

	_, err := h.mgr.Submit(ctx, h.userID, j, nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("Submit(cancelled) = %v, want context.Canceled", err)
	}

	// The command still ran to completion and the worker kept going: the create
	// requests a sync, whose recorded result proves the job finished and the
	// dropped reply did not wedge the loop (013, plan §3).
	h.nextSync()

	if !commandSeen(h.mail.Commands(), "CREATE Nope") {
		t.Errorf("cancelled submit did not run its command; commands = %v", h.mail.Commands())
	}

	if _, ok := folderByName(h.cacheFolders(), "Nope"); !ok {
		t.Errorf("cancelled submit did not apply its cache effect")
	}
}

// findFolder returns the named folder, failing if absent.
func findFolder(t *testing.T, folders []store.CachedFolder, name string) store.CachedFolder {
	t.Helper()

	f, ok := folderByName(folders, name)
	if !ok {
		t.Fatalf("folder %q not cached: %+v", name, folders)
	}

	return f
}

// commandSeen reports whether the recorded command log contains want.
func commandSeen(commands []string, want string) bool {
	for _, c := range commands {
		if c == want {
			return true
		}
	}

	return false
}

// ensure the imapc import is used even if all commands are string-compared.
var _ = imapc.ErrFolderExists

// TestRenameFolderMoveSetsParent proves a rename-move job resolves the parent on
// the moved cache row and returns it in the reply, so the PATCH response is
// correct without waiting for a sync (013, review B2).
func TestRenameFolderMoveSetsParent(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive")
	h.mail.SeedFolder("Projects")
	h.start()

	archive := findFolder(t, h.cacheFolders(), "Archive")
	projects := findFolder(t, h.cacheFolders(), "Projects")

	j := NewJob(JobRename)
	j.ID = projects.ID
	j.Name = "Archive/Projects"
	j.Parent = &archive.ID

	res, err := h.mgr.Submit(context.Background(), h.userID, j, nil)
	if err != nil {
		t.Fatalf("Submit(rename move): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("rename move result error = %v", res.Err)
	}

	if res.Folder.ParentID == nil || *res.Folder.ParentID != archive.ID {
		t.Errorf("reply parentID = %v, want %d (Archive)", res.Folder.ParentID, archive.ID)
	}

	h.settle()

	moved := findFolder(t, h.cacheFolders(), "Archive/Projects")
	if moved.ParentID == nil || *moved.ParentID != archive.ID {
		t.Errorf("cached parentID = %v, want %d (Archive)", moved.ParentID, archive.ID)
	}
}
