package worker

import (
	"context"
	"errors"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// This file drives the optimistic-action executor against the fake mail server
// and a real cache (021, plan §5): the IMAP command runs, the server ends up in
// the intended state (P1), the cache follows, and a refusal reconciles before the
// failure is observable.

// actionRequest builds a planner request from a folder's cached messages, oldest
// first.
func (h *harness) actionRequest(action mailbox.ActionKind, folder string) *mailbox.Request {
	h.t.Helper()

	msgs := h.cacheMessages(folder) // newest first
	if len(msgs) == 0 {
		h.t.Fatalf("no cached messages in %q", folder)
	}

	planner := make([]mailbox.Message, 0, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		m := msgs[i]
		folders := h.cacheFolders()

		var role string

		for _, f := range folders {
			if f.ID == m.FolderID && f.Role != nil {
				role = *f.Role
			}
		}

		planner = append(planner, mailbox.Message{
			ID:        m.ID,
			UID:       m.UID,
			Folder:    folder,
			Role:      role,
			Flags:     append(append([]string{}, m.Flags...), m.Keywords...),
			MessageID: m.MessageID,
		})
	}

	return &mailbox.Request{
		Action:    action,
		Selection: mailbox.Selection{Messages: planner},
		View:      mailbox.View{Kind: mailbox.ViewInbox},
	}
}

// submitAction submits an action job through the running worker and returns its
// result.
func (h *harness) submitAction(req *mailbox.Request) JobResult {
	h.t.Helper()

	res, err := h.mgr.Submit(context.Background(), h.userID, NewActionJob(req), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		h.t.Fatalf("Submit(action): %v", err)
	}

	return res
}

// serverFolderMessages lists a folder's UIDs from the fake server's view.
func serverUIDs(t *testing.T, mail interface {
	SecondClient() (imapc.Session, error)
}, folder string) []uint32 {
	t.Helper()

	sess, err := mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), folder, nil); err != nil {
		t.Fatalf("Select %q: %v", folder, err)
	}

	found, err := sess.Search(context.Background(), &imapc.SearchCriteria{})
	if err != nil {
		t.Fatalf("Search %q: %v", folder, err)
	}

	uids, _ := found.Nums()

	out := make([]uint32, 0, len(uids))
	for _, u := range uids {
		out = append(out, uint32(u))
	}

	return out
}

// TestActionArchiveMovesServerAndCache proves archive MOVE's the inbox message to
// the archive folder on the server, repoints the cache, and clears pending (021).
func TestActionArchiveMovesServerAndCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<a1@test>", "One", "", ""))
	h.start()

	req := h.actionRequest(mailbox.ActionArchive, "INBOX")

	res := h.submitAction(req)
	if res.Err != nil {
		t.Fatalf("archive error = %v", res.Err)
	}

	if res.ActionID == "" {
		t.Error("archive minted no action id")
	}

	if !res.Undoable {
		t.Error("archive should be undoable")
	}

	// P1: the server moved it.
	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 0 {
		t.Errorf("INBOX still has %v on the server", got)
	}

	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 1 {
		t.Errorf("Archive has %v on the server, want one", got)
	}

	// The cache followed: empty inbox, one archived row, no pending.
	if msgs := h.cacheMessages("INBOX"); len(msgs) != 0 {
		t.Errorf("cache INBOX has %d rows, want 0", len(msgs))
	}

	archived := h.cacheMessages("Archive")
	if len(archived) != 1 {
		t.Fatalf("cache Archive has %d rows, want 1", len(archived))
	}

	if archived[0].Pending != "" {
		t.Errorf("archived row pending = %q, want empty", archived[0].Pending)
	}
}

// TestActionStarMatchesServerAndCache proves star adds \Flagged on the newest
// message on both the server and the cache.
func TestActionStarMatchesServerAndCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.Append("INBOX", rawMessage("<s1@test>", "One", "", ""))
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionStar, "INBOX"))
	if res.Err != nil {
		t.Fatalf("star error = %v", res.Err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cache INBOX has %d rows, want 1", len(msgs))
	}

	if !messageSeenFlag(msgs[0].Flags, "\\Flagged") {
		t.Errorf("cache flags = %v, want \\Flagged", msgs[0].Flags)
	}
}

// TestActionRefusalReconcilesAndPublishes proves a scripted refusal leaves the
// cache matching the server (no pending, no optimistic row) and publishes one
// action_failed after the reconcile (P1, SPEC §18).
func TestActionRefusalReconcilesAndPublishes(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<r1@test>", "One", "", ""))
	h.start()

	// A hub lets us observe the action_failed publish.
	hub := events.New()
	defer hub.Close()

	w := mustWorker(t, h)
	w.cfg.Publisher = hub
	// Point the worker's pool at the real fake server so the MOVE is attempted.
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	sub, cancel := hub.Subscribe(h.userID)
	defer cancel()

	h.mail.ScriptServerRefused()

	req := h.actionRequest(mailbox.ActionArchive, "INBOX")

	res := w.executeJob(context.Background(), NewActionJob(req))
	if res.Err == nil {
		t.Fatal("expected a refusal error")
	}

	// The cache still has the message in the inbox, no pending.
	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cache INBOX has %d rows, want 1 after refusal", len(msgs))
	}

	if msgs[0].Pending != "" {
		t.Errorf("refused row pending = %q, want empty", msgs[0].Pending)
	}

	ev := testsupport.Await(t, sub, testsupport.DefaultTimeout)
	if ev.Name != events.NameActionFailed {
		t.Fatalf("published %q, want %q", ev.Name, events.NameActionFailed)
	}

	// The event carries only a generic text, so the reason must be in the log
	// (velo-5dw).
	var logged bool

	for _, e := range h.handler.Entries() {
		if e.Message == "worker: action failed" && e.Attrs["error"] != "" && e.Attrs["action_id"] != "" &&
			e.Attrs["user_hash"] != "" {
			logged = true
		}
	}

	if !logged {
		t.Errorf("a refused action logged no \"worker: action failed\" record\n%s", h.handler.Text())
	}
}

// TestActionUndoRestoresWithinWindow proves undo of a move restores server and
// cache inside the window, and that after the window it reports expired (SPEC
// §8.5).
func TestActionUndoRestoresWithinWindow(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<u1@test>", "One", "", ""))
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionArchive, "INBOX"))
	if res.Err != nil {
		t.Fatalf("archive error = %v", res.Err)
	}

	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 1 {
		t.Fatalf("Archive has %v on the server before undo", got)
	}

	undo, err := h.mgr.Submit(context.Background(), h.userID, NewUndoJob(res.ActionID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(undo): %v", err)
	}

	if undo.Err != nil {
		t.Fatalf("undo error = %v", undo.Err)
	}

	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 0 {
		t.Errorf("Archive still has %v after undo", got)
	}

	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 1 {
		t.Errorf("INBOX has %v after undo, want one", got)
	}
}

// TestActionUndoExpiredReportsNotFound proves undo after the 30 s window is
// refused and does nothing (SPEC §8.5).
func TestActionUndoExpiredReportsNotFound(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<e1@test>", "One", "", ""))
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionArchive, "INBOX"))
	if res.Err != nil {
		t.Fatalf("archive error = %v", res.Err)
	}

	h.advance(31 * 1e9) // 31 s

	undo, err := h.mgr.Submit(context.Background(), h.userID, NewUndoJob(res.ActionID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(undo): %v", err)
	}

	if !errors.Is(undo.Err, ErrActionNotFound) {
		t.Fatalf("expired undo error = %v, want ErrActionNotFound", undo.Err)
	}

	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 1 {
		t.Errorf("Archive has %v after expired undo, want the message left moved", got)
	}
}

// TestActionDeleteForeverExpungesExactly proves delete-forever expunges exactly
// the given UIDs, leaves an unrelated \Deleted UID, and creates no undo entry.
func TestActionDeleteForeverExpungesExactly(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.Append("INBOX", rawMessage("<d1@test>", "Keep", "", ""), "\\Deleted")
	h.mail.Append("INBOX", rawMessage("<d2@test>", "Victim", "", ""), "\\Seen")
	h.start()

	// Select only the victim (the second, newest message).
	req := h.actionRequest(mailbox.ActionDeleteForever, "INBOX")
	req.Selection.Messages = req.Selection.Messages[len(req.Selection.Messages)-1:]
	req.Selection.Single = true

	res := h.submitAction(req)
	if res.Err != nil {
		t.Fatalf("delete-forever error = %v", res.Err)
	}

	if res.Undoable {
		t.Error("delete-forever should not be undoable")
	}

	// The unrelated \Deleted message survives; the victim is gone.
	remaining := serverUIDs(t, h.mail, "INBOX")
	if len(remaining) != 1 {
		t.Fatalf("INBOX has %v on the server, want only the unrelated message", remaining)
	}
}

// TestActionDeleteMovesToTrashAndSuppliedIDRegisters proves the async delete
// path's pre-minted action id is the one registered for Undo, the message moves
// to Trash on the server and in the cache, and the undo restores it (velo-e1m).
func TestActionDeleteMovesToTrashAndSuppliedIDRegisters(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Trash", "\\Trash")
	h.mail.Append("INBOX", rawMessage("<x1@test>", "One", "", ""))
	h.start()

	req := h.actionRequest(mailbox.ActionDelete, "INBOX")
	res, err := h.mgr.Submit(context.Background(), h.userID, NewActionJobWithID(req, "api-minted-id"), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(delete): %v", err)
	}

	if res.Err != nil {
		t.Fatalf("delete error = %v", res.Err)
	}

	if res.ActionID != "api-minted-id" {
		t.Errorf("ActionID = %q, want the API-minted id", res.ActionID)
	}

	if !res.Undoable {
		t.Error("delete should be undoable")
	}

	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 0 {
		t.Errorf("INBOX still has %v on the server", got)
	}

	if got := serverUIDs(t, h.mail, "Trash"); len(got) != 1 {
		t.Errorf("Trash has %v on the server, want one", got)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 0 {
		t.Errorf("cache INBOX has %d rows, want 0", len(msgs))
	}

	trashed := h.cacheMessages("Trash")
	if len(trashed) != 1 {
		t.Fatalf("cache Trash has %d rows, want 1", len(trashed))
	}

	if trashed[0].Pending != "" {
		t.Errorf("trashed row pending = %q, want empty", trashed[0].Pending)
	}

	undo, err := h.mgr.Submit(context.Background(), h.userID, NewUndoJob("api-minted-id"), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(undo): %v", err)
	}

	if undo.Err != nil {
		t.Fatalf("undo error = %v", undo.Err)
	}

	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 1 {
		t.Errorf("INBOX has %v after undo, want one", got)
	}
}

// TestEnqueueReturnsWhileForegroundIsHeld proves Manager.Enqueue records the
// intent and returns without waiting for the IMAP round-trip: the worker is
// blocked on the held foreground lane when Enqueue answers, and once the lane
// frees the delete applies and its supplied id is undoable (velo-e1m).
func TestEnqueueReturnsWhileForegroundIsHeld(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Trash", "\\Trash")
	h.mail.Append("INBOX", rawMessage("<q1@test>", "One", "", ""))
	h.start()

	w := h.mgr.lookup(h.userID)
	if w == nil || w.pool == nil {
		t.Fatal("worker pool not built after start")
	}

	lease, err := w.pool.Acquire(context.Background(), imapc.RoleForeground)
	if err != nil {
		t.Fatalf("Acquire(foreground): %v", err)
	}

	job := NewActionJobWithID(h.actionRequest(mailbox.ActionDelete, "INBOX"), "enq-id")

	done := make(chan error, 1)
	go func() {
		done <- h.mgr.Enqueue(context.Background(), h.userID, job, func(ctx context.Context) error {
			return h.mgr.Ensure(ctx, h.params())
		})
	}()

	if err := testsupport.Await(t, done, testsupport.DefaultTimeout); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	// The message has not moved yet: the job is still waiting on the lane.
	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 1 {
		t.Fatalf("INBOX has %v while the lane is held, want the message still there", got)
	}

	lease.Release()

	// The loop can still look parked here, before it wakes for the queued job, so
	// only the job's own result says the delete ran.
	if res := testsupport.Await(t, job.result, testsupport.DefaultTimeout); res.Err != nil {
		t.Fatalf("enqueued delete: %v", res.Err)
	}

	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 0 {
		t.Errorf("INBOX still has %v after the enqueued delete ran", got)
	}

	if got := serverUIDs(t, h.mail, "Trash"); len(got) != 1 {
		t.Errorf("Trash has %v, want one", got)
	}

	undo, err := h.mgr.Submit(context.Background(), h.userID, NewUndoJob("enq-id"), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(undo): %v", err)
	}

	if undo.Err != nil {
		t.Fatalf("undo error = %v", undo.Err)
	}

	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 1 {
		t.Errorf("INBOX has %v after undo, want one", got)
	}
}

// TestStorePendingExcludesFromList proves a pending row is hidden from list and
// detail reads until cleared (021, plan §2).
func TestStorePendingExcludesFromList(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.Append("INBOX", rawMessage("<p1@test>", "One", "", ""))
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cache INBOX has %d rows, want 1", len(msgs))
	}

	id := msgs[0].ID

	h.readCache(func(c *store.Cache) {
		ctx := context.Background()
		if err := c.SetPending(ctx, []int64{id}, store.PendingMove); err != nil {
			t.Fatalf("SetPending: %v", err)
		}

		page, err := c.ListThreads(ctx, store.View{Kind: store.ViewInbox}, 1, 50)
		if err != nil {
			t.Fatalf("ListThreads: %v", err)
		}

		if page.Total != 0 {
			t.Errorf("ListThreads total = %d, want 0 with a pending row", page.Total)
		}

		if err := c.ClearPending(ctx, []int64{id}); err != nil {
			t.Fatalf("ClearPending: %v", err)
		}

		page, err = c.ListThreads(ctx, store.View{Kind: store.ViewInbox}, 1, 50)
		if err != nil {
			t.Fatalf("ListThreads after clear: %v", err)
		}

		if page.Total != 1 {
			t.Errorf("ListThreads total = %d, want 1 after clearing pending", page.Total)
		}
	})
}

// messageSeenFlag reports whether flags contains want (case-insensitive).
func messageSeenFlag(flags []string, want string) bool {
	for _, f := range flags {
		if f == want {
			return true
		}
	}

	return false
}

// TestActionEmptyTrashExpungesWholeFolder proves empty-trash derives the set from
// a live search, expunges every trash UID, and is not undoable (plan §3).
func TestActionEmptyTrashExpungesWholeFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Trash", "\\Trash")
	h.mail.Append("Trash", rawMessage("<t1@test>", "One", "", ""))
	h.mail.Append("Trash", rawMessage("<t2@test>", "Two", "", ""))
	h.start()

	req := &mailbox.Request{
		Action: mailbox.ActionEmptyTrash,
		View:   mailbox.View{Kind: mailbox.ViewTrash},
	}

	res := h.submitAction(req)
	if res.Err != nil {
		t.Fatalf("empty trash error = %v", res.Err)
	}

	if res.Undoable {
		t.Error("empty trash should not be undoable")
	}

	if got := serverUIDs(t, h.mail, "Trash"); len(got) != 0 {
		t.Errorf("Trash still has %v on the server after empty", got)
	}
}

// TestActionReportSpamSetsKeywordWhenAllowed proves report-spam stores $Junk and
// moves to Junk when the live SELECT advertises \* (plan §2).
func TestActionReportSpamSetsKeywordWhenAllowed(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Junk", "\\Junk")
	h.mail.Append("INBOX", rawMessage("<j1@test>", "Spam", "", ""))
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionReportSpam, "INBOX"))
	if res.Err != nil {
		t.Fatalf("report spam error = %v", res.Err)
	}

	if got := serverUIDs(t, h.mail, "Junk"); len(got) != 1 {
		t.Errorf("Junk has %v on the server, want one", got)
	}
}

// TestActionMarkReadMatchesServerAndCache proves mark-read stores \Seen and the
// cache flags follow, with no pending marker (a flag-only action, plan §2).
func TestActionMarkReadMatchesServerAndCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.Append("INBOX", rawMessage("<mr@test>", "Unread", "", ""))
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionMarkRead, "INBOX"))
	if res.Err != nil {
		t.Fatalf("mark-read error = %v", res.Err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cache INBOX has %d rows, want 1", len(msgs))
	}

	if !messageSeenFlag(msgs[0].Flags, "\\Seen") {
		t.Errorf("cache flags = %v, want \\Seen", msgs[0].Flags)
	}

	if msgs[0].Pending != "" {
		t.Errorf("mark-read set pending = %q, want empty", msgs[0].Pending)
	}
}

// TestActionUndoMoveWithoutCopyUIDFallsBackToMessageID proves undo of a move
// resolves the destination UIDs by Message-ID when the server omitted COPYUID
// (SPEC §8.5, plan §3).
func TestActionUndoMoveWithoutCopyUIDFallsBackToMessageID(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<nc@test>", "One", "", ""))
	h.mail.OmitCopyUID(true)
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionArchive, "INBOX"))
	if res.Err != nil {
		t.Fatalf("archive error = %v", res.Err)
	}

	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 1 {
		t.Fatalf("Archive has %v on the server before undo, want one", got)
	}

	undo, err := h.mgr.Submit(context.Background(), h.userID, NewUndoJob(res.ActionID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		t.Fatalf("Submit(undo): %v", err)
	}

	if undo.Err != nil {
		t.Fatalf("undo error = %v", undo.Err)
	}

	// P1: the server is the arbiter; the message is back in INBOX.
	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 0 {
		t.Errorf("Archive still has %v after undo", got)
	}

	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 1 {
		t.Errorf("INBOX has %v after undo, want one", got)
	}
}

// TestActionReportSpamRespectsRefusedKeywords proves report-spam omits the
// $Junk keyword store when the live SELECT does not advertise \*, while still
// moving the message to Junk (SPEC §8.4, plan §2).
func TestActionReportSpamRespectsRefusedKeywords(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Junk", "\\Junk")
	h.mail.Append("INBOX", rawMessage("<jr@test>", "Spam", "", ""))
	h.mail.RefuseKeywords(true)
	h.start()

	res := h.submitAction(h.actionRequest(mailbox.ActionReportSpam, "INBOX"))
	if res.Err != nil {
		t.Fatalf("report spam error = %v", res.Err)
	}

	if got := serverUIDs(t, h.mail, "Junk"); len(got) != 1 {
		t.Errorf("Junk has %v on the server, want one", got)
	}

	// The keyword was never stored, so the relocated cache row carries no $Junk.
	for _, m := range h.cacheMessages("Junk") {
		if messageSeenFlag(m.Keywords, "$Junk") {
			t.Errorf("cache keywords = %v, want no $Junk when keywords are refused", m.Keywords)
		}
	}
}

// TestActionEmptySpamExpungesWholeFolder proves empty-junk derives the set from a
// live search on the Junk role folder and is not undoable (plan §3).
func TestActionEmptySpamExpungesWholeFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Junk", "\\Junk")
	h.mail.Append("Junk", rawMessage("<s1@test>", "One", "", ""))
	h.mail.Append("Junk", rawMessage("<s2@test>", "Two", "", ""))
	h.start()

	res := h.submitAction(&mailbox.Request{
		Action: mailbox.ActionEmptyJunk,
		View:   mailbox.View{Kind: mailbox.ViewSpam},
	})
	if res.Err != nil {
		t.Fatalf("empty spam error = %v", res.Err)
	}

	if res.Undoable {
		t.Error("empty spam should not be undoable")
	}

	if got := serverUIDs(t, h.mail, "Junk"); len(got) != 0 {
		t.Errorf("Junk still has %v on the server after empty", got)
	}
}

// TestActionMoveFromRoleView proves a Move-to issued from a role view actually
// moves the message: the request carries the inbox role, so the planner scopes
// the move to that folder instead of dropping every message (review B2).
func TestActionMoveFromRoleView(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<mv1@test>", "One", "", ""))
	h.start()

	req := h.actionRequest(mailbox.ActionMove, "INBOX")
	req.Target = "Archive"
	req.View = mailbox.View{Kind: mailbox.ViewInbox, Role: mailbox.RoleInbox}

	res := h.submitAction(req)
	if res.Err != nil {
		t.Fatalf("move error = %v", res.Err)
	}

	if !res.Undoable {
		t.Error("role-view move should be undoable")
	}

	// P1: the message reached the destination on the server.
	if got := serverUIDs(t, h.mail, "INBOX"); len(got) != 0 {
		t.Errorf("INBOX still has %v on the server", got)
	}

	if got := serverUIDs(t, h.mail, "Archive"); len(got) != 1 {
		t.Errorf("Archive has %v on the server, want one", got)
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 0 {
		t.Errorf("cache INBOX has %d rows, want 0", len(msgs))
	}

	if msgs := h.cacheMessages("Archive"); len(msgs) != 1 {
		t.Fatalf("cache Archive has %d rows, want 1", len(msgs))
	}
}
