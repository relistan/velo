package worker

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
)

// TestRoleConstantsMatchStore proves mailbox's role strings equal store.Role*,
// since mailbox may not import store (SPEC §8.1, plan §3).
func TestRoleConstantsMatchStore(t *testing.T) {
	t.Parallel()

	pairs := []struct {
		name     string
		mailbox  string
		storeVal string
	}{
		{"inbox", mailbox.RoleInbox, store.RoleInbox},
		{"sent", mailbox.RoleSent, store.RoleSent},
		{"drafts", mailbox.RoleDrafts, store.RoleDrafts},
		{"trash", mailbox.RoleTrash, store.RoleTrash},
		{"junk", mailbox.RoleJunk, store.RoleJunk},
		{"archive", mailbox.RoleArchive, store.RoleArchive},
		{"all", mailbox.RoleAll, store.RoleAll},
	}

	for _, p := range pairs {
		if p.mailbox != p.storeVal {
			t.Errorf("role %q: mailbox %q != store %q", p.name, p.mailbox, p.storeVal)
		}
	}
}

// TestSyncFoldersPopulatesCache proves LIST + STATUS land folders in cache.folders
// with roles, UIDVALIDITY and counters (SPEC §9.3 step 1).
func TestSyncFoldersPopulatesCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Sent", "\\Sent")
	h.mail.SeedFolder("Trash", "\\Trash")
	h.mail.Append("INBOX", []byte("Subject: hi\r\n\r\nbody"))

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	folders := h.cacheFolders()

	inbox, ok := folderByName(folders, "INBOX")
	if !ok {
		t.Fatalf("INBOX not cached: %+v", folders)
	}

	if inbox.Role == nil || *inbox.Role != store.RoleInbox {
		t.Errorf("INBOX role = %v, want inbox", inbox.Role)
	}

	if inbox.UIDValidity == 0 {
		t.Errorf("INBOX UIDVALIDITY = 0, want non-zero")
	}

	if inbox.Total != 1 {
		t.Errorf("INBOX total = %d, want 1", inbox.Total)
	}

	sent, ok := folderByName(folders, "Sent")
	if !ok {
		t.Fatalf("Sent not cached: %+v", folders)
	}

	if sent.Role == nil || *sent.Role != store.RoleSent {
		t.Errorf("Sent role = %v, want sent", sent.Role)
	}

	if _, ok := folderByName(folders, "Trash"); !ok {
		t.Errorf("Trash not cached: %+v", folders)
	}
}

// TestSyncAppliesRoleOverrides proves a folder_roles override beats the server's
// attribute and persists to folders.role (SPEC §8.1).
func TestSyncAppliesRoleOverrides(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("ServerSent", "\\Sent")
	h.mail.SeedFolder("MySent")

	h.roles.set(h.userID, map[string]string{store.RoleSent: "MySent"})

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	folders := h.cacheFolders()

	mySent, ok := folderByName(folders, "MySent")
	if !ok {
		t.Fatalf("MySent not cached: %+v", folders)
	}

	if mySent.Role == nil || *mySent.Role != store.RoleSent {
		t.Errorf("MySent role = %v, want sent (override)", mySent.Role)
	}

	serverSent, ok := folderByName(folders, "ServerSent")
	if !ok {
		t.Fatalf("ServerSent not cached: %+v", folders)
	}

	if serverSent.Role != nil {
		t.Errorf("ServerSent role = %v, want none (override took the role)", *serverSent.Role)
	}
}

// TestSyncDerivesHierarchy proves nested names get parent_id and depth survives
// (SPEC §8.1, plan §2.4).
func TestSyncDerivesHierarchy(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive")
	h.mail.SeedFolder("Archive/2020")
	h.mail.SeedFolder("Archive/2020/Q1")

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	folders := h.cacheFolders()

	archive, ok := folderByName(folders, "Archive")
	if !ok {
		t.Fatalf("Archive not cached: %+v", folders)
	}

	year, ok := folderByName(folders, "Archive/2020")
	if !ok {
		t.Fatalf("Archive/2020 not cached: %+v", folders)
	}

	if year.ParentID == nil || *year.ParentID != archive.ID {
		t.Errorf("Archive/2020 parent_id = %v, want %d", year.ParentID, archive.ID)
	}

	quarter, ok := folderByName(folders, "Archive/2020/Q1")
	if !ok {
		t.Fatalf("Archive/2020/Q1 not cached: %+v", folders)
	}

	if quarter.ParentID == nil || *quarter.ParentID != year.ID {
		t.Errorf("Archive/2020/Q1 parent_id = %v, want %d", quarter.ParentID, year.ID)
	}
}

// TestSyncRemovesVanishedFolders proves a folder dropped from a successful LIST
// disappears from the cache (SPEC §9.3). The messages cascade that follows a
// folder delete is pinned in store (TestFTSFolderDeleteCascades); sync itself
// fetches no messages in 011, so none are seeded here.
func TestSyncRemovesVanishedFolders(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Old")

	h.start()
	h.nextSync()

	if _, ok := folderByName(h.cacheFolders(), "Old"); !ok {
		t.Fatal("Old not cached after first sync")
	}

	// The server drops Old; a Trigger syncs again and should remove it.
	h.mail.DeleteFolder("Old")
	h.mgr.Trigger(h.userID)

	// The triggered sync runs immediately; wait for it.
	h.settle()
	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second sync error = %v", got.err)
	}

	if _, ok := folderByName(h.cacheFolders(), "Old"); ok {
		t.Fatal("Old still cached after it vanished from a successful LIST")
	}
}

// TestFailedListLeavesCacheUntouched proves a LIST failure removes nothing
// (SPEC §2.4: only a successful listing can delete folders).
func TestFailedListLeavesCacheUntouched(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Keep")

	h.start()
	h.nextSync()

	// The next LIST fails (server NO); a Trigger syncs, and the cache survives.
	h.mail.ScriptServerRefused()
	h.mgr.Trigger(h.userID)

	h.settle()
	if got := h.nextSync(); got.err == nil {
		t.Fatal("second sync = nil, want the scripted LIST failure")
	}

	if _, ok := folderByName(h.cacheFolders(), "Keep"); !ok {
		t.Fatal("Keep removed after a failed LIST; the cache must be untouched")
	}
}

// TestSyncToleratesStatusRefusal proves a STATUS refusal on one folder does not
// abort the pass: the folder still caches, with zero counters (plan-review
// note 1). It drives syncFolders directly with a session that refuses exactly one
// folder's STATUS, so the LIST is unaffected.
func TestSyncToleratesStatusRefusal(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Flaky")

	sess, err := h.mail.Open(context.Background(), h.params().IMAP)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() { _ = sess.Close() })

	if err := sess.Login(context.Background(), "[REDACTED_EMAIL]", "canary-password"); err != nil {
		t.Fatalf("Login: %v", err)
	}

	flaky := &flakyStatusSession{Session: sess, fail: "Flaky"}

	w := mustWorker(t, h)
	if err := w.syncFolders(context.Background(), flaky); err != nil {
		t.Fatalf("syncFolders = %v, want the STATUS refusal tolerated", err)
	}

	folders := h.cacheFolders()
	if len(folders) != 2 {
		t.Fatalf("folders = %d, want both cached despite one STATUS refusal", len(folders))
	}

	got, ok := folderByName(folders, "Flaky")
	if !ok {
		t.Fatalf("Flaky not cached: %+v", folders)
	}

	if got.Total != 0 || got.UIDValidity != 0 {
		t.Errorf("Flaky counters = (%d, %d), want zeros after a refused STATUS", got.Total, got.UIDValidity)
	}
}

// flakyStatusSession refuses STATUS for one folder and delegates everything else.
type flakyStatusSession struct {
	imapc.Session
	fail string
}

func (s *flakyStatusSession) Status(ctx context.Context, name string) (imapc.StatusData, error) {
	if name == s.fail {
		return imapc.StatusData{}, imapc.ErrServerRefused
	}

	return s.Session.Status(ctx, name)
}

// TestSyncFlushesPendingUpdatesBeforeStatus proves the pass issues a NOOP before
// the first STATUS, so a connection holding a selected folder cannot read the
// stale STATUS Dovecot serves until pending updates are flushed.
func TestSyncFlushesPendingUpdatesBeforeStatus(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive")

	sess := openSession(t, h)
	h.mail.ResetCommands()

	w := mustWorker(t, h)
	if err := w.syncFolders(t.Context(), sess); err != nil {
		t.Fatalf("syncFolders: %v", err)
	}

	cmds := h.mail.Commands()
	noop, status := -1, -1
	for i, cmd := range cmds {
		if cmd == "NOOP" && noop < 0 {
			noop = i
		}

		if strings.HasPrefix(cmd, "STATUS ") && status < 0 {
			status = i
		}
	}

	if noop < 0 {
		t.Fatalf("no NOOP issued before STATUS; commands = %q", cmds)
	}

	if status < 0 || noop > status {
		t.Fatalf("NOOP at %d, first STATUS at %d; commands = %q", noop, status, cmds)
	}
}

// TestSyncAbortsWhenNoopFails proves a refused flush aborts the pass before any
// folder is listed or written, so the caller retries against fresh state.
func TestSyncAbortsWhenNoopFails(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	w := mustWorker(t, h)
	h.mail.RefuseCommand("NOOP", true)

	if err := w.syncFolders(t.Context(), openSession(t, h)); !errors.Is(err, imapc.ErrServerRefused) {
		t.Fatalf("syncFolders = %v, want ErrServerRefused from NOOP", err)
	}

	if folders := h.cacheFolders(); len(folders) != 0 {
		t.Fatalf("folders = %+v, want none cached after a failed NOOP", folders)
	}
}

// TestSyncNoSpecialUseCapabilityStillAssignsByNames proves a server without
// SPECIAL-USE still gets roles from names (SPEC §8.1).
func TestSyncNoSpecialUseCapabilityStillAssignsByNames(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SetCapabilities(imapctestMinimal())
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Sent")
	h.mail.SeedFolder("Drafts")

	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("sync error = %v", got.err)
	}

	folders := h.cacheFolders()

	if f, ok := folderByName(folders, "Sent"); !ok || f.Role == nil || *f.Role != store.RoleSent {
		t.Fatalf("Sent role = %v, want sent from the name", f.Role)
	}

	if f, ok := folderByName(folders, "Drafts"); !ok || f.Role == nil || *f.Role != store.RoleDrafts {
		t.Fatalf("Drafts role = %v, want drafts from the name", f.Role)
	}
}

// imapctestMinimal is a rev1 + UIDPLUS server (no SPECIAL-USE, no CONDSTORE).
func imapctestMinimal() imapc.Capabilities {
	return imapc.Capabilities{Rev1: true, UIDPlus: true, Raw: []string{"IMAP4rev1", "UIDPLUS"}}
}

// TestSyncTouchesCache proves a successful pass stamps meta.last_used with the
// injected clock, so the daily sweep can tell a live cache from idle
// (plan-review note 6, SPEC §9.5). It reads the marker through a read-only handle
// so the assertion cannot stamp the value it checks (review B1): advancing the
// clock between two syncs must move the marker to each pass's instant, which
// fails if syncOnce's Touch is dropped.
func TestSyncTouchesCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.start()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("first sync error = %v", got.err)
	}

	firstAt := h.clock.Now()

	last, ok := h.cacheLastUsed()
	if !ok {
		t.Fatal("cache has no last_used marker after a sync")
	}

	if !last.Equal(firstAt) {
		t.Errorf("last_used = %v, want the first pass instant %v", last, firstAt)
	}

	// Advance the clock, then drive a second pass. The marker must move to the
	// second instant: a missing Touch would leave it at the first pass (or,
	// worse, the open-time stamp) and this assertion would fail.
	h.advance(90 * time.Second)

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second sync error = %v", got.err)
	}

	secondAt := h.clock.Now()
	if secondAt.Equal(firstAt) {
		t.Fatal("clock did not advance between syncs; the test cannot distinguish the passes")
	}

	last, ok = h.cacheLastUsed()
	if !ok {
		t.Fatal("cache has no last_used marker after the second sync")
	}

	if !last.Equal(secondAt) {
		t.Errorf("last_used = %v, want the second pass instant %v (Touch not refreshed?)", last, secondAt)
	}
}

// TestSyncRemovesVanishedLeafFirst proves a vanished parent and child are both
// removed leaf-first, so deleting the parent does not cascade over a child that
// the loop would then try to delete (plan-review note 5).
func TestSyncRemovesVanishedLeafFirst(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive")
	h.mail.SeedFolder("Archive/2020")

	h.start()
	h.nextSync()

	// Both Archive and Archive/2020 vanish at once.
	h.mail.DeleteFolder("Archive/2020")
	h.mail.DeleteFolder("Archive")

	h.mgr.Trigger(h.userID)
	h.settle()
	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second sync error = %v", got.err)
	}

	if _, ok := folderByName(h.cacheFolders(), "Archive"); ok {
		t.Fatal("Archive still cached after it vanished")
	}

	if _, ok := folderByName(h.cacheFolders(), "Archive/2020"); ok {
		t.Fatal("Archive/2020 still cached after it vanished")
	}
}

// TestSyncKeepsChildWhenParentVanishes proves a survivable child is not lost to
// its vanished parent's cascade (plan-review note 5(b), review B4). The server
// drops Parent but keeps Parent/Child; the child must survive, promoted to
// top-level (ParentID nil), because applyHierarchy unlinks a parent absent from
// the successful listing before deleteVanished cascades.
func TestSyncKeepsChildWhenParentVanishes(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Parent")
	h.mail.SeedFolder("Parent/Child")

	h.start()
	h.nextSync()

	child, ok := folderByName(h.cacheFolders(), "Parent/Child")
	if !ok {
		t.Fatal("Parent/Child not cached after the first sync")
	}

	parent, ok := folderByName(h.cacheFolders(), "Parent")
	if !ok {
		t.Fatal("Parent not cached after the first sync")
	}

	if child.ParentID == nil || *child.ParentID != parent.ID {
		t.Fatalf("Child parent_id = %v, want %d before the parent vanishes", child.ParentID, parent.ID)
	}

	// Only the parent vanishes; the child survives on the server.
	h.mail.DeleteFolder("Parent")

	h.mgr.Trigger(h.userID)
	h.settle()

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("second sync error = %v", got.err)
	}

	folders := h.cacheFolders()

	if _, ok := folderByName(folders, "Parent"); ok {
		t.Fatal("Parent still cached after it vanished")
	}

	child, ok = folderByName(folders, "Parent/Child")
	if !ok {
		t.Fatal("Parent/Child was deleted by its vanished parent's cascade; it must survive")
	}

	if child.ParentID != nil {
		t.Fatalf("surviving child parent_id = %v, want nil (promoted to top level)", *child.ParentID)
	}
}

// TestCannotSelectRecognisesContainerFolders proves both LIST markers for a
// folder the server will not open, so Gmail's "[Gmail]" container is skipped
// whichever one the server sends (RFC 3501 \Noselect, RFC 5258 \NonExistent).
func TestCannotSelectRecognisesContainerFolders(t *testing.T) {
	t.Parallel()

	for attr, want := range map[string]bool{
		`\Noselect`:      true,
		`\NoSelect`:      true,
		`\NonExistent`:   true,
		`\HasChildren`:   false,
		`\HasNoChildren`: false,
	} {
		if got := cannotSelect(imapc.Folder{Name: "X", Attributes: []string{attr}}); got != want {
			t.Errorf("cannotSelect(%s) = %v, want %v", attr, got, want)
		}
	}
}

// TestSyncDoesNotReselectAFolderThatIsMissing proves a folder whose STATUS says
// it does not exist is not SELECTed again for the rest of the pass, so the three
// per-folder steps (resync, ingest, backfill) cost no further round trips.
func TestSyncDoesNotReselectAFolderThatIsMissing(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Container")

	sess, err := h.mail.Open(context.Background(), h.params().IMAP)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() { _ = sess.Close() })

	if err := sess.Login(context.Background(), "[REDACTED_EMAIL]", "canary-password"); err != nil {
		t.Fatalf("Login: %v", err)
	}

	missing := &missingFolderSession{Session: sess, name: "Container"}

	w := mustWorker(t, h)
	if err := w.syncFolders(context.Background(), missing); err != nil {
		t.Fatalf("syncFolders: %v", err)
	}

	container, ok := folderByName(h.cacheFolders(), "Container")
	if !ok {
		t.Fatalf("Container not cached")
	}

	for range 3 {
		if _, ok, err := w.selectFolder(context.Background(), missing, container); err != nil || ok {
			t.Fatalf("selectFolder = (ok %v, err %v), want skipped without error", ok, err)
		}
	}

	if missing.selects != 0 {
		t.Errorf("SELECT issued %d times for a folder STATUS reported missing, want 0", missing.selects)
	}
}

// missingFolderSession reports one folder as non-existent to STATUS and SELECT,
// as Gmail does for "[Gmail]", and counts the SELECTs it is asked for.
type missingFolderSession struct {
	imapc.Session
	name    string
	selects int
}

func (s *missingFolderSession) Status(ctx context.Context, name string) (imapc.StatusData, error) {
	if name == s.name {
		return imapc.StatusData{}, imapc.ErrFolderNotFound
	}

	return s.Session.Status(ctx, name)
}

func (s *missingFolderSession) Select(ctx context.Context, name string, opts *imapc.SelectOptions) (imapc.SelectData, error) {
	if name == s.name {
		s.selects++

		return imapc.SelectData{}, imapc.ErrFolderNotFound
	}

	return s.Session.Select(ctx, name, opts)
}
