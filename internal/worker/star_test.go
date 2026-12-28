package worker

import (
	"context"
	"slices"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/mailbox"
)

// cacheStarred reports whether the only cached INBOX row carries \Flagged.
func (h *harness) cacheStarred() bool {
	h.t.Helper()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		h.t.Fatalf("cache INBOX has %d rows, want 1", len(msgs))
	}

	return messageSeenFlag(msgs[0].Flags, "\\Flagged")
}

// starWorker starts a one-message inbox and returns the loop's worker wired to a
// fake publisher, so a test drives jobs on it directly.
func starWorker(t *testing.T) (*harness, *worker, *fakePublisher) {
	t.Helper()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX", "\\Inbox")
	h.mail.Append("INBOX", rawMessage("<st@test>", "One", "", ""))
	h.start()

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	return h, w, pub
}

func wantStarChanged(t *testing.T, h *harness, got []events.Event, want int) {
	t.Helper()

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

// TestStarUnstarAndUndoPublishChanged proves every star change is announced, as
// no later sync will find a difference to report.
func TestStarUnstarAndUndoPublishChanged(t *testing.T) {
	t.Parallel()

	h, w, pub := starWorker(t)

	res := w.executeJob(context.Background(), NewActionJob(h.actionRequest(mailbox.ActionStar, "INBOX")))
	if res.Err != nil {
		t.Fatalf("star: %v", res.Err)
	}

	wantStarChanged(t, h, pub.byName(events.NameChanged), 1)

	res = w.executeJob(context.Background(), NewActionJob(h.actionRequest(mailbox.ActionUnstar, "INBOX")))
	if res.Err != nil {
		t.Fatalf("unstar: %v", res.Err)
	}

	if h.cacheStarred() {
		t.Error("cache still starred after unstar")
	}

	wantStarChanged(t, h, pub.byName(events.NameChanged), 2)

	if res = w.executeJob(context.Background(), NewUndoJob(res.ActionID)); res.Err != nil {
		t.Fatalf("undo: %v", res.Err)
	}

	if !h.cacheStarred() {
		t.Error("cache not starred after undo")
	}

	wantStarChanged(t, h, pub.byName(events.NameChanged), 3)
}

// TestStarCachedBeforeServerStore proves the cache answers Starred as soon as the
// event goes out, without waiting for the server.
func TestStarCachedBeforeServerStore(t *testing.T) {
	t.Parallel()

	h, w, pub := starWorker(t)

	var cachedAtPublish, serverAtPublish []bool

	pub.onPublish = func(ev events.Event) {
		if ev.Name != events.NameChanged {
			return
		}

		cachedAtPublish = append(cachedAtPublish, h.cacheStarred())
		serverAtPublish = append(serverAtPublish, serverStarred(t, h))
	}

	res := w.executeJob(context.Background(), NewActionJob(h.actionRequest(mailbox.ActionStar, "INBOX")))
	if res.Err != nil {
		t.Fatalf("star: %v", res.Err)
	}

	if !slices.Equal(cachedAtPublish, []bool{true}) || !slices.Equal(serverAtPublish, []bool{false}) {
		t.Errorf("at publish cached=%v server=%v, want [true] [false]", cachedAtPublish, serverAtPublish)
	}
}

// TestStarPartialCacheWriteIsTakenBack proves a write that fails on a later
// folder does not leave the earlier one starred.
func TestStarPartialCacheWriteIsTakenBack(t *testing.T) {
	t.Parallel()

	h, w, pub := starWorker(t)

	_, byID, _, err := w.plannerFolders(context.Background())
	if err != nil {
		t.Fatalf("plannerFolders: %v", err)
	}

	op := mailbox.Op{
		Kind:   mailbox.OpStoreFlags,
		Folder: "INBOX",
		UIDs:   []uint32{h.cacheMessages("INBOX")[0].UID},
		FlagOp: mailbox.FlagAdd,
		Flags:  []string{"\\Flagged"},
	}
	missing := op
	missing.Folder = "Gone"

	if err := w.startStars(context.Background(), []mailbox.Op{op, missing}, byID); err == nil {
		t.Fatal("expected a failure")
	}

	if h.cacheStarred() {
		t.Error("cache kept the first folder's star")
	}

	if got := pub.byName(events.NameChanged); len(got) != 0 {
		t.Errorf("published %d changed events, want 0", len(got))
	}
}

func serverStarred(t *testing.T, h *harness) bool {
	t.Helper()

	sess, err := h.mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), "INBOX", nil); err != nil {
		t.Fatalf("Select: %v", err)
	}

	msgs, err := sess.Fetch(context.Background(), imapc.UIDs(imapc.UID(h.cacheMessages("INBOX")[0].UID)),
		&imapc.FetchOptions{Flags: true})
	if err != nil || len(msgs) != 1 {
		t.Fatalf("Fetch = %d messages, %v", len(msgs), err)
	}

	return slices.Contains(msgs[0].Flags, imapc.FlagFlagged)
}

// TestStarFailureRollsBack proves a star or an undo the server never took leaves
// the cache as it was, even when the server cannot be asked, and announces it.
func TestStarFailureRollsBack(t *testing.T) {
	t.Parallel()

	for name, script := range map[string]func(h *harness){
		"refused":      func(h *harness) { h.mail.ScriptServerRefused() },
		"disconnected": func(h *harness) { h.mail.ScriptDisconnect() },
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, w, pub := starWorker(t)
			req := h.actionRequest(mailbox.ActionStar, "INBOX")

			script(h)

			if res := w.executeJob(context.Background(), NewActionJob(req)); res.Err == nil {
				t.Fatal("expected a failure")
			}

			if h.cacheStarred() {
				t.Error("cache kept the star the server never took")
			}

			wantStarChanged(t, h, pub.byName(events.NameChanged), 2)
		})
	}

	t.Run("undo", func(t *testing.T) {
		t.Parallel()

		h, w, pub := starWorker(t)

		res := w.executeJob(context.Background(), NewActionJob(h.actionRequest(mailbox.ActionStar, "INBOX")))
		if res.Err != nil {
			t.Fatalf("star: %v", res.Err)
		}

		h.mail.ScriptServerRefused()

		if res = w.executeJob(context.Background(), NewUndoJob(res.ActionID)); res.Err == nil {
			t.Fatal("expected a failure")
		}

		if !h.cacheStarred() {
			t.Error("cache lost the star the server still has")
		}

		wantStarChanged(t, h, pub.byName(events.NameChanged), 3)
	})
}
