package worker

import (
	"context"
	"testing"
	"time"

	"velo/internal/store"
	"velo/internal/thread"
	"velo/internal/thread/threadtest"
)

// storeBackend runs the threading corpus against the real cache-backed index and
// ingest primitive, which is the load-bearing check that 010's grouping,
// first-wins and merge semantics survive persistence (plan 2.7).
type storeBackend struct {
	t      *testing.T
	cache  *store.Cache
	ctx    context.Context
	folder store.CachedFolder
	idx    *storeIndex
	next   uint32
}

// newStoreBackend builds a fresh cache with one Inbox and returns a corpus
// backend over it.
func newStoreBackend(t *testing.T) threadtest.Backend {
	t.Helper()

	c := openTestCacheForWorker(t)

	role := store.RoleInbox
	folderID, err := c.SaveFolder(context.Background(), store.CachedFolder{Name: "Inbox", Role: &role})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	ctx := context.Background()

	return &storeBackend{
		t:      t,
		cache:  c,
		ctx:    ctx,
		folder: store.CachedFolder{ID: folderID, Name: "Inbox", Role: &role},
		idx:    newStoreIndex(ctx, c),
		next:   1,
	}
}

// Assign runs thread.Assign against the store index and commits the result.
func (b *storeBackend) Assign(h thread.Header, now time.Time) (thread.Assignment, int64) {
	b.t.Helper()

	a := thread.Assign(h, b.idx, now)
	if err := b.idx.Err(); err != nil {
		b.t.Fatalf("index error: %v", err)
	}

	m := store.CachedMessage{
		FolderID:     b.folder.ID,
		UID:          b.next,
		MessageID:    thread.MessageID(h),
		InReplyTo:    joinRefs(h.InReplyTo),
		Refs:         joinRefs(a.Refs),
		InternalDate: h.Date,
		Date:         h.Date,
		Subject:      h.Subject,
		FromAddr:     h.From,
		BodyState:    "none",
	}

	for _, to := range h.To {
		m.To = append(m.To, store.Address{Addr: to})
	}

	for _, cc := range h.Cc {
		m.Cc = append(m.Cc, store.Address{Addr: cc})
	}

	b.next++

	in := store.IngestMessage{
		Message: m,
		Thread:  fromThread(a.Thread),
		New:     a.IsNew,
		Merge:   a.Merge,
		Refs:    a.Refs,
		From:    []store.Address{{Addr: h.From}},
		To:      m.To,
		Cc:      m.Cc,
		Now:     now,
	}

	_, _, err := b.cache.IngestMessage(b.ctx, in)
	if err != nil {
		b.t.Fatalf("IngestMessage: %v", err)
	}

	return a, threadIDOrZero(a)
}

// Ref resolves a Message-ID to its thread id after the batch.
func (b *storeBackend) Ref(id string) (int64, bool) {
	b.t.Helper()

	t, ok, err := b.cache.ThreadByRef(b.ctx, id)
	if err != nil {
		b.t.Fatalf("ThreadByRef: %v", err)
	}

	return t.ID, ok
}

// LiveThreads returns the number of live thread rows.
func (b *storeBackend) LiveThreads() int {
	b.t.Helper()

	n, err := b.cache.ThreadCount(b.ctx)
	if err != nil {
		b.t.Fatalf("ThreadCount: %v", err)
	}

	return n
}

// joinRefs joins header id lists for the refs column.
func joinRefs(ids []string) string {
	if len(ids) == 0 {
		return ""
	}

	out := ids[0]
	for _, id := range ids[1:] {
		out += " " + id
	}

	return out
}

// threadIDOrZero returns the joined thread id for a corpus caller that ignores
// it.
func threadIDOrZero(a thread.Assignment) int64 {
	if a.IsNew {
		return 0
	}

	return a.Thread.ID
}

// The store-backed corpus re-run (plan 2.7) exercises every corpus case except
// the two largest generated chains (150 and 201 messages). At one real SQLite
// transaction per message those two spend over a second under -race, breaching
// the unit tier's 1s per-test failure threshold (TESTING §7), and they prove
// nothing the 100/101 cap-boundary chains and duplicate-at-cap cases do not.
// The thread package's in-memory corpus runs all 71 cases, so nothing leaves the
// main suite. The kept cases are spread over shards (numbered top-level tests)
// so no single test aggregates past the limit either.

// maxStoredChain is the largest generated chain the store run keeps (the 101
// cap-boundary chain); 150 and 201 are in-memory only (see above).
const maxStoredChain = thread.MaxMessages + 1

// storeCorpusCases returns the cases the store-backed run exercises.
func storeCorpusCases(t *testing.T) []threadtest.CorpusCase {
	t.Helper()

	cases, err := threadtest.LoadCorpus(threadtest.CorpusPath())
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	out := make([]threadtest.CorpusCase, 0, len(cases))
	for _, c := range cases {
		if c.Chain != nil && c.Chain.Count > maxStoredChain {
			continue
		}

		out = append(out, c)
	}

	return out
}

// corpusSize is the number of messages a case assigns (its explicit messages,
// generated chain and post-chain messages).
func corpusSize(c threadtest.CorpusCase) int {
	n := len(c.Messages) + len(c.PostMessages)
	if c.Chain != nil {
		n += c.Chain.Count
	}

	return n
}

// Each cap-boundary case runs in its own top-level test so its ~0.6s cost under
// -race stays isolated; the remaining (small) cases share numbered shards that
// run sequentially. No single test aggregates past the unit tier's 1s per-test
// limit (TESTING §7).

func TestCorpusStore_chain_50(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "chain-50")
}

func TestCorpusStore_chain_99(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "chain-99")
}

func TestCorpusStore_chain_100(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "chain-100")
}

func TestCorpusStore_chain_101(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "chain-101")
}

func TestCorpusStore_subject_change_at_99(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "subject_change_at-99")
}

func TestCorpusStore_duplicate_root_copy_at_cap(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "duplicate_root_copy_at_cap")
}

func TestCorpusStore_duplicate_midthread_copy_at_cap(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	threadtest.RunCorpusCase(t, newStoreBackend, "duplicate_midthread_copy_at_cap")
}

const storeSmallShards = 8

// storeSmallCorpusCases returns the cases small enough to share a shard (below
// the heavy ones run individually).
func storeSmallCorpusCases(t *testing.T) []threadtest.CorpusCase {
	t.Helper()

	var out []threadtest.CorpusCase
	for _, c := range storeCorpusCases(t) {
		if corpusSize(c) >= 50 {
			continue
		}

		out = append(out, c)
	}

	return out
}

// runStoreSmallShard runs the small cases assigned to one shard of shards.
func runStoreSmallShard(t *testing.T, shard, shards int) {
	t.Helper()

	cases := storeSmallCorpusCases(t)

	loads := make([]int, shards)
	assign := make(map[string]int, len(cases))

	for _, c := range cases {
		least := 0
		for i := 1; i < shards; i++ {
			if loads[i] < loads[least] {
				least = i
			}
		}

		assign[c.Name] = least
		loads[least] += corpusSize(c)
	}

	for _, c := range cases {
		if assign[c.Name] != shard {
			continue
		}

		t.Run(c.Name, func(t *testing.T) {
			threadtest.RunCorpusCase(t, newStoreBackend, c.Name)
		})
	}
}

func TestCorpusStoreSmallShard0(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 0, storeSmallShards)
}

func TestCorpusStoreSmallShard1(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 1, storeSmallShards)
}

func TestCorpusStoreSmallShard2(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 2, storeSmallShards)
}

func TestCorpusStoreSmallShard3(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 3, storeSmallShards)
}

func TestCorpusStoreSmallShard4(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 4, storeSmallShards)
}

func TestCorpusStoreSmallShard5(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 5, storeSmallShards)
}

func TestCorpusStoreSmallShard6(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 6, storeSmallShards)
}

func TestCorpusStoreSmallShard7(t *testing.T) { //nolint:paralleltest // sequential: concurrent SQLite writers push these ~0.6s cases over the 1s per-test limit
	runStoreSmallShard(t, 7, storeSmallShards)
}

// TestThreadIndexByRefErrors proves a cancelled context surfaces through the
// index rather than silently threading against a broken cache.
func TestThreadIndexByRefErrors(t *testing.T) {
	t.Parallel()

	c := openTestCacheForWorker(t)

	cancelled, cancel := context.WithCancel(context.Background())
	cancel()

	idx := newStoreIndex(cancelled, c)
	idx.ByRef("missing@test")

	if idx.Err() == nil {
		t.Fatal("cancelled context: index Err = nil, want the lookup error")
	}
}
