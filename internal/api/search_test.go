package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/hexops/autogold/v2"

	"velo/internal/auth"
	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/thread"
	"velo/internal/worker"
)

// This file tests the search edge (029, SPEC §11.2, §14.1): view=search over the
// cache, the `searching` answer and its server-pass submission, the 400s, the
// search view on detail and actions, and the stale-key redirect.

// seedSearchInbox seeds a deterministic INBOX with a conversation whose body text
// is cached, plus a spam copy only in:spam reaches.
func seedSearchInbox(t *testing.T) (http.Handler, *store.Cache) {
	t.Helper()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c, _ := seededAPITestServer(t, &searchInboxFixture, accounts, &fakeWorkers{}, buildSearchInbox)

	return h, c
}

// searchInboxFixture is the seeded INBOX seedSearchInbox hands every caller,
// ingested once per process (velo-e49).
var searchInboxFixture seededFixture[struct{}] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// buildSearchInbox ingests the seedSearchInbox rows into a scratch cache.
func buildSearchInbox(t *testing.T, c *store.Cache) struct{} {
	t.Helper()

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	when := time.Unix(fixedSeedTime+200, 0).UTC()

	id, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: inbox.ID, UID: 1, MessageID: "quokka@test", Subject: "Quokka report",
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]", Snippet: "quokka",
			InternalDate: when, Date: when, Flags: []string{"\\Seen"}, BodyState: "none",
		},
		Thread: store.Thread{Key: "quokkaKey", SubjectNorm: "quokka report"},
		New:    true,
		From:   []store.Address{{Name: "Ann", Addr: "[REDACTED_EMAIL]"}},
		Now:    when,
	})
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	if err := c.PutBody(context.Background(), id, store.Body{Text: "a quokka in the garden"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	return struct{}{}
}

// TestSearchViewReturnsCachedRows proves view=search returns the matching cached
// conversations and reports `searching` only while a pass runs (029).
func TestSearchViewReturnsCachedRows(t *testing.T) {
	t.Parallel()

	h, _ := seedSearchInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=quokka", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Total != 1 || len(got.Items) != 1 {
		t.Fatalf("total/items = %d/%d, want 1/1", got.Total, len(got.Items))
	}

	if got.Query != "quokka" {
		t.Errorf("query = %q, want quokka", got.Query)
	}

	// A text query with a sound plan submits a pass, so `searching` is set.
	if !got.Searching {
		t.Error("searching = false, want true while a text pass is submitted")
	}
}

// TestSearchViewNoPassForHeaderOnlyQuery proves a query with no text term answers
// without `searching` (no server pass is warranted).
func TestSearchViewNoPassForHeaderOnlyQuery(t *testing.T) {
	t.Parallel()

	h, _ := seedSearchInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=is%3Aread", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Searching {
		t.Error("searching = true for a flags-only query, want no pass")
	}

	if got.Total != 1 {
		t.Errorf("total = %d, want the read conversation", got.Total)
	}
}

// TestSearchViewBccMatchesNothingLocally proves bcc: yields zero local rows and
// still requires the server pass (028's Nothing): bcc is never cached, so the
// query is incomplete without the pass rather than an error (029 plan §3).
func TestSearchViewBccMatchesNothingLocally(t *testing.T) {
	t.Parallel()

	h, _ := seedSearchInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=bcc%3Aann", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Total != 0 {
		t.Errorf("total = %d, want 0 local rows for bcc:", got.Total)
	}

	if !got.Searching {
		t.Error("searching = false, want the server pass to run for bcc:")
	}
}

// TestSearchViewRefusesBlankQuery proves an absent or blank q is a 400
// invalid_request, before the cache is read (029).
func TestSearchViewRefusesBlankQuery(t *testing.T) {
	t.Parallel()

	h, _ := seedSearchInbox(t)

	for _, target := range []string{"/api/threads?view=search", "/api/threads?view=search&q="} {
		rec := authedRequest(t, h, http.MethodGet, target, "", nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s: status = %d, want 400", target, rec.Code)
			continue
		}

		var env errorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v", err)
		}

		if env.Error.Code != "invalid_request" {
			t.Errorf("%s: code = %q, want invalid_request", target, env.Error.Code)
		}
	}
}

// TestSearchViewSubmitsOnePass proves the answer's `searching` is tied to a
// submitted JobSearch carrying the query as typed, and that the pass is off the
// request path (029 plan §2.2).
func TestSearchViewSubmitsOnePass(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	// The request also queues a prefetch, so wait for the search job itself.
	submitted := make(chan struct{})
	closeSubmitted := sync.OnceFunc(func() { close(submitted) })
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		if j.Kind == worker.JobSearch {
			closeSubmitted()
		}

		return worker.JobResult{}
	}}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedSearchRow(t, c, inbox, "inbox@test", "Quokka", 1)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=quokka", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	testsupport.Await(t, submitted, testsupport.DefaultTimeout)

	var searchJobs int

	for _, j := range workers.submittedJobs() {
		if j.Kind == worker.JobSearch {
			searchJobs++

			if j.SearchQuery != "quokka" {
				t.Errorf("search job query = %q, want quokka", j.SearchQuery)
			}
		}
	}

	if searchJobs != 1 {
		t.Errorf("search jobs = %d, want 1", searchJobs)
	}
}

// TestSearchViewFlushesAnswerBeforePass proves the handler flushes the JSON
// answer before launching the server pass. A fast pass can publish `search_more`
// immediately; the SPA must see the `searching` answer first or the notice is
// cleared before it is ever raised (029, 030).
func TestSearchViewFlushesAnswerBeforePass(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	events := &eventOrder{}
	submitted := make(chan struct{})
	closeSubmitted := sync.OnceFunc(func() { close(submitted) })
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		if j.Kind == worker.JobSearch {
			events.add("submit")
			closeSubmitted()
		}

		return worker.JobResult{}
	}}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedSearchRow(t, c, inbox, "inbox@test", "Quokka", 1)

	rec := httptest.NewRecorder()
	w := &flushRecorder{ResponseRecorder: rec, events: events, flushDone: make(chan struct{})}
	req := httptest.NewRequest(http.MethodGet, "/api/threads?view=search&q=quokka", nil)
	req.Header.Set("Cookie", auth.CookieName+"="+testSessionValue)
	h.ServeHTTP(w, req)

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	testsupport.Await(t, w.flushDone, testsupport.DefaultTimeout)
	testsupport.Await(t, submitted, testsupport.DefaultTimeout)

	order := events.snapshot()
	if len(order) < 2 || order[0] != "flush" || order[1] != "submit" {
		t.Fatalf("order = %v, want flush before submit", order)
	}
}

// eventOrder records the relative order of response flush and job submission.
type eventOrder struct {
	mu     sync.Mutex
	events []string
}

func (o *eventOrder) add(event string) {
	o.mu.Lock()
	defer o.mu.Unlock()

	o.events = append(o.events, event)
}

func (o *eventOrder) snapshot() []string {
	o.mu.Lock()
	defer o.mu.Unlock()

	return append([]string(nil), o.events...)
}

// flushRecorder records Flush calls and signals when the flush has run.
type flushRecorder struct {
	*httptest.ResponseRecorder
	events    *eventOrder
	flushDone chan struct{}
}

func (r *flushRecorder) Flush() {
	r.events.add("flush")
	r.ResponseRecorder.Flush()

	select {
	case <-r.flushDone:
	default:
		close(r.flushDone)
	}
}

// seedSearchRow ingests one message with a subject for a search handler test.
func seedSearchRow(t *testing.T, c *store.Cache, folder store.CachedFolder, messageID, subject string, uid uint32) {
	t.Helper()

	when := time.Unix(fixedSeedTime+100, 0).UTC()

	if _, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: folder.ID, UID: uid, MessageID: messageID, Subject: subject,
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]", Snippet: subject,
			InternalDate: when, Date: when, BodyState: "none",
		},
		Thread: store.Thread{Key: "key" + messageID, SubjectNorm: subject},
		New:    true,
		Now:    when,
	}); err != nil {
		t.Fatalf("IngestMessage(%s): %v", messageID, err)
	}
}

// searchAnswer requests view=search for a query.
func searchAnswer(t *testing.T, h http.Handler, query string) threadsResponse {
	t.Helper()

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q="+url.QueryEscape(query), "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	return got
}

// TestSearchViewHeaderQueryUsesCacheOnceBackfilled proves from: needs the
// server only while some folder's headers are missing.
func TestSearchViewHeaderQueryUsesCacheOnceBackfilled(t *testing.T) {
	t.Parallel()

	for _, complete := range []bool{false, true} {
		t.Run(strconv.FormatBool(complete), func(t *testing.T) {
			t.Parallel()

			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult { return worker.JobResult{} }}
			h, c := newAPITestServer(t, accounts, workers)

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			seedSearchRow(t, c, inbox, "inbox@test", "Quokka", 1)

			if complete {
				if err := c.SetOldestSyncedUID(context.Background(), inbox.ID, 1); err != nil {
					t.Fatalf("SetOldestSyncedUID: %v", err)
				}
			}

			got := searchAnswer(t, h, "from:ann")
			if got.Total != 1 || got.Searching == complete {
				t.Fatalf("total/searching = %d/%v, want 1/%v", got.Total, got.Searching, !complete)
			}

			if complete {
				for _, j := range workers.submittedJobs() {
					if j.Kind == worker.JobSearch {
						t.Error("a search job was submitted for a query the cache answers")
					}
				}

				return
			}

			// The search job is launched after the answer.
			waitForJobs(t, workers, 1)
		})
	}
}

// TestSearchViewShowsHeldAnswer proves a held server answer is in the page, the
// pass refreshes it without `searching`, in both list shapes.
func TestSearchViewShowsHeldAnswer(t *testing.T) {
	t.Parallel()

	for _, conversations := range []bool{false, true} {
		t.Run(strconv.FormatBool(conversations), func(t *testing.T) {
			t.Parallel()

			settings := store.DefaultSettings()
			settings.ConversationView = conversations
			accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
			submitted := make(chan string, 8)
			workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
				if j.Kind == worker.JobSearch {
					submitted <- j.SearchQuery
				}

				return worker.JobResult{}
			}}
			h, c := newAPITestServer(t, accounts, workers)

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			seedSearchRow(t, c, inbox, "inbox@test", "Kept", 1)

			rows, err := c.RowIDsByUIDs(context.Background(), inbox.ID, []uint32{1})
			if err != nil {
				t.Fatalf("RowIDsByUIDs: %v", err)
			}

			workers.searchHits = map[string][]int64{"zebra": {rows[1]}}

			got := searchAnswer(t, h, "zebra")
			if got.Total != 1 || len(got.Items) != 1 || got.Searching {
				t.Fatalf("total/items/searching = %d/%d/%v, want 1/1/false",
					got.Total, len(got.Items), got.Searching)
			}

			if q := testsupport.Await(t, submitted, testsupport.DefaultTimeout); q != "zebra" {
				t.Errorf("refresh query = %q, want zebra", q)
			}
		})
	}
}

// TestSearchViewBodyMatchAndServerHitAreOneRow proves a cached body answers
// before the server does, and its hit does not list the message again.
func TestSearchViewBodyMatchAndServerHitAreOneRow(t *testing.T) {
	t.Parallel()

	for _, conversations := range []bool{false, true} {
		t.Run(strconv.FormatBool(conversations), func(t *testing.T) {
			t.Parallel()

			settings := store.DefaultSettings()
			settings.ConversationView = conversations
			accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
			workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult { return worker.JobResult{} }}
			h, c := newAPITestServer(t, accounts, workers)

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			seedSearchRow(t, c, inbox, "inbox@test", "Plain subject", 1)

			rows, err := c.RowIDsByUIDs(context.Background(), inbox.ID, []uint32{1})
			if err != nil {
				t.Fatalf("RowIDsByUIDs: %v", err)
			}

			if err := c.PutBody(context.Background(), rows[1], store.Body{Text: "a zebra"}); err != nil {
				t.Fatalf("PutBody: %v", err)
			}

			local := searchAnswer(t, h, "zebra")
			if local.Total != 1 || len(local.Items) != 1 || !local.Searching {
				t.Fatalf("local total/items/searching = %d/%d/%v, want 1/1/true",
					local.Total, len(local.Items), local.Searching)
			}

			workers.searchHits = map[string][]int64{"zebra": {rows[1]}}

			merged := searchAnswer(t, h, "zebra")
			if merged.Total != 1 || len(merged.Items) != 1 {
				t.Errorf("merged total/items = %d/%d, want 1/1", merged.Total, len(merged.Items))
			}

			waitForJobs(t, workers, 2)
		})
	}
}

// TestSearchViewConversationOff proves the conversation-off shape lists message
// rows for a search like a list (029).
func TestSearchViewConversationOff(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.ConversationView = false

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, &fakeWorkers{})

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedSearchRow(t, c, inbox, "one@test", "Quokka one", 1)
	seedSearchRow(t, c, inbox, "two@test", "Other", 2)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=Quokka", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Total != 1 || len(got.Items) != 1 {
		t.Fatalf("total/items = %d/%d, want one message row", got.Total, len(got.Items))
	}

	item, ok := got.Items[0].(map[string]any)
	if !ok {
		t.Fatalf("item shape = %T, want an object", got.Items[0])
	}

	if _, has := item["threadKey"]; !has {
		t.Errorf("message row = %v, want a threadKey field", item)
	}
}

// searchPagingFixture holds an INBOX with 30 "Quokka" rows, ingested once per
// process (velo-e49).
var searchPagingFixture seededFixture[struct{}] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// TestSearchViewPagingFollowsListRules proves page/size behave like a list.
func TestSearchViewPagingFollowsListRules(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _, _ := seededAPITestServer(t, &searchPagingFixture, accounts, &fakeWorkers{},
		func(t *testing.T, c *store.Cache) struct{} {
			t.Helper()

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

			for i := range 30 {
				seedSearchRow(t, c, inbox, "m"+strconv.Itoa(i)+"@test", "Quokka "+strconv.Itoa(i), uint32(i+1))
			}

			return struct{}{}
		})

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=Quokka&page=2&size=25", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Total != 30 || len(got.Items) != 5 {
		t.Errorf("page 2 = %d/%d, want 30/5", got.Total, len(got.Items))
	}
}

// TestThreadDetailAcceptsSearchView proves detail accepts view=search and shows
// the whole conversation minus junk/trash (029 plan §2.6).
func TestThreadDetailAcceptsSearchView(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, &fakeWorkers{})

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	id := seedDetailAPIMessage(t, c, inbox, 1, "m1@test", "Hello there", nil, "none", 0)

	m, err := c.Message(context.Background(), id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	seedDetailAPIMessage(t, c, inbox, 2, "m2@test", "Re: Hello there", nil, "none", *m.ThreadID)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads/keym1@test?view=search", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(got.Messages) != 2 {
		t.Errorf("messages = %d, want the whole conversation", len(got.Messages))
	}
}

// actionMessageFixture holds an INBOX with the one "actionkey" conversation,
// ingested once per process (velo-e49).
var actionMessageFixture seededFixture[struct{}] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// TestActionsAcceptSearchView proves the action endpoint accepts view=search and
// hands the planner ViewSearch (029 plan §2.6).
func TestActionsAcceptSearchView(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	var seen *mailbox.Request
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		seen = j.Action

		return worker.JobResult{ActionID: "a1", Undoable: true}
	}}
	h, _, _ := seededAPITestServer(t, &actionMessageFixture, accounts, workers,
		func(t *testing.T, c *store.Cache) struct{} {
			t.Helper()

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			seedActionMessage(t, c, inbox, "actionkey", 1, "a1@test")

			return struct{}{}
		})

	body := `{"op":"star","threads":["actionkey"],"view":"search"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if seen == nil {
		t.Fatal("no action reached the worker")
	}

	if seen.View.Kind != "search" {
		t.Errorf("planner view = %q, want search", seen.View.Kind)
	}
}

// TestThreadDetailStaleKeyRedirects proves an unknown thread key is answered 200
// with the conversation it still resolves to, and an unresolvable key is 404
// (SPEC §10, §14.1; 029 plan §2.5).
func TestThreadDetailStaleKeyRedirects(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, &fakeWorkers{})

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	id := seedDetailAPIMessage(t, c, inbox, 1, "root@test", "Hello", nil, "none", 0)

	m, err := c.Message(context.Background(), id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	// Simulate a merge: the surviving conversation's ref now answers for the old
	// root id, so the stale key hashes to it.
	if err := c.SetThreadRef(context.Background(), "old-root@test", *m.ThreadID); err != nil {
		t.Fatalf("SetThreadRef: %v", err)
	}

	staleKey := thread.Key("old-root@test")

	rec := authedRequest(t, h, http.MethodGet, "/api/threads/"+staleKey, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("stale key status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Key == staleKey {
		t.Errorf("key = %q, want the conversation's current key", got.Key)
	}

	if got.Key != "keyroot@test" {
		t.Errorf("resolved key = %q, want keyroot@test", got.Key)
	}

	rec = authedRequest(t, h, http.MethodGet, "/api/threads/not-a-real-key", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Errorf("unknown key status = %d, want 404", rec.Code)
	}
}

// TestSearchGolden pins GET /api/threads?view=search&q= so the one new wire field
// (`searching`) is reviewed like code (029, TESTING §6.2). It is named outside
// the threads_ prefix because the web contract test asserts that set exactly
// (plan-review note 1).
func TestSearchGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult { return worker.JobResult{} }}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedSearchRow(t, c, inbox, "golden@test", "Quokka report", 1)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=Quokka", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"view": "search", "q": "Quokka"}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("search_threads"))
}

// labelJunkFixture holds an INBOX row and a Junk row matching "quokka", ingested
// once per process (velo-e49).
var labelJunkFixture seededFixture[struct{}] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// TestSearchViewLabelJunkShowsRows proves a `label:` naming the junk folder
// returns its rows, not a nonzero total with an empty page (029 review B2, SPEC
// §11.1: `label:` means the same as the folder views). The compiled predicate
// narrows to the folder by name; the display lift must follow the folder's role.
func TestSearchViewLabelJunkShowsRows(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _, _ := seededAPITestServer(t, &labelJunkFixture, accounts, &fakeWorkers{},
		func(t *testing.T, c *store.Cache) struct{} {
			t.Helper()

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			junk := seedAPIFolder(t, c, "Junk", store.RoleJunk)

			seedSearchRow(t, c, inbox, "kept@test", "Kept", 1)

			junkID, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
				Message: store.CachedMessage{
					FolderID: junk.ID, UID: 1, MessageID: "spam@test", Subject: "Quokka spam",
					FromName: "Spam", FromAddr: "[REDACTED_EMAIL]", Snippet: "quokka",
					InternalDate: time.Unix(fixedSeedTime+300, 0).UTC(),
					Date:         time.Unix(fixedSeedTime+300, 0).UTC(), BodyState: "none",
				},
				Thread: store.Thread{Key: "spamKey", SubjectNorm: "quokka spam"},
				New:    true,
				Now:    time.Unix(fixedSeedTime+300, 0).UTC(),
			})
			if err != nil {
				t.Fatalf("IngestMessage(junk): %v", err)
			}

			if err := c.PutBody(context.Background(), junkID, store.Body{Text: "a quokka in the bin"}); err != nil {
				t.Fatalf("PutBody: %v", err)
			}

			return struct{}{}
		})

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=label%3AJunk+quokka", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Total != 1 || len(got.Items) != 1 {
		t.Fatalf("label:Junk = %d/%d, want 1/1 (matching and display must agree)",
			got.Total, len(got.Items))
	}

	item, ok := got.Items[0].(map[string]any)
	if !ok {
		t.Fatalf("item shape = %T, want an object", got.Items[0])
	}

	if item["subject"] != "Quokka spam" {
		t.Errorf("row subject = %v, want Quokka spam", item["subject"])
	}
}

// junkOnlyFixture holds a Junk folder with one "quokka" conversation, ingested
// once per process (velo-e49).
var junkOnlyFixture seededFixture[struct{}] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// TestSearchViewJunkRowIsOpenableAndActionable proves a search that lists a
// Junk-only conversation lets that row be opened and acted on, not 404 (029
// review B5): the list lifted the display exclusion, so detail and actions must
// agree or the SPA's own view=search request fails on every junk/trash hit.
func TestSearchViewJunkRowIsOpenableAndActionable(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	var acted bool
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		if j.Action != nil {
			acted = true
		}

		return worker.JobResult{ActionID: "a1", Undoable: true}
	}}
	h, _, _ := seededAPITestServer(t, &junkOnlyFixture, accounts, workers,
		func(t *testing.T, c *store.Cache) struct{} {
			t.Helper()

			junk := seedAPIFolder(t, c, "Junk", store.RoleJunk)

			when := time.Unix(fixedSeedTime+300, 0).UTC()

			junkID, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
				Message: store.CachedMessage{
					FolderID: junk.ID, UID: 1, MessageID: "spam@test", Subject: "Quokka spam",
					FromName: "Spam", FromAddr: "[REDACTED_EMAIL]", Snippet: "quokka",
					InternalDate: when, Date: when, BodyState: "none",
				},
				Thread: store.Thread{Key: "spamKey", SubjectNorm: "quokka spam"},
				New:    true,
				Now:    when,
			})
			if err != nil {
				t.Fatalf("IngestMessage(junk): %v", err)
			}

			if err := c.PutBody(context.Background(), junkID, store.Body{Text: "a quokka in the bin"}); err != nil {
				t.Fatalf("PutBody: %v", err)
			}

			return struct{}{}
		})

	// The list shows the row (in:spam lifts the display exclusion).
	listRec := authedRequest(t, h, http.MethodGet, "/api/threads?view=search&q=in%3Aspam+quokka", "", nil)
	if listRec.Code != http.StatusOK {
		t.Fatalf("list status = %d, want 200 (body %s)", listRec.Code, listRec.Body.String())
	}

	var list threadsResponse
	if err := json.Unmarshal(listRec.Body.Bytes(), &list); err != nil {
		t.Fatalf("decode list: %v", err)
	}

	if list.Total != 1 || len(list.Items) != 1 {
		t.Fatalf("list = %d/%d, want the junk row", list.Total, len(list.Items))
	}

	// The detail request the SPA makes for that row (view=search, no q) must
	// open it, not 404.
	detailRec := authedRequest(t, h, http.MethodGet, "/api/threads/spamKey?view=search", "", nil)
	if detailRec.Code != http.StatusOK {
		t.Fatalf("detail status = %d, want 200 (body %s)", detailRec.Code, detailRec.Body.String())
	}

	var detail threadDetailResponse
	if err := json.Unmarshal(detailRec.Body.Bytes(), &detail); err != nil {
		t.Fatalf("decode detail: %v", err)
	}

	if len(detail.Messages) != 1 {
		t.Errorf("detail messages = %d, want the junk-only conversation", len(detail.Messages))
	}

	// Starring the row from the search view must succeed, not 404.
	body := `{"op":"star","threads":["spamKey"],"view":"search"}`
	actRec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if actRec.Code != http.StatusOK {
		t.Fatalf("action status = %d, want 200 (body %s)", actRec.Code, actRec.Body.String())
	}

	if !acted {
		t.Error("no action reached the worker for a junk search row")
	}
}
