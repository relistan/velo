package worker

import (
	"context"
	"strconv"
	"testing"
	"time"
	"velo/internal/testsupport"

	"velo/internal/imapc"
	"velo/internal/store"
)

// bodyWords seeds one Inbox message per body word and returns an unstarted
// worker over them with their row ids in the same order.
func bodyWords(t *testing.T, h *harness, words ...string) (*worker, []int64) {
	t.Helper()

	h.mail.SeedFolder("INBOX")
	sess := openSession(t, h)

	for i, word := range words {
		raw := rawMessage("<words"+strconv.Itoa(i)+"@test>", "Words", "", "")
		raw = append(raw, []byte(word+"\r\n")...)

		if _, err := sess.Append(t.Context(), "INBOX", raw, nil, h.clock.Now()); err != nil {
			t.Fatalf("Append: %v", err)
		}
	}

	w := mustWorker(t, h)
	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(prefetchMaxPending)

	byUID := map[uint32]int64{}
	for _, m := range h.cacheMessages("INBOX") {
		byUID[m.UID] = m.ID
	}

	ids := make([]int64, len(words))
	for i := range words {
		ids[i] = byUID[uint32(i+1)]
	}

	return w, ids
}

func (h *harness) wantMatches(word string, want int) {
	h.t.Helper()

	if got := h.ftsMatches(word); got != want {
		h.t.Errorf("%q matches %d messages, want %d", word, got, want)
	}
}

func TestOpenIndexesBodyText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := bodyWords(t, h, "zebra", "okapi")

	h.wantMatches("zebra", 0)
	openBody(t, w, ids[0])
	h.wantMatches("zebra", 1)
	h.wantMatches("okapi", 0)
}

func TestPrefetchIndexesBodyText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := bodyWords(t, h, "zebra", "okapi")

	prefetchAll(w, ids)
	h.wantMatches("zebra", 1)
	h.wantMatches("okapi", 1)
}

func TestDraftReadIndexesBodyText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Drafts", `\Drafts`)
	h.mail.Append("Drafts", append(rawMessage("<draft@test>", "Draft", "", ""), "zebra\r\n"...))
	h.start()

	id := h.cacheMessages("Drafts")[0].ID
	h.wantMatches("zebra", 0)

	res, err := h.mgr.Submit(context.Background(), h.userID, NewDraftReadJob(id, ""), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || res.Err != nil {
		t.Fatalf("draft read = %v / %v", res.Err, err)
	}

	h.settle()
	h.wantMatches("zebra", 1)
}

// TestBodyTextCountsAgainstTheCapOnOpen proves the cap holds once the text is
// stored, sparing the message just opened.
func TestBodyTextCountsAgainstTheCapOnOpen(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := bodyWords(t, h, "zebra", "okapi")

	openBody(t, w, ids[0])
	w.cfg.BodyDiskBytes = storedBodyBytes(t, w) * 3 / 2
	openBody(t, w, ids[1])

	if got := heldBodies(t, w, ids); got[0] || !got[1] {
		t.Errorf("bodies held = %v, want only the one just opened", got)
	}

	h.wantMatches("zebra", 0)
	h.wantMatches("okapi", 1)
	h.wantMatches("words", 2)
}

// TestWorkerIndexesBodiesCachedWithoutText covers a cache written before body
// text was stored.
func TestWorkerIndexesBodiesCachedWithoutText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", append(rawMessage("<old@test>", "Old", "", ""), "zebra\r\n"...))
	h.start()

	id := h.cacheMessages("INBOX")[0].ID

	h.readCache(func(c *store.Cache) {
		raw := append(rawMessage("<old@test>", "Old", "", ""), "zebra\r\n"...)
		if err := c.PutRawMessage(context.Background(), id, raw); err != nil {
			t.Fatalf("PutRawMessage: %v", err)
		}
	})
	h.wantMatches("zebra", 0)

	// The next worker finds it and indexes it, with nothing downloaded.
	old := h.mgr.lookup(h.userID)
	h.clock.Advance(defaultIdleStop + time.Minute)
	h.awaitDone(old)
	h.start()

	h.wantMatches("zebra", 1)

	if m := h.cacheMessages("INBOX")[0]; m.BodyState != store.BodyStateFull {
		t.Errorf("body_state = %q, want full", m.BodyState)
	}
}

// TestOverCapOpenIndexesItsText proves the text-only path is searchable.
func TestOverCapOpenIndexesItsText(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", largeMultipartMessage("<big@test>"))
	h.start()

	id := h.cacheMessages("INBOX")[0].ID

	res, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(id), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil || res.Err != nil {
		t.Fatalf("fetch body = %v / %v", res.Err, err)
	}

	h.settle()
	h.wantMatches("big AND hello", 1)
}

// TestTextBacklogYieldsToWakesAndFlushes proves a long backlog does not hold up
// new mail, a refresh or a shutdown flush.
func TestTextBacklogYieldsToWakesAndFlushes(t *testing.T) {
	t.Parallel()

	w := mustWorker(t, newHarness(t))
	w.textBacklog = []int64{1}
	w.requestSync()

	if w.indexNextBacklog() || len(w.textBacklog) != 1 {
		t.Fatalf("indexed with a wake queued")
	}

	<-w.syncCh

	flushed := make(chan bool, 1)
	go func() { flushed <- w.flushAsync(context.Background()) }()

	// A backlog that never empties, standing in for the loop.
	stop, stopped := make(chan struct{}), make(chan struct{})
	go func() {
		defer close(stopped)

		for {
			select {
			case <-stop:
				return
			default:
			}

			w.textBacklog = []int64{1}
			w.indexNextBacklog()
		}
	}()

	ok := testsupport.Await(t, flushed, testsupport.DefaultTimeout)
	close(stop)
	<-stopped

	if !ok {
		t.Error("flush was not served during the backlog")
	}
}
