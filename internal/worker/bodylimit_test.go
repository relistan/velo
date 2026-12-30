package worker

import (
	"context"
	"strconv"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/store"
)

// limitFixture is an unstarted worker over an Inbox holding one message per age
// given, in days before now. ids follow the ages' order.
func limitFixture(t *testing.T, h *harness, ages ...int) (*worker, []int64) {
	t.Helper()

	h.mail.SeedFolder("INBOX")
	sess := openSession(t, h)

	for i, age := range ages {
		raw := rawMessage("<limit"+strconv.Itoa(i)+"@test>", "Limit", "", "")
		date := h.clock.Now().AddDate(0, 0, -age)

		if _, err := sess.Append(t.Context(), "INBOX", raw, nil, date); err != nil {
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

	ids := make([]int64, len(ages))
	for i := range ages {
		ids[i] = byUID[uint32(i+1)]
	}

	return w, ids
}

func prefetchAll(w *worker, ids []int64) {
	w.queuePrefetch(ids)

	for w.runNextPrefetch() {
	}
}

// openBody runs a message open through the loop's job drain.
func openBody(t *testing.T, w *worker, id int64) {
	t.Helper()

	j := NewFetchBodyJob(id)
	if w.enqueue(context.Background(), j) != nil {
		t.Fatal("enqueue failed")
	}

	w.drainJobs()

	res := <-j.result
	if res.Err != nil || len(res.Bytes) == 0 {
		t.Fatalf("open = %v with %d bytes, want the message", res.Err, len(res.Bytes))
	}
}

func heldBodies(t *testing.T, w *worker, ids []int64) []bool {
	t.Helper()

	out := make([]bool, len(ids))

	for i, id := range ids {
		_, ok, err := w.cache.RawMessage(context.Background(), id)
		if err != nil {
			t.Fatalf("RawMessage: %v", err)
		}

		out[i] = ok
	}

	return out
}

func storedBodyBytes(t *testing.T, w *worker) int64 {
	t.Helper()

	stats, err := w.cache.Stats(context.Background())
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	return stats.BodyBytes
}

// TestBodyCapHoldsAcrossOpens proves body_disk_mb evicts the oldest bodies as
// messages are opened, never the one being opened, and no header.
func TestBodyCapHoldsAcrossOpens(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := limitFixture(t, h, 1, 2, 3, 4)

	openBody(t, w, ids[0])
	w.cfg.BodyDiskBytes = storedBodyBytes(t, w) * 5 / 2

	// Newest first, so each open past the cap is of the oldest message held.
	for _, id := range ids[1:] {
		openBody(t, w, id)

		if got := storedBodyBytes(t, w); got > w.cfg.BodyDiskBytes {
			t.Fatalf("stored %d bytes, cap %d", got, w.cfg.BodyDiskBytes)
		}
	}

	if got := heldBodies(t, w, ids); !got[0] || got[2] || !got[3] {
		t.Errorf("bodies held = %v, want the newest and the one just opened", got)
	}

	if n := len(h.cacheMessages("INBOX")); n != len(ids) {
		t.Errorf("cached headers = %d, want %d", n, len(ids))
	}
}

// TestPrefetchDoesNotRefetchWhatTheCapEvicted proves a full cache does not fetch
// the same older mail again on every list load.
func TestPrefetchDoesNotRefetchWhatTheCapEvicted(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := limitFixture(t, h, 1, 2, 3, 4, 5)

	openBody(t, w, ids[0])
	w.cfg.BodyDiskBytes = storedBodyBytes(t, w) * 5 / 2

	h.mail.ResetCommands()
	prefetchAll(w, ids)

	// ids[1] fits, ids[2] overflows and is evicted; nothing older is fetched.
	if n := countFetchCommands(h.mail.Commands()); n != 2 {
		t.Errorf("FETCH commands = %d, want 2", n)
	}

	h.mail.ResetCommands()
	prefetchAll(w, ids)

	if n := countFetchCommands(h.mail.Commands()); n != 0 {
		t.Errorf("FETCH commands on the next load = %d, want 0", n)
	}

	if got := heldBodies(t, w, ids); !got[0] || !got[1] || got[2] {
		t.Errorf("bodies held = %v, want the two newest", got)
	}
}

// TestBodyDaysBoundsPrefetchButNotOpening proves mail older than body_days is
// never prefetched, still opens from the server, and is dropped by the next trim.
func TestBodyDaysBoundsPrefetchButNotOpening(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := limitFixture(t, h, 89, 91)
	w.cfg.BodyDays = 90

	h.mail.ResetCommands()
	prefetchAll(w, ids)

	if n := countFetchCommands(h.mail.Commands()); n != 1 {
		t.Errorf("FETCH commands = %d, want only the message within body_days", n)
	}

	openBody(t, w, ids[1])

	if got := heldBodies(t, w, ids); !got[0] || got[1] {
		t.Errorf("bodies held = %v, want only the message within body_days", got)
	}
}

// TestOpeningAnOldMessageKeepsRecentBodies proves mail older than body_days
// does not take room under the cap from mail within it.
func TestOpeningAnOldMessageKeepsRecentBodies(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := limitFixture(t, h, 1, 2, 200)
	w.cfg.BodyDays = 90

	openBody(t, w, ids[0])
	w.cfg.BodyDiskBytes = storedBodyBytes(t, w) * 5 / 2
	openBody(t, w, ids[1])
	openBody(t, w, ids[2])

	if got := heldBodies(t, w, ids); !got[0] || !got[1] || got[2] {
		t.Errorf("bodies held = %v, want the two within body_days", got)
	}
}

// TestBodyCapHoldsAfterDraftRead proves reopening a draft, which caches its
// body, is held to the cap too.
func TestBodyCapHoldsAfterDraftRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w, ids := limitFixture(t, h, 1, 2)

	prefetchAll(w, ids)
	w.cfg.BodyDiskBytes = 1
	w.holdBodyCapAfter(NewDraftReadJob(ids[0], ""))

	if got := heldBodies(t, w, ids); got[0] || got[1] {
		t.Errorf("bodies held = %v, want none under a 1-byte cap", got)
	}
}

// TestSyncPassTrimsBodies proves the running worker applies the limits on its
// own, without another body being written.
func TestSyncPassTrimsBodies(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mgr.cfg.BodyDays = 90
	h.mail.SeedFolder("INBOX")

	raw := rawMessage("<aged@test>", "Aged", "", "")
	if _, err := openSession(t, h).Append(t.Context(), "INBOX", raw, nil, h.clock.Now().AddDate(-1, 0, 0)); err != nil {
		t.Fatalf("Append: %v", err)
	}

	h.start()

	h.settle()

	// Cached before it aged out: opening it now would not store it.
	c, err := store.OpenCache(context.Background(), store.NewPaths(h.root), h.key.Hash(), nil, h.clock.Now())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	if err := c.PutRawMessage(context.Background(), h.cacheMessages("INBOX")[0].ID, raw); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	if err := c.Close(); err != nil {
		t.Fatalf("Close cache: %v", err)
	}

	if state := h.cacheMessages("INBOX")[0].BodyState; state != store.BodyStateFull {
		t.Fatalf("body_state before the next pass = %q, want full", state)
	}

	h.advance(pollInterval + time.Second)

	if state := h.cacheMessages("INBOX")[0].BodyState; state != store.BodyStateNone {
		t.Errorf("body_state after the next pass = %q, want none", state)
	}
}
