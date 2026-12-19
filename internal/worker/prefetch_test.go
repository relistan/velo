package worker

import (
	"context"
	"testing"

	"velo/internal/imapc"
	"velo/internal/store"
)

// TestPrefetchQueueOrderingBoundAndDedupe proves the shared prefetch queue keeps
// insertion order (newest visible messages first), dedupes repeated ids and
// stops at its bound (velo-qin).
func TestPrefetchQueueOrderingBoundAndDedupe(t *testing.T) {
	t.Parallel()

	q := newPrefetchQueue(3)
	q.replace([]int64{5, 7, 5, 9, 11}, nil)

	if q.len() != 3 {
		t.Fatalf("queued %d, want the bound of 3", q.len())
	}

	var got []int64

	for {
		id, ok := q.next()
		if !ok {
			break
		}

		got = append(got, id)
	}

	if len(got) != 3 || got[0] != 5 || got[1] != 7 || got[2] != 9 {
		t.Fatalf("queue drained %v, want [5 7 9]", got)
	}
}

// TestPrefetchQueueReplacesPendingOnNavigation proves a new list page
// replaces the pending set, cancelling work for the view the user left, and
// that an id already cached is skipped (velo-qin).
func TestPrefetchQueueReplacesPendingOnNavigation(t *testing.T) {
	t.Parallel()

	q := newPrefetchQueue(10)
	q.replace([]int64{1, 2, 3}, nil)
	q.replace([]int64{4, 5}, func(id int64) bool { return id == 4 })

	if q.len() != 1 {
		t.Fatalf("pending after replace = %d, want 1 (4 cached, 5 pending)", q.len())
	}

	if id, _ := q.next(); id != 5 {
		t.Fatalf("next = %d, want 5", id)
	}
}

// TestPrefetchQueueCancelDropsSingleID proves cancelling one id (the user
// opened it) removes it from the pending set without disturbing the rest.
func TestPrefetchQueueCancelDropsSingleID(t *testing.T) {
	t.Parallel()

	q := newPrefetchQueue(10)
	q.replace([]int64{1, 2, 3}, nil)
	q.cancel(2)

	rest := []int64{}
	for {
		id, ok := q.next()
		if !ok {
			break
		}

		rest = append(rest, id)
	}

	if len(rest) != 2 || rest[0] != 1 || rest[1] != 3 {
		t.Fatalf("remaining = %v, want [1 3]", rest)
	}
}

// TestPrefetchFetchesWithoutMarkingRead proves a queued prefetch stores the
// message body but leaves its flags untouched: opening marks read, prefetch
// never does (velo-qin, phase-1 invariant).
func TestPrefetchFetchesWithoutMarkingRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<pf1@test>", "Unread subject", "", ""))

	w := mustWorker(t, h)
	sess := openSession(t, h)

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1", len(msgs))
	}

	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(10)
	w.queuePrefetch([]int64{msgs[0].ID})

	for w.runNextPrefetch() {
	}

	after := h.cacheMessages("INBOX")
	if len(after) != 1 {
		t.Fatalf("cached %d messages after prefetch, want 1", len(after))
	}

	if after[0].BodyState != store.BodyStateFull {
		t.Errorf("body_state after prefetch = %q, want full", after[0].BodyState)
	}

	for _, f := range after[0].Flags {
		if f == "\\Seen" {
			t.Errorf("prefetch marked the message read: flags = %v", after[0].Flags)
		}
	}
}

// TestPrefetchSkipsAlreadyCachedBody proves the queue skips a message whose
// body is already cached, so a repeat open does not refetch (velo-c25).
func TestPrefetchSkipsAlreadyCachedBody(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("Drafts", "\\Drafts")
	h.mail.Append("Drafts", rawMessage("<d1@test>", "Draft", "", ""))

	w := mustWorker(t, h)

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	msgs := h.cacheMessages("Drafts")
	if len(msgs) != 1 {
		t.Fatalf("cached %d drafts, want 1", len(msgs))
	}

	if err := w.cache.PutRawMessage(context.Background(), msgs[0].ID, []byte("Subject: Draft\r\n\r\nbody")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	w.prefetch = newPrefetchQueue(10)
	w.queuePrefetch([]int64{msgs[0].ID})

	if w.prefetch.len() != 0 {
		t.Fatalf("an already-cached message was queued (len %d), want skipped", w.prefetch.len())
	}
}

// TestPrefetchVisibleDraftsOnlyAndSecondOpenNoRefetch proves the Drafts flow
// against the fake IMAP mailbox: only the visible draft ids queued by the list
// request are fetched, the rest stay untouched, and a second list request skips
// every already-cached draft without issuing another FETCH (velo-c25).
func TestPrefetchVisibleDraftsOnlyAndSecondOpenNoRefetch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("Drafts", "\\Drafts")
	h.mail.Append("Drafts", rawMessage("<d1@test>", "Draft one", "", ""))
	h.mail.Append("Drafts", rawMessage("<d2@test>", "Draft two", "", ""))
	h.mail.Append("Drafts", rawMessage("<d3@test>", "Draft three", "", ""))

	w := mustWorker(t, h)

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	msgs := h.cacheMessages("Drafts")
	if len(msgs) != 3 {
		t.Fatalf("cached %d drafts, want 3", len(msgs))
	}

	// The list page shows two drafts: queue just those ids.
	visible := []int64{msgs[0].ID, msgs[1].ID}
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(10)
	h.mail.ResetCommands()
	w.queuePrefetch(visible)

	for w.runNextPrefetch() {
	}

	after := h.cacheMessages("Drafts")
	fetched := 0

	for _, m := range after {
		if m.BodyState == store.BodyStateFull {
			fetched++
		}
	}

	if fetched != 2 {
		t.Errorf("drafts with cached bodies = %d, want the 2 visible ones", fetched)
	}

	afterFetchCommands := countFetchCommands(h.mail.Commands())
	if afterFetchCommands != 2 {
		t.Errorf("FETCH commands = %d, want 2 (the two visible drafts)", afterFetchCommands)
	}

	// A second open of the same page queues the same ids; every one is already
	// cached, so the queue is empty and nothing more is fetched.
	h.mail.ResetCommands()
	w.queuePrefetch(visible)

	if w.prefetch.len() != 0 {
		t.Fatalf("second open queued %d already-cached drafts, want 0", w.prefetch.len())
	}

	for w.runNextPrefetch() {
	}

	if n := countFetchCommands(h.mail.Commands()); n != 0 {
		t.Errorf("second open issued %d FETCH commands, want 0", n)
	}
}

// countFetchCommands counts the fake server's FETCH commands.
func countFetchCommands(commands []string) int {
	n := 0

	for _, c := range commands {
		if len(c) >= 6 && c[:6] == "FETCH " {
			n++
		}
	}

	return n
}
