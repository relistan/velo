package worker

import (
	"context"
	"strings"
	"sync"
	"testing"

	"velo/internal/store"

	"velo/internal/imapc"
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

// TestPrefetchQueueDefaultBoundIsFirstPage proves the default prefetch queue
// holds at most one page (25 messages) of work (velo-39k).
func TestPrefetchQueueDefaultBoundIsFirstPage(t *testing.T) {
	t.Parallel()

	q := newPrefetchQueue(0)
	if q.limit != 25 {
		t.Fatalf("default queue limit = %d, want the 25-message first page", q.limit)
	}

	ids := make([]int64, 0, 40)
	for id := int64(1); id <= 40; id++ {
		ids = append(ids, id)
	}

	q.replace(ids, nil)

	if q.len() != 25 {
		t.Fatalf("queued %d ids, want the 25-message bound", q.len())
	}

	if id, _ := q.next(); id != 1 {
		t.Fatalf("first queued id = %d, want 1 (newest first)", id)
	}
}

// TestPrefetchQueuePromoteMovesIDToFront proves opening a message whose body is
// still queued promotes it ahead of older queued prefetches (velo-39k).
func TestPrefetchQueuePromoteMovesIDToFront(t *testing.T) {
	t.Parallel()

	q := newPrefetchQueue(10)
	q.replace([]int64{10, 20, 30, 40}, nil)

	q.promote(30)
	q.promote(999) // not queued: no-op

	var got []int64
	for {
		id, ok := q.next()
		if !ok {
			break
		}

		got = append(got, id)
	}

	want := []int64{30, 10, 20, 40}
	if len(got) != len(want) {
		t.Fatalf("promoted queue drained %v, want %v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("promoted queue drained %v, want %v", got, want)
		}
	}
}

// TestPrefetchFetchesUncachedAndSkipsCached proves the queue fetches only
// messages without a stored body and leaves an already-cached body untouched
// (velo-39k). The cache holds both a full and a reduced text body.
func TestPrefetchFetchesUncachedAndSkipsCached(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	for i := 0; i < 4; i++ {
		h.mail.Append("INBOX", rawMessage("<skip"+string(rune('1'+i))+"@test>", "Skip", "", ""))
	}

	w := mustWorker(t, h)
	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	byUID := map[uint32]store.CachedMessage{}
	for _, m := range h.cacheMessages("INBOX") {
		byUID[m.UID] = m
	}

	fullCached := byUID[2]
	textCached := byUID[3]

	if err := w.cache.PutRawMessage(context.Background(), fullCached.ID, []byte("Subject: Existing\r\n\r\ncached raw")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	if err := w.cache.PutTextBody(context.Background(), textCached.ID, []byte("Subject: Existing\r\n\r\ncached text")); err != nil {
		t.Fatalf("PutTextBody: %v", err)
	}

	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(prefetchMaxPending)
	h.mail.ResetCommands()
	w.queuePrefetch([]int64{byUID[1].ID, fullCached.ID, textCached.ID, byUID[4].ID})

	if w.prefetch.len() != 2 {
		t.Fatalf("queued %d uncached ids, want 2", w.prefetch.len())
	}

	for w.runNextPrefetch() {
	}

	if n := countFetchCommands(h.mail.Commands()); n != 2 {
		t.Errorf("FETCH commands = %d, want 2 (the two uncached rows)", n)
	}

	after := map[uint32]store.CachedMessage{}
	for _, m := range h.cacheMessages("INBOX") {
		after[m.UID] = m
	}

	for _, uid := range []uint32{1, 4} {
		if after[uid].BodyState != store.BodyStateFull {
			t.Errorf("uncached UID %d body_state = %q, want full", uid, after[uid].BodyState)
		}
	}

	if after[2].BodyState != store.BodyStateFull {
		t.Errorf("cached full UID 2 body_state = %q, want full", after[2].BodyState)
	}

	if after[3].BodyState != store.BodyStateText {
		t.Errorf("cached text UID 3 body_state = %q, want text", after[3].BodyState)
	}

	h.readCache(func(c *store.Cache) {
		raw, ok, err := c.RawMessage(context.Background(), fullCached.ID)
		if err != nil || !ok || string(raw) != "Subject: Existing\r\n\r\ncached raw" {
			t.Errorf("cached full body was refetched: raw=%q ok=%v err=%v", raw, ok, err)
		}
	})
}

// TestFetchBodyPromotesQueuedPrefetch proves an on-open body fetch of a
// message whose body is sitting in the prefetch queue promotes it to the front,
// and the later prefetch drain skips it because the open stored it (velo-39k).
func TestFetchBodyPromotesQueuedPrefetch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	for i := 0; i < 3; i++ {
		h.mail.Append("INBOX", rawMessage("<prom"+string(rune('1'+i))+"@test>", "Promote", "", ""))
	}

	w := mustWorker(t, h)
	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	byUID := map[uint32]store.CachedMessage{}
	for _, m := range h.cacheMessages("INBOX") {
		byUID[m.UID] = m
	}

	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(prefetchMaxPending)
	w.queuePrefetch([]int64{byUID[1].ID, byUID[2].ID, byUID[3].ID})

	if w.prefetch.pending[0] != byUID[1].ID {
		t.Fatalf("initial front = %d, want UID 1 (%d)", w.prefetch.pending[0], byUID[1].ID)
	}

	h.mail.ResetCommands()

	res := w.executeJob(context.Background(), NewFetchBodyJob(byUID[3].ID))
	if res.Err != nil {
		t.Fatalf("on-open fetch body: %v", res.Err)
	}

	if len(w.prefetch.pending) == 0 || w.prefetch.pending[0] != byUID[3].ID {
		t.Fatalf("pending after open = %v, want UID 3 (%d) promoted to front", w.prefetch.pending, byUID[3].ID)
	}

	for w.runNextPrefetch() {
	}

	// One body FETCH for the open plus one each for the two still-uncached
	// prefetches; the promoted UID 3 is cached and not fetched again.
	if n := countFetchCommands(h.mail.Commands()); n != 3 {
		t.Errorf("FETCH commands = %d, want 3 (open + two remaining prefetches)", n)
	}

	for _, m := range h.cacheMessages("INBOX") {
		if m.BodyState != store.BodyStateFull {
			t.Errorf("UID %d body_state = %q, want full", m.UID, m.BodyState)
		}
	}
}

// boundaryHookSession intercepts a background sync's SEARCH and SELECT so a
// test can queue a user job while one command is in flight and observe the cache
// before the next command is issued.
type boundaryHookSession struct {
	imapc.Session

	onSearch func(context.Context)
	onSelect func(context.Context)
}

func (s *boundaryHookSession) Search(ctx context.Context, criteria *imapc.SearchCriteria) (imapc.UIDSet, error) {
	if s.onSearch != nil {
		s.onSearch(ctx)
	}

	return s.Session.Search(ctx, criteria)
}

func (s *boundaryHookSession) Select(ctx context.Context, name string, opts *imapc.SelectOptions) (imapc.SelectData, error) {
	if s.onSelect != nil {
		s.onSelect(ctx)
	}

	return s.Session.Select(ctx, name, opts)
}

// TestSyncCommandBoundaryDrainsUserWork proves a user job queued while a
// background sync command is in flight preempts the pass at the next IMAP
// command boundary: the on-open body fetch or visible-page prefetch runs and
// stores the body before the sync issues its next SELECT (velo-39k). It drives
// the real syncPassWith + drainJobsDuringSync checkpoint pair.
func TestSyncCommandBoundaryDrainsUserWork(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		job  func(messageID int64) *Job
	}{
		{"on-open body fetch", func(id int64) *Job { return NewFetchBodyJob(id) }},
		{"visible-page prefetch", func(id int64) *Job { return NewPrefetchJob([]int64{id}) }},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.mail.SeedFolder("INBOX")
			h.mail.Append("INBOX", rawMessage("<boundary@test>", "Boundary", "", ""))

			w := mustWorker(t, h)

			// First pass caches the header without a body.
			if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
				t.Fatalf("initial syncPass: %v", err)
			}

			msgs := h.cacheMessages("INBOX")
			if len(msgs) != 1 {
				t.Fatalf("cached %d messages, want 1", len(msgs))
			}

			msgID := msgs[0].ID
			w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

			// New mail makes the second pass resync INBOX (SEARCH, SELECT); a folder
			// whose STATUS had not moved would be skipped and issue neither.
			h.mail.Append("INBOX", rawMessage("<boundary2@test>", "Boundary two", "", ""))

			var (
				searchSeen  bool
				selectCheck bool
				bodyAtBound bool
			)

			sess := &boundaryHookSession{Session: openSession(t, h)}
			sess.onSearch = func(context.Context) {
				if searchSeen {
					return
				}

				searchSeen = true

				// The user acts while the background sequence is in flight.
				if w.enqueue(context.Background(), tc.job(msgID)) != nil {
					t.Error("enqueue during sync failed")
				}
			}
			sess.onSelect = func(context.Context) {
				if !searchSeen || selectCheck {
					return
				}

				selectCheck = true

				h.readCache(func(c *store.Cache) {
					_, ok, err := c.RawMessage(context.Background(), msgID)
					if err != nil {
						t.Errorf("RawMessage: %v", err)
					}

					bodyAtBound = ok
				})
			}

			if err := w.syncPassWith(t.Context(), sess, w.drainJobsDuringSync); err != nil {
				t.Fatalf("second syncPassWith: %v", err)
			}

			if !searchSeen || !selectCheck {
				t.Fatalf("hooks search=%v select=%v, want both commands observed", searchSeen, selectCheck)
			}

			if !bodyAtBound {
				t.Fatal("pending user work did not run before the sync's next command")
			}
		})
	}
}

// syncBoundarySession intercepts each sync command so a test can enqueue user
// work while a command is in flight and observe the cache before the next one.
type syncBoundarySession struct {
	imapc.Session

	onList   func(context.Context)
	onStatus func(context.Context)
	onSelect func(context.Context, string)
	onFetch  func(context.Context)
	onSearch func(context.Context)
}

func (s *syncBoundarySession) List(ctx context.Context, opts *imapc.ListOptions) ([]imapc.Folder, error) {
	if s.onList != nil {
		s.onList(ctx)
	}

	return s.Session.List(ctx, opts)
}

func (s *syncBoundarySession) Status(ctx context.Context, name string) (imapc.StatusData, error) {
	if s.onStatus != nil {
		s.onStatus(ctx)
	}

	return s.Session.Status(ctx, name)
}

func (s *syncBoundarySession) Select(ctx context.Context, name string, opts *imapc.SelectOptions) (imapc.SelectData, error) {
	if s.onSelect != nil {
		s.onSelect(ctx, name)
	}

	return s.Session.Select(ctx, name, opts)
}

func (s *syncBoundarySession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	if s.onFetch != nil {
		s.onFetch(ctx)
	}

	return s.Session.Fetch(ctx, uids, opts)
}

func (s *syncBoundarySession) Search(ctx context.Context, criteria *imapc.SearchCriteria) (imapc.UIDSet, error) {
	if s.onSearch != nil {
		s.onSearch(ctx)
	}

	return s.Session.Search(ctx, criteria)
}

// TestSyncYieldsAtEachCommandBoundary proves every sync-path IMAP command is a
// safe preemption point: a user body job queued before a command is drained by
// the yieldSync call immediately preceding that command. Deleting any yieldSync
// makes the matching subtest fail (velo-39k).
func TestSyncYieldsAtEachCommandBoundary(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		run  func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage)
	}{
		{
			name: "list",
			run: func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage) {
				enqueueBody(w, msg.ID)
				hooked := &syncBoundarySession{Session: sess, onList: func(context.Context) {
					assertBodyCached(t, h, msg.ID, "list")
				}}
				if err := w.syncFolders(t.Context(), hooked); err != nil {
					t.Fatalf("syncFolders: %v", err)
				}
			},
		},
		{
			name: "status",
			run: func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage) {
				var once sync.Once
				hooked := &syncBoundarySession{Session: sess, onList: func(context.Context) {
					once.Do(func() { enqueueBody(w, msg.ID) })
				}}
				hooked.onStatus = func(context.Context) { assertBodyCached(t, h, msg.ID, "status") }
				if err := w.syncFolders(t.Context(), hooked); err != nil {
					t.Fatalf("syncFolders: %v", err)
				}
			},
		},
		{
			name: "select",
			run: func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage) {
				enqueueBody(w, msg.ID)
				hooked := &syncBoundarySession{Session: sess, onSelect: func(context.Context, string) {
					assertBodyCached(t, h, msg.ID, "select")
				}}
				if err := w.ingestNew(t.Context(), hooked, mustFolder(h, "INBOX"), newStoreIndex(t.Context(), w.cache), w.cfg.Clock.Now(), nil); err != nil {
					t.Fatalf("ingestNew: %v", err)
				}
			},
		},
		{
			name: "fetch",
			run: func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage) {
				enqueueBody(w, msg.ID)
				hooked := &syncBoundarySession{Session: sess, onFetch: func(context.Context) {
					assertBodyCached(t, h, msg.ID, "fetch")
				}}
				if _, err := w.fetchAndIngest(t.Context(), hooked, mustFolder(h, "INBOX"), newStoreIndex(t.Context(), w.cache), 1, 1, w.cfg.Clock.Now()); err != nil {
					t.Fatalf("fetchAndIngest: %v", err)
				}
			},
		},
		{
			name: "resync-flags-fetch",
			run: func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage) {
				var once sync.Once
				hooked := &syncBoundarySession{Session: sess, onSelect: func(context.Context, string) {
					once.Do(func() { enqueueBody(w, msg.ID) })
				}}
				hooked.onFetch = func(context.Context) { assertBodyCached(t, h, msg.ID, "resync fetch") }
				if err := w.resyncFolder(t.Context(), hooked, mustFolder(h, "INBOX"), 0); err != nil {
					t.Fatalf("resyncFolder: %v", err)
				}
			},
		},
		{
			name: "resync-expunge-search",
			run: func(t *testing.T, h *harness, w *worker, sess imapc.Session, msg store.CachedMessage) {
				var once sync.Once
				hooked := &syncBoundarySession{Session: sess, onFetch: func(context.Context) {
					once.Do(func() { enqueueBody(w, msg.ID) })
				}}
				hooked.onSearch = func(context.Context) { assertBodyCached(t, h, msg.ID, "resync search") }
				if err := w.resyncFolder(t.Context(), hooked, mustFolder(h, "INBOX"), 0); err != nil {
					t.Fatalf("resyncFolder: %v", err)
				}
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.mail.SeedFolder("INBOX")
			h.mail.Append("INBOX", rawMessage("<yield-"+tc.name+"@test>", "Yield", "", ""))

			w := mustWorker(t, h)
			if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
				t.Fatalf("initial syncPass: %v", err)
			}
			w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
			msg := h.cacheMessages("INBOX")[0]
			w.syncCheckpoint = w.drainJobsDuringSync

			tc.run(t, h, w, openSession(t, h), msg)
		})
	}
}

func mustFolder(h *harness, name string) store.CachedFolder {
	f, ok := folderByName(h.cacheFolders(), name)
	if !ok {
		h.t.Fatalf("folder %q not cached", name)
	}

	return f
}

func enqueueBody(w *worker, messageID int64) {
	if w.enqueue(context.Background(), NewFetchBodyJob(messageID)) != nil {
		panic("enqueue during sync failed")
	}
}

func assertBodyCached(t *testing.T, h *harness, messageID int64, boundary string) {
	t.Helper()

	var ok bool
	h.readCache(func(c *store.Cache) {
		_, ok, _ = c.RawMessage(context.Background(), messageID)
	})
	if !ok {
		t.Fatalf("body was not cached before the %s command", boundary)
	}
}

// prefetchPollOpener wraps the fake server so a test can advance the fake clock
// mid-prefetch, making the next poll due while more prefetch items remain queued.
type prefetchPollOpener struct {
	inner   imapc.Opener
	onFirst func()

	mu    sync.Mutex
	calls int
}

func (o *prefetchPollOpener) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	sess, err := o.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &prefetchPollSession{Session: sess, opener: o}, nil
}

type prefetchPollSession struct {
	imapc.Session
	opener *prefetchPollOpener
}

func (s *prefetchPollSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	msgs, err := s.Session.Fetch(ctx, uids, opts)
	if err != nil || opts == nil || !opts.Body {
		return msgs, err
	}

	s.opener.mu.Lock()
	s.opener.calls++
	first := s.opener.calls == 1
	s.opener.mu.Unlock()

	if first && s.opener.onFirst != nil {
		s.opener.onFirst()
	}

	return msgs, err
}

// TestPrefetchRunsAheadOfDueSyncInLoop proves the worker loop drains queued
// visible-page prefetches before starting a due background sync pass (velo-39k).
// The fake clock advances during the first body fetch, so the poll is due while
// the second queued prefetch is still pending: the loop must fetch it before the
// sync's LIST.
func TestPrefetchRunsAheadOfDueSyncInLoop(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<ahead1@test>", "Ahead one", "", ""))
	h.mail.Append("INBOX", rawMessage("<ahead2@test>", "Ahead two", "", ""))

	h.mgr.cfg.Opener = &prefetchPollOpener{
		inner:   h.mail,
		onFirst: func() { h.clock.Advance(pollInterval) },
	}

	h.start()
	if got := h.nextSync(); got.err != nil {
		t.Fatalf("initial sync error = %v", got.err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d messages, want 2", len(msgs))
	}

	h.mail.ResetCommands()

	// Queue two ids. Advancing the clock during the first body fetch makes the
	// poll due with the second still queued.
	if err := h.mgr.Enqueue(context.Background(), h.userID, NewPrefetchJob([]int64{msgs[0].ID, msgs[1].ID}), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	}); err != nil {
		t.Fatalf("Enqueue(prefetch): %v", err)
	}

	if got := h.nextSync(); got.err != nil {
		t.Fatalf("poll sync error = %v", got.err)
	}

	for _, m := range msgs {
		h.readCache(func(c *store.Cache) {
			raw, ok, err := c.RawMessage(context.Background(), m.ID)
			if err != nil || !ok || len(raw) == 0 {
				t.Errorf("body for %d not cached: ok=%v err=%v", m.ID, ok, err)
			}
		})
	}

	commands := h.mail.Commands()

	fetchAt := firstCommandIndex(commands, "FETCH ")
	listAt := firstCommandIndex(commands, "LIST")
	if fetchAt < 0 || listAt < 0 {
		t.Fatalf("commands = %v, want both body FETCHes and the sync LIST", commands)
	}

	if fetchAt > listAt {
		t.Errorf("body FETCH at %d came after sync LIST at %d: commands = %v", fetchAt, listAt, commands)
	}

	fetches := 0
	for _, c := range commands[:listAt] {
		if strings.HasPrefix(c, "FETCH ") {
			fetches++
		}
	}

	if fetches != 2 {
		t.Errorf("body FETCH commands before the LIST = %d, want 2 (all: %v)", fetches, commands)
	}
}

// TestDrainJobsDuringSyncRunsUserOpenBeforePrefetch proves a queued on-open
// fetch job is served before pending prefetch work at the sync checkpoint, and
// that opening the message skips its now-cached place in the prefetch queue
// (velo-39k).
func TestDrainJobsDuringSyncRunsUserOpenBeforePrefetch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<open1@test>", "One", "", ""))
	h.mail.Append("INBOX", rawMessage("<open2@test>", "Two", "", ""))

	w := mustWorker(t, h)
	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	byUID := map[uint32]store.CachedMessage{}
	for _, m := range h.cacheMessages("INBOX") {
		byUID[m.UID] = m
	}

	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(prefetchMaxPending)
	h.mail.ResetCommands()

	w.queuePrefetch([]int64{byUID[1].ID, byUID[2].ID})

	if w.enqueue(context.Background(), NewFetchBodyJob(byUID[2].ID)) != nil {
		t.Fatal("enqueue during sync failed")
	}

	w.drainJobsDuringSync()

	var fetches []string

	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, "FETCH ") {
			fetches = append(fetches, c)
		}
	}

	// The on-open job runs first (FETCH 2); UID 2 is then cached, so the
	// prefetch queue skips it and fetches the remaining UID 1.
	want := []string{"FETCH 2", "FETCH 1"}
	if len(fetches) != len(want) {
		t.Fatalf("FETCH commands = %v, want %v", fetches, want)
	}

	for i := range want {
		if fetches[i] != want[i] {
			t.Errorf("FETCH[%d] = %q, want %q (all: %v)", i, fetches[i], want[i], fetches)
		}
	}

	for _, m := range h.cacheMessages("INBOX") {
		if m.BodyState != store.BodyStateFull {
			t.Errorf("UID %d body_state = %q, want full", m.UID, m.BodyState)
		}
	}
}

// TestPrefetchTransportFailureCancelsRestOfQueue proves a transport failure
// while prefetching drops the rest of the visible page's queue instead of
// attempting every remaining message against a broken lane (velo-39k).
func TestPrefetchTransportFailureCancelsRestOfQueue(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<fail1@test>", "Fail one", "", ""))
	h.mail.Append("INBOX", rawMessage("<fail2@test>", "Fail two", "", ""))

	w := mustWorker(t, h)
	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	byUID := map[uint32]store.CachedMessage{}
	for _, m := range h.cacheMessages("INBOX") {
		byUID[m.UID] = m
	}

	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.prefetch = newPrefetchQueue(prefetchMaxPending)
	h.mail.ResetCommands()
	w.queuePrefetch([]int64{byUID[1].ID, byUID[2].ID})

	// The first foreground SELECT disconnects; the rest of the page must be
	// dropped rather than attempted against the failed lane.
	h.mail.ScriptDisconnect()

	if !w.runNextPrefetch() {
		t.Fatal("first prefetch reported no work, want the failed attempt")
	}

	if w.prefetch.len() != 0 {
		t.Fatalf("pending after transport failure = %d, want 0 (queue cancelled)", w.prefetch.len())
	}

	if again := w.runNextPrefetch(); again {
		t.Fatal("runNextPrefetch did work after the queue was cancelled")
	}

	if n := countFetchCommands(h.mail.Commands()); n != 0 {
		t.Errorf("FETCH commands = %d, want 0 (failed before the FETCH)", n)
	}

	selects := 0
	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, "SELECT ") {
			selects++
		}
	}

	if selects != 1 {
		t.Errorf("SELECT commands = %d, want 1 (only the failed attempt)", selects)
	}

	for _, m := range h.cacheMessages("INBOX") {
		if m.BodyState != store.BodyStateNone {
			t.Errorf("UID %d body_state = %q, want none", m.UID, m.BodyState)
		}
	}
}

// firstCommandIndex returns the index of the first command with prefix, or -1.
func firstCommandIndex(commands []string, prefix string) int {
	for i, c := range commands {
		if strings.HasPrefix(c, prefix) {
			return i
		}
	}

	return -1
}
