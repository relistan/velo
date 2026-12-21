package worker

import (
	"context"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/store"
)

// The quiet-folder skip (quiet.go): a pass issues no SELECT, flag FETCH or
// expunge SEARCH for a folder whose STATUS is what its last completed resync and
// ingest saw, and still finds every change that moves STATUS. Command counts come
// from the fake mail server's log; time comes from the harness's FakeClock.

// quietHarness builds a harness with an INBOX and an Archive that each hold one
// message, plus a worker that has completed its first full pass.
func quietHarness(t *testing.T, h *harness) *worker {
	t.Helper()

	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive")
	h.mail.Append("INBOX", rawMessage("<in1@test>", "Inbox one", "", ""))
	h.mail.Append("Archive", rawMessage("<ar1@test>", "Archive one", "", ""))

	w := mustWorker(t, h)

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("first syncPass: %v", err)
	}

	return w
}

// secondPass runs one more pass on a fresh session and returns the commands it
// issued on the mail server.
func secondPass(t *testing.T, h *harness, w *worker) []string {
	t.Helper()

	h.mail.ResetCommands()

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	return h.mail.Commands()
}

// TestQuietPassOnUnchangedMailboxIssuesOnlyStatus proves the saving itself: when
// nothing moved, a pass costs a LIST and one STATUS per folder, and no SELECT,
// FETCH or SEARCH.
func TestQuietPassOnUnchangedMailboxIssuesOnlyStatus(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := quietHarness(t, h)

	cmds := secondPass(t, h, w)

	for _, prefix := range []string{"SELECT", "FETCH", "SEARCH"} {
		if hasPrefixCommand(cmds, prefix) {
			t.Errorf("a quiet pass issued %s; commands = %q", prefix, cmds)
		}
	}

	for _, want := range []string{"STATUS INBOX", "STATUS Archive"} {
		if countCommands(cmds, want) != 1 {
			t.Errorf("want one %q; commands = %q", want, cmds)
		}
	}
}

// TestQuietPassResyncsOnlyTheFolderThatChanged proves new mail in one folder
// costs a resync of that folder alone, and the mail is ingested.
func TestQuietPassResyncsOnlyTheFolderThatChanged(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := quietHarness(t, h)

	h.mail.Append("Archive", rawMessage("<ar2@test>", "Archive two", "", ""))

	cmds := secondPass(t, h, w)

	if !hasPrefixCommand(cmds, "SELECT Archive") {
		t.Errorf("the changed folder was not selected; commands = %q", cmds)
	}

	if hasPrefixCommand(cmds, "SELECT INBOX") {
		t.Errorf("the unchanged folder was selected; commands = %q", cmds)
	}

	if msgs := h.cacheMessages("Archive"); len(msgs) != 2 {
		t.Errorf("Archive cached %d messages, want 2", len(msgs))
	}
}

// TestQuietPassStillSeesFlagChangeOnCondstore proves another client's flag change
// moves HIGHESTMODSEQ, so the folder is resynced and the flag applied.
func TestQuietPassStillSeesFlagChangeOnCondstore(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := quietHarness(t, h)

	uid := h.mail.Append("INBOX", rawMessage("<in2@test>", "Inbox two", "", ""))

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("ingest pass: %v", err)
	}

	flagOnServer(t, h.mail, "INBOX", uid)

	cmds := secondPass(t, h, w)

	if !hasPrefixCommand(cmds, "SELECT INBOX") {
		t.Errorf("the flagged folder was skipped; commands = %q", cmds)
	}

	for _, m := range h.cacheMessages("INBOX") {
		if m.MessageID == "in2@test" && (len(m.Flags) == 0 || m.Flags[0] != string(imapc.FlagSeen)) {
			t.Errorf("flags of in2 = %v, want \\Seen applied", m.Flags)
		}
	}
}

// TestQuietPassStillSeesExpunge proves an expunge moves MESSAGES, so the folder
// is resynced and the row dropped.
func TestQuietPassStillSeesExpunge(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := quietHarness(t, h)

	uid := h.mail.Append("INBOX", rawMessage("<in2@test>", "Inbox two", "", ""))

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("ingest pass: %v", err)
	}

	expungeOnServer(t, h.mail, "INBOX", uid)

	secondPass(t, h, w)

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 1 {
		t.Errorf("INBOX cached %d messages after the expunge, want 1", len(msgs))
	}
}

// starOnServer adds \Flagged to one message through a second client. It changes
// neither UNSEEN nor, on a server without CONDSTORE, anything STATUS reports.
func starOnServer(t *testing.T, h *harness, folder string, uid imapc.UID) {
	t.Helper()

	sess, err := h.mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), folder, nil); err != nil {
		t.Fatalf("Select %q: %v", folder, err)
	}

	if err := sess.Store(context.Background(), imapc.UIDs(uid), imapc.FlagOpAdd, []imapc.Flag{"\\Flagged"}); err != nil {
		t.Fatalf("Store \\Flagged on %d: %v", uid, err)
	}
}

// TestQuietPlainServerFindsInvisibleFlagChangeOnRecheck proves the documented
// limit and its remedy: without CONDSTORE a star leaves STATUS as it was, so the
// next passes skip the folder, and the periodic full resync applies it.
func TestQuietPlainServerFindsInvisibleFlagChangeOnRecheck(t *testing.T) {
	t.Parallel()

	h := newHarnessWithOptions(t, harnessOptions{caps: imapctest.MinimalCapabilities()})
	h.mail.SeedFolder("INBOX")
	uid := h.mail.Append("INBOX", rawMessage("<in1@test>", "Inbox one", "", ""))

	w := mustWorker(t, h)

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("first syncPass: %v", err)
	}

	starOnServer(t, h, "INBOX", uid)

	if cmds := secondPass(t, h, w); hasPrefixCommand(cmds, "SELECT") {
		t.Fatalf("a plain-server folder with an unchanged STATUS was selected before the recheck; commands = %q", cmds)
	}

	h.clock.Advance(quietRecheckPlain)

	if cmds := secondPass(t, h, w); !hasPrefixCommand(cmds, "SELECT INBOX") {
		t.Fatalf("the periodic recheck did not resync the folder; commands = %q", cmds)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 || len(msgs[0].Flags) == 0 || msgs[0].Flags[0] != "\\Flagged" {
		t.Errorf("after the recheck INBOX = %+v, want \\Flagged applied", msgs)
	}
}

// TestQuietFailedPassDoesNotMarkTheFolder proves a pass that dies in a folder
// leaves it unrecorded, so the retry resyncs it and the mail is not lost.
func TestQuietFailedPassDoesNotMarkTheFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := quietHarness(t, h)

	h.mail.Append("INBOX", rawMessage("<in2@test>", "Inbox two", "", ""))

	failing := &failSelectOnceSession{Session: openSession(t, h), folder: "INBOX"}
	if err := w.syncPass(t.Context(), failing); err == nil {
		t.Fatal("syncPass = nil, want the scripted INBOX select failure")
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 1 {
		t.Fatalf("INBOX cached %d messages after the failed pass, want 1", len(msgs))
	}

	// The failed pass already saved the folder's new STATUS. Were that enough to
	// skip it, the retry would never ingest the message.
	secondPass(t, h, w)

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 2 {
		t.Errorf("INBOX cached %d messages after the retry, want 2", len(msgs))
	}
}

// TestFolderQuiet pins the rule itself: a folder is quiet only against the exact
// STATUS it was last synced against, never without a record or a usable STATUS,
// and never past the recheck age for the kind of server.
func TestFolderQuiet(t *testing.T) {
	t.Parallel()

	base := time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC)

	synced := store.CachedFolder{
		ID: 7, Name: "INBOX", UIDValidity: 11, UIDNext: 21, HighestModSeq: 31, Total: 4, Unread: 2,
	}
	plain := store.CachedFolder{ID: 8, Name: "Plain", UIDValidity: 11, UIDNext: 21, Total: 4, Unread: 2}

	tests := map[string]struct {
		folder store.CachedFolder
		change func(*store.CachedFolder)
		age    time.Duration
		record bool
		plain  bool // the server does not offer CONDSTORE
		want   bool
	}{
		"same STATUS":                  {folder: synced, record: true, want: true},
		"never synced by this worker":  {folder: synced, want: false},
		"UIDVALIDITY moved":            {folder: synced, change: func(f *store.CachedFolder) { f.UIDValidity++ }, record: true},
		"UIDNEXT moved":                {folder: synced, change: func(f *store.CachedFolder) { f.UIDNext++ }, record: true},
		"HIGHESTMODSEQ moved":          {folder: synced, change: func(f *store.CachedFolder) { f.HighestModSeq++ }, record: true},
		"MESSAGES moved":               {folder: synced, change: func(f *store.CachedFolder) { f.Total-- }, record: true},
		"UNSEEN moved":                 {folder: synced, change: func(f *store.CachedFolder) { f.Unread-- }, record: true},
		"MODSEQ server inside recheck": {folder: synced, age: quietRecheckModSeq - time.Second, record: true, want: true},
		"MODSEQ server at recheck":     {folder: synced, age: quietRecheckModSeq, record: true},
		"plain server inside recheck":  {folder: plain, plain: true, age: quietRecheckPlain - time.Second, record: true, want: true},
		"plain server at recheck":      {folder: plain, plain: true, age: quietRecheckPlain, record: true},
		"plain server ignores MODSEQ":  {folder: synced, plain: true, change: func(f *store.CachedFolder) { f.HighestModSeq++ }, record: true, want: true},
		"STATUS failed, no UIDNEXT": {
			folder: store.CachedFolder{ID: 9, Name: "Broken", UIDValidity: 11}, record: true,
		},
		"STATUS failed, no UIDVALIDITY": {
			folder: store.CachedFolder{ID: 10, Name: "Broken", UIDNext: 21}, record: true,
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			w := &worker{folderDone: make(map[int64]folderDone)}

			condstore := !tc.plain

			if tc.record {
				w.markFolderDone(tc.folder, base, condstore)
			}

			now := base.Add(tc.age)

			current := tc.folder
			if tc.change != nil {
				tc.change(&current)
			}

			if got := w.folderQuiet(current, now, condstore); got != tc.want {
				t.Errorf("folderQuiet = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestMarkFolderDoneIgnoresUnselectableFolder proves a folder the pass could not
// open is not recorded as synced.
func TestMarkFolderDoneIgnoresUnselectableFolder(t *testing.T) {
	t.Parallel()

	f := store.CachedFolder{ID: 3, Name: "Gone", UIDValidity: 1, UIDNext: 2}
	w := &worker{
		folderDone:   make(map[int64]folderDone),
		unselectable: map[string]struct{}{f.Name: {}},
	}

	w.markFolderDone(f, time.Date(2026, 1, 2, 3, 4, 5, 0, time.UTC), true)

	if _, ok := w.folderDone[f.ID]; ok {
		t.Error("an unselectable folder was recorded as synced")
	}
}
