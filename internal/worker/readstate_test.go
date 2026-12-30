package worker

import (
	"context"
	"slices"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/mailbox"
)

func wantReadChanged(t *testing.T, h *harness, pub *fakePublisher, want int) {
	t.Helper()

	got := pub.byName(events.NameChanged)
	if len(got) != want {
		t.Fatalf("published %d changed events, want %d", len(got), want)
	}

	inbox := h.cacheMessages("INBOX")[0].FolderID

	for _, ev := range got {
		changed, ok := ev.Data.(events.Changed)
		if !ok || !slices.Equal(changed.Folders, []int64{inbox}) || len(changed.Threads) != 1 {
			t.Errorf("changed = %+v, want the inbox and one thread", ev.Data)
		}
	}
}

func (h *harness) cacheSeen() bool {
	h.t.Helper()

	return messageSeen(h.cacheMessages("INBOX")[0].Flags)
}

// TestMarkReadUnreadAndUndoPublishChanged proves every read-state action is
// announced once the cache holds it.
func TestMarkReadUnreadAndUndoPublishChanged(t *testing.T) {
	t.Parallel()

	h, w, pub := starWorker(t)

	var cachedAtPublish []bool

	pub.onPublish = func(ev events.Event) {
		if ev.Name == events.NameChanged {
			cachedAtPublish = append(cachedAtPublish, h.cacheSeen())
		}
	}

	run := func(job *Job) JobResult {
		t.Helper()

		res := w.executeJob(context.Background(), job)
		if res.Err != nil {
			t.Fatalf("job: %v", res.Err)
		}

		return res
	}

	run(NewActionJob(h.actionRequest(mailbox.ActionMarkRead, "INBOX")))
	wantReadChanged(t, h, pub, 1)

	res := run(NewActionJob(h.actionRequest(mailbox.ActionMarkUnread, "INBOX")))
	wantReadChanged(t, h, pub, 2)

	run(NewUndoJob(res.ActionID))
	wantReadChanged(t, h, pub, 3)

	if !slices.Equal(cachedAtPublish, []bool{true, false, true}) {
		t.Errorf("cached \\Seen at publish = %v, want [true false true]", cachedAtPublish)
	}
}

// TestReadStateFailureAnnouncesReconciledCache proves a refused action or undo
// is announced too, as part of it may have reached the server and the cache.
func TestReadStateFailureAnnouncesReconciledCache(t *testing.T) {
	t.Parallel()

	t.Run("action", func(t *testing.T) {
		t.Parallel()

		h, w, pub := starWorker(t)
		req := h.actionRequest(mailbox.ActionMarkRead, "INBOX")

		h.mail.ScriptServerRefused()

		if res := w.executeJob(context.Background(), NewActionJob(req)); res.Err == nil {
			t.Fatal("expected a failure")
		}

		wantReadChanged(t, h, pub, 1)
	})

	t.Run("undo", func(t *testing.T) {
		t.Parallel()

		h, w, pub := starWorker(t)

		res := w.executeJob(context.Background(), NewActionJob(h.actionRequest(mailbox.ActionMarkRead, "INBOX")))
		if res.Err != nil {
			t.Fatalf("mark-read: %v", res.Err)
		}

		h.mail.ScriptServerRefused()

		if res = w.executeJob(context.Background(), NewUndoJob(res.ActionID)); res.Err == nil {
			t.Fatal("expected a failure")
		}

		wantReadChanged(t, h, pub, 2)
	})
}

// TestMarkReadJobPublishesChangedAndAsksForCounts proves mark-read on open names
// the conversation and asks for the sync that brings the new unread count.
func TestMarkReadJobPublishesChangedAndAsksForCounts(t *testing.T) {
	t.Parallel()

	h, w, pub := starWorker(t)

	job := NewMarkReadJob([]int64{h.cacheMessages("INBOX")[0].ID})
	if res := w.executeJob(context.Background(), job); res.Err != nil {
		t.Fatalf("mark-read: %v", res.Err)
	}

	wantReadChanged(t, h, pub, 1)

	if len(w.syncCh) != 1 {
		t.Error("no sync requested")
	}
}

// TestMarkReadJobRefusedPublishesNothing proves a refused mark-on-open stays
// quiet: a hint would make tabs reload the conversation and submit it again.
func TestMarkReadJobRefusedPublishesNothing(t *testing.T) {
	t.Parallel()

	h, w, pub := starWorker(t)
	w.pool = imapc.NewPool(&refusingStoreOpener{inner: openSession(t, h)},
		h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	job := NewMarkReadJob([]int64{h.cacheMessages("INBOX")[0].ID})
	if res := w.executeJob(context.Background(), job); res.Err == nil {
		t.Fatal("expected a failure")
	}

	if got := pub.byName(events.NameChanged); len(got) != 0 {
		t.Errorf("published %d changed events, want 0", len(got))
	}
}
