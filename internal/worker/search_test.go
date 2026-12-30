package worker

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/search"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// searchGate wraps the fake mail server to record what was fetched and to hold
// or fail the commands a search test needs to control.
type searchGate struct {
	imapc.Opener

	// entered receives one value as each held command reaches the server, and
	// release frees them all when closed.
	entered chan struct{}
	release chan struct{}

	holdSearch atomic.Bool
	holdBody   atomic.Bool
	failSearch atomic.Bool

	mu           sync.Mutex
	fetches      []imapc.FetchOptions
	refuseSelect string
}

func (g *searchGate) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	s, err := g.Opener.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &searchGateSession{Session: s, g: g}, nil
}

func (g *searchGate) hold(ctx context.Context) error {
	g.entered <- struct{}{}

	select {
	case <-g.release:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// bodyFetches counts the recorded fetches that asked for a whole message.
func (g *searchGate) bodyFetches() int {
	g.mu.Lock()
	defer g.mu.Unlock()

	n := 0

	for _, o := range g.fetches {
		if o.Body {
			n++
		}
	}

	return n
}

func (g *searchGate) resetFetches() {
	g.mu.Lock()
	defer g.mu.Unlock()

	g.fetches = nil
}

type searchGateSession struct {
	imapc.Session
	g *searchGate
}

func (s *searchGateSession) Select(
	ctx context.Context, name string, opts *imapc.SelectOptions,
) (imapc.SelectData, error) {
	s.g.mu.Lock()
	refuse := name == s.g.refuseSelect
	s.g.mu.Unlock()

	if refuse {
		return imapc.SelectData{}, imapc.ErrServerRefused
	}

	return s.Session.Select(ctx, name, opts)
}

func (s *searchGateSession) Search(ctx context.Context, c *imapc.SearchCriteria) (imapc.UIDSet, error) {
	if s.g.failSearch.Load() {
		return nil, errors.New("searchGate: transport failure")
	}

	if s.g.holdSearch.Load() {
		if err := s.g.hold(ctx); err != nil {
			return nil, err
		}
	}

	return s.Session.Search(ctx, c)
}

func (s *searchGateSession) Fetch(
	ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions,
) ([]imapc.Message, error) {
	if opts != nil {
		s.g.mu.Lock()
		s.g.fetches = append(s.g.fetches, *opts)
		s.g.mu.Unlock()

		if opts.Body && s.g.holdBody.Load() {
			if err := s.g.hold(ctx); err != nil {
				return nil, err
			}
		}
	}

	return s.Session.Fetch(ctx, uids, opts)
}

// searchFixture is a harness whose worker dials through a searchGate and
// publishes to a recorder. Seed the mailbox, then call start.
type searchFixture struct {
	*harness
	gate *searchGate
	pub  *fakePublisher
}

func newSearchFixture(t *testing.T) *searchFixture {
	t.Helper()

	h := newHarness(t)
	f := &searchFixture{
		harness: h,
		gate: &searchGate{
			Opener:  h.mail,
			entered: make(chan struct{}, 8),
			release: make(chan struct{}),
		},
		pub: &fakePublisher{},
	}
	h.mgr.cfg.Opener = f.gate
	h.mgr.cfg.Publisher = f.pub
	h.mail.SeedFolder("INBOX")

	return f
}

func (f *searchFixture) search(query string) (JobResult, error) {
	return f.mgr.Submit(context.Background(), f.userID, NewSearchJob(query), nil)
}

func (f *searchFixture) mustSearch(query string) {
	f.t.Helper()

	res, err := f.search(query)
	if err != nil || res.Err != nil {
		f.t.Fatalf("search %q: %v / %v", query, err, res.Err)
	}
}

type searchReply struct {
	res JobResult
	err error
}

// goSearch runs a search from another goroutine.
func (f *searchFixture) goSearch(query string) <-chan searchReply {
	done := make(chan searchReply, 1)

	go func() {
		res, err := f.search(query)
		done <- searchReply{res, err}
	}()

	return done
}

func (f *searchFixture) awaitHeld() {
	f.t.Helper()

	testsupport.Await(f.t, f.gate.entered, testsupport.DefaultTimeout)
}

func (f *searchFixture) published() []events.SearchMore {
	f.t.Helper()

	var out []events.SearchMore

	for _, ev := range f.pub.byName(events.NameSearchMore) {
		more, ok := ev.Data.(events.SearchMore)
		if !ok {
			f.t.Fatalf("search_more payload = %T", ev.Data)
		}

		out = append(out, more)
	}

	return out
}

// forget drops the cached rows whose subject contains word, so the server's
// answer holds hits the cache has never seen.
func (f *searchFixture) forget(folder, word string) {
	f.t.Helper()

	msgs := f.cacheMessages(folder)

	f.readCache(func(c *store.Cache) {
		for _, m := range msgs {
			if !strings.Contains(m.Subject, word) {
				continue
			}

			if err := c.DeleteMessage(context.Background(), m.ID); err != nil {
				f.t.Fatalf("DeleteMessage: %v", err)
			}
		}
	})
}

// subjects lists what query shows: the local predicate, combined with the
// server's answer when one is held.
func (f *searchFixture) subjects(query string) []string {
	f.t.Helper()

	q := search.Parse(query, search.Options{Now: f.clock.Now()})

	clause := q.SQL()
	if hits, ok := f.mgr.SearchHits(f.userID, query); ok {
		clause = q.SQLWithHits(hits)
	}

	var out []string

	f.readCache(func(c *store.Cache) {
		page, err := c.ListThreads(context.Background(), store.View{
			Kind:          store.ViewSearch,
			Search:        &store.SearchPredicate{SQL: clause.SQL, Args: clause.Args},
			LiftJunkTrash: q.LiftsJunkTrash(),
		}, 1, 50)
		if err != nil {
			f.t.Fatalf("ListThreads: %v", err)
		}

		for _, row := range page.Items {
			out = append(out, row.Subject)
		}
	})

	slices.Sort(out)

	return out
}

// bodyWordMessage builds a message whose only mention of word is in its body.
func bodyWordMessage(messageID, subject, word string) []byte {
	return []byte("From: Ann Lee <ann@example.test>\r\n" +
		"To: Bob Stone <bob@example.test>\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Message-ID: " + messageID + "\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
		"The body mentions " + word + " once.\r\n")
}

func attachmentMessage(messageID, subject, word string) []byte {
	return []byte("From: Ann Lee <ann@example.test>\r\n" +
		"To: Bob Stone <bob@example.test>\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Message-ID: " + messageID + "\r\n" +
		"Content-Type: multipart/mixed; boundary=b\r\n\r\n" +
		"--b\r\nContent-Type: text/plain\r\n\r\nThe body mentions " + word + " once.\r\n" +
		"--b\r\nContent-Type: application/pdf\r\n" +
		"Content-Disposition: attachment; filename=report.pdf\r\n\r\ndata\r\n--b--\r\n")
}

// TestOpenMessageDuringSearch is velo-t16: opening a message must not wait for
// the server pass.
func TestOpenMessageDuringSearch(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", rawMessage("<a@test>", "Quokka report", "", ""))
	f.start()

	id := f.cacheMessages("INBOX")[0].ID

	f.gate.holdSearch.Store(true)
	searched := f.goSearch("quokka")
	f.awaitHeld()

	opened := make(chan searchReply, 1)

	go func() {
		res, err := f.mgr.Submit(context.Background(), f.userID, NewFetchBodyJob(id), nil)
		opened <- searchReply{res, err}
	}()

	reply := testsupport.Await(t, opened, testsupport.DefaultTimeout)
	if reply.err != nil || reply.res.Err != nil {
		t.Fatalf("open during search: %v / %v", reply.err, reply.res.Err)
	}

	select {
	case <-searched:
		t.Fatal("search finished while its SEARCH was held")
	default:
	}

	close(f.gate.release)
	testsupport.Await(t, searched, testsupport.DefaultTimeout)
}

// TestSearchPassDownloadsNoBodies proves a body-only word shows both a cached
// row and a hit the cache never saw, without fetching either body.
func TestSearchPassDownloadsNoBodies(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", bodyWordMessage("<c@test>", "Cached", "zebra"))
	f.mail.Append("INBOX", bodyWordMessage("<u@test>", "Unseen", "zebra"))
	f.start()
	f.forget("INBOX", "Unseen")
	f.gate.resetFetches()

	if got := f.subjects("zebra"); len(got) != 0 {
		t.Fatalf("local matches before the pass = %v, want none", got)
	}

	f.mustSearch("zebra")

	if n := f.gate.bodyFetches(); n != 0 {
		t.Errorf("body fetches = %d, want 0", n)
	}

	if got, want := f.subjects("zebra"), []string{"Cached", "Unseen"}; !slices.Equal(got, want) {
		t.Errorf("matches = %v, want %v", got, want)
	}

	want := []events.SearchMore{{Query: "zebra", Merged: true}}
	if got := f.published(); !slices.Equal(got, want) {
		t.Errorf("search_more = %+v, want %+v", got, want)
	}
}

// TestSearchPassRepeatedQueryIsNotMerged proves an unchanged answer ends the
// SPA's refetch loop.
func TestSearchPassRepeatedQueryIsNotMerged(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", bodyWordMessage("<a@test>", "One", "zebra"))
	f.start()

	typed := `"mentions zebra"`
	f.mustSearch(typed)
	f.mustSearch(typed)

	want := []events.SearchMore{{Query: typed, Merged: true}, {Query: typed, Merged: false}}
	if got := f.published(); !slices.Equal(got, want) {
		t.Errorf("search_more = %+v, want %+v", got, want)
	}
}

// TestSearchPassThreadsHitIntoExistingConversation proves an unseen hit joins
// its cached conversation.
func TestSearchPassThreadsHitIntoExistingConversation(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", rawMessage("<reply@test>", "Re: Budget", "<parent@test>", "<parent@test>"))
	f.mail.Append("INBOX", rawMessage("<parent@test>", "Budget", "", ""))
	f.start()

	f.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(f.harness, c, "INBOX"))
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if m.MessageID != "parent@test" {
				continue
			}

			if err := c.DeleteMessage(context.Background(), m.ID); err != nil {
				t.Fatalf("DeleteMessage: %v", err)
			}
		}
	})

	f.mustSearch("budget")

	msgs := f.cacheMessages("INBOX")
	if len(msgs) != 2 || msgs[0].ThreadID == nil || msgs[1].ThreadID == nil {
		t.Fatalf("messages = %+v, want two threaded rows", msgs)
	}

	if *msgs[0].ThreadID != *msgs[1].ThreadID {
		t.Errorf("threads = %d and %d, want one", *msgs[0].ThreadID, *msgs[1].ThreadID)
	}
}

// TestSearchPassFiltersHits proves the cache's own terms still apply to the
// server's answer, and that a negated word is answered by the server.
func TestSearchPassFiltersHits(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", attachmentMessage("<a@test>", "With", "zebra"))
	f.mail.Append("INBOX", bodyWordMessage("<b@test>", "Without", "zebra"))
	f.mail.Append("INBOX", bodyWordMessage("<c@test>", "Other", "wombat"))
	f.start()

	for _, tc := range []struct {
		query string
		want  []string
	}{
		{"has:attachment zebra", []string{"With"}},
		{"-zebra", []string{"Other"}},
	} {
		f.mustSearch(tc.query)

		if got := f.subjects(tc.query); !slices.Equal(got, tc.want) {
			t.Errorf("%q matched %v, want %v", tc.query, got, tc.want)
		}
	}
}

// TestSearchPassSkipsRefusedPlan proves a query with no sound server plan, or no
// text term, sends no SEARCH.
func TestSearchPassSkipsRefusedPlan(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", rawMessage("<s@test>", "Anything", "", ""))
	f.start()
	f.gate.failSearch.Store(true)

	f.mustSearch("has:attachment OR quokka")
	f.mustSearch("is:unread")

	if got := f.published(); len(got) != 0 {
		t.Errorf("search_more = %+v, want none", got)
	}
}

// TestSearchPassSkipsRefusedFolder proves one refused folder does not cost the
// rest of the scope.
func TestSearchPassSkipsRefusedFolder(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.SeedFolder("Archive", "\\Archive")
	f.mail.Append("INBOX", bodyWordMessage("<a@test>", "In inbox", "zebra"))
	f.mail.Append("Archive", bodyWordMessage("<b@test>", "In archive", "zebra"))
	f.start()

	f.gate.mu.Lock()
	f.gate.refuseSelect = "Archive"
	f.gate.mu.Unlock()

	f.mustSearch("zebra")

	if got, want := f.subjects("zebra"), []string{"In inbox"}; !slices.Equal(got, want) {
		t.Errorf("matches = %v, want %v", got, want)
	}

	if got := f.published(); len(got) != 1 {
		t.Errorf("search_more = %+v, want one", got)
	}
}

// TestSearchPassFailureKeepsPreviousSet proves a failed pass publishes nothing.
func TestSearchPassFailureKeepsPreviousSet(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", bodyWordMessage("<a@test>", "One", "zebra"))
	f.start()
	f.mustSearch("zebra")

	before, _ := f.mgr.SearchHits(f.userID, "zebra")

	f.gate.failSearch.Store(true)

	res, err := f.search("zebra")
	if err != nil || !errors.Is(res.Err, ErrMailServer) {
		t.Fatalf("search = %v / %v, want ErrMailServer", err, res.Err)
	}

	after, ok := f.mgr.SearchHits(f.userID, "zebra")
	if !ok || !slices.Equal(before, after) {
		t.Errorf("held set = %v/%v, want %v", after, ok, before)
	}

	if got := f.published(); len(got) != 1 {
		t.Errorf("search_more = %+v, want only the first pass", got)
	}
}

// TestSearchPassCapPublishesNothing proves a pass that hits the unseen cap does
// not claim completeness, and that the next one finishes.
func TestSearchPassCapPublishesNothing(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	for i := range 2 {
		f.mail.Append("INBOX", bodyWordMessage("<"+strconv.Itoa(i)+"@test>", "Hit "+strconv.Itoa(i), "zebra"))
	}

	f.start()
	f.forget("INBOX", "Hit")
	f.mgr.lookup(f.userID).searchHits = 1

	f.mustSearch("zebra")

	if got := f.published(); len(got) != 0 {
		t.Errorf("search_more = %+v, want none for a capped pass", got)
	}

	if _, ok := f.mgr.SearchHits(f.userID, "zebra"); ok {
		t.Error("a capped pass stored a set")
	}

	if got := len(f.cacheMessages("INBOX")); got != 1 {
		t.Errorf("cached %d, want the one hit under the cap", got)
	}

	f.mustSearch("zebra")

	if got := len(f.subjects("zebra")); got != 2 {
		t.Errorf("matches = %d, want 2", got)
	}

	if got := f.published(); len(got) != 1 {
		t.Errorf("search_more = %+v, want one once complete", got)
	}
}

// TestNewerSearchSupersedesOlder proves only the newer query's pass publishes.
func TestNewerSearchSupersedesOlder(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.SeedFolder("Work")
	f.start()

	f.gate.holdSearch.Store(true)
	older := f.goSearch("alpha")
	f.awaitHeld()
	newer := f.goSearch("beta")
	f.awaitHeld()
	f.mail.ResetCommands()
	close(f.gate.release)

	testsupport.Await(t, older, testsupport.DefaultTimeout)
	testsupport.Await(t, newer, testsupport.DefaultTimeout)

	want := []events.SearchMore{{Query: "beta", Merged: true}}
	if got := f.published(); !slices.Equal(got, want) {
		t.Errorf("search_more = %+v, want %+v", got, want)
	}

	if _, ok := f.mgr.SearchHits(f.userID, "alpha"); ok {
		t.Error("the superseded pass stored a set")
	}

	// Each pass had one SEARCH held; only the newer one goes on to the second
	// folder.
	searches := 0

	for _, cmd := range f.mail.Commands() {
		if cmd == "SEARCH" {
			searches++
		}
	}

	if searches != 3 {
		t.Errorf("SEARCH commands = %d, want 3", searches)
	}
}

// TestSameSearchJoinsRunningPass proves a repeated query waits for the pass in
// flight rather than starting another.
func TestSameSearchJoinsRunningPass(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.start()

	// A finished run still registered: only a caller that joins it sees its
	// result.
	sentinel := errors.New("joined")
	run, _ := f.mgr.lookup(f.userID).search.start("zebra")
	run.result = JobResult{Err: sentinel}
	close(run.done)

	res, err := f.search("zebra")
	if err != nil || !errors.Is(res.Err, sentinel) {
		t.Fatalf("search = %v / %v, want the running pass's result", err, res.Err)
	}
}

// TestJoinedSearchCallerCanGiveUp proves a joiner does not outwait its caller.
func TestJoinedSearchCallerCanGiveUp(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.start()
	f.mgr.lookup(f.userID).search.start("zebra")

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	_, err := f.mgr.Submit(ctx, f.userID, NewSearchJob("zebra"), nil)
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("err = %v, want context.Canceled", err)
	}
}

// TestSearchStateKeepsRecentSets proves only the latest queries are held.
func TestSearchStateKeepsRecentSets(t *testing.T) {
	t.Parallel()

	var s searchState

	for i := range searchHeldSets + 1 {
		run, _ := s.start(strconv.Itoa(i))
		s.store(run, []int64{2, 1, 2})
		s.finish(run)
	}

	if _, ok := s.hits("0"); ok {
		t.Error("the oldest set is still held")
	}

	got, ok := s.hits("1")
	if !ok || !slices.Equal(got, []int64{1, 2}) {
		t.Errorf("hits = %v/%v, want the sorted set", got, ok)
	}
}

// TestSearchHitsWithoutWorker proves no worker means no held answer.
func TestSearchHitsWithoutWorker(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	if _, ok := h.mgr.SearchHits(h.userID, "zebra"); ok {
		t.Error("SearchHits = ok with no worker")
	}
}

// TestCloseDuringBlockedSearch proves shutdown ends a held SEARCH.
func TestCloseDuringBlockedSearch(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.start()
	f.gate.holdSearch.Store(true)

	searched := f.goSearch("zebra")
	f.awaitHeld()

	if err := f.mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	reply := testsupport.Await(t, searched, testsupport.DefaultTimeout)
	if !errors.Is(reply.err, ErrNoWorker) {
		t.Errorf("search = %v / %v, want ErrNoWorker", reply.err, reply.res.Err)
	}
}

// TestCloseDuringPendingIngest proves shutdown releases a pass that is waiting
// for the loop to ingest its hits.
func TestCloseDuringPendingIngest(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", rawMessage("<a@test>", "Kept", "", ""))
	f.mail.Append("INBOX", rawMessage("<b@test>", "zebra", "", ""))
	f.start()

	kept := f.cacheMessages("INBOX")
	f.forget("INBOX", "zebra")

	w := f.mgr.lookup(f.userID)

	// Hold the loop inside a body fetch.
	f.gate.holdBody.Store(true)

	for _, m := range kept {
		if m.Subject == "Kept" && w.enqueue(context.Background(), NewFetchBodyJob(m.ID)) != nil {
			t.Fatal("enqueue failed")
		}
	}

	f.awaitHeld()

	// The loop is busy, so the next wake signal is the pass queueing its ingest.
	select {
	case <-w.jobNotify:
	default:
	}

	searched := f.goSearch("zebra")
	testsupport.Await(t, w.jobNotify, testsupport.DefaultTimeout)

	if err := f.mgr.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	testsupport.Await(t, searched, testsupport.DefaultTimeout)

	if got := f.published(); len(got) != 0 {
		t.Errorf("search_more = %+v, want none", got)
	}
}

// TestIngestOnStoppedLoopReturns proves a pass never waits for a loop that will
// not answer, whether or not the queue has room.
func TestIngestOnStoppedLoopReturns(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	w := mustWorker(t, h)
	w.cancel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	for range cap(w.jobs) + 1 {
		if _, err := w.ingestOnLoop(ctx, 1, []uint32{1}); !errors.Is(err, context.Canceled) {
			t.Fatalf("err = %v, want context.Canceled", err)
		}
	}
}

// TestIngestSearchHitsSkipsKnownRows proves the ingest job fetches nothing for
// rows a sync cached meanwhile, or for a folder that has gone.
func TestIngestSearchHitsSkipsKnownRows(t *testing.T) {
	t.Parallel()

	f := newSearchFixture(t)
	f.mail.Append("INBOX", rawMessage("<a@test>", "One", "", ""))
	f.start()

	msg := f.cacheMessages("INBOX")[0]
	w := mustWorker(t, f.harness)

	res := w.ingestSearchHits(context.Background(), msg.FolderID, []uint32{msg.UID})
	if res.Err != nil || !slices.Equal(res.RowIDs, []int64{msg.ID}) {
		t.Errorf("ingest = %v / %v, want the cached row", res.RowIDs, res.Err)
	}

	res = w.ingestSearchHits(context.Background(), msg.FolderID+100, []uint32{msg.UID})
	if res.Err != nil || len(res.RowIDs) != 0 {
		t.Errorf("ingest into a missing folder = %v / %v, want nothing", res.RowIDs, res.Err)
	}
}

// folderIDOf returns a folder's row id by name.
func folderIDOf(h *harness, c *store.Cache, name string) int64 {
	folders, err := c.Folders(context.Background())
	if err != nil {
		h.t.Fatalf("Folders: %v", err)
	}

	for _, f := range folders {
		if f.Name == name {
			return f.ID
		}
	}

	h.t.Fatalf("folder %q not cached", name)

	return 0
}
