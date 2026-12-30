package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"sync"
	"testing"
	"time"

	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"

	"github.com/jonboulle/clockwork"
)

// This file tests the action endpoints (021, SPEC §8.4, §8.5): selection
// resolution, the closed error codes, the bounded HTTP wait, and undo.

// seedActionMessage ingests one message into folder under a new thread with the
// given key and indices, returning the message row id.
func seedActionMessage(
	t *testing.T, c *store.Cache, folder store.CachedFolder, key string, uid uint32, messageID string,
) int64 {
	t.Helper()

	when := time.Unix(fixedSeedTime+100, 0).UTC()

	in := store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: folder.ID, UID: uid, MessageID: messageID, Subject: "Hello",
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]",
			To:           []store.Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			InternalDate: when, Date: when, Flags: []string{"\\Seen"}, BodyState: "full",
		},
		Thread: store.Thread{Key: key, SubjectNorm: "hello"},
		New:    true,
		Now:    when,
	}

	id, _, err := c.IngestMessage(context.Background(), in)
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	return id
}

// TestPostActionResolvesThreadKey proves a thread key resolves to the
// conversation's visible rows and returns the minted action id (021).
func TestPostActionResolvesThreadKey(t *testing.T) {
	t.Parallel()

	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		if j.Action == nil {
			t.Errorf("action job carried no request")
		}

		return worker.JobResult{ActionID: "abc123", Undoable: true}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-1", 1, "m1@test")

	body := `{"op":"archive","threads":["thread-1"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got actionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.ActionID != "abc123" {
		t.Errorf("action_id = %q, want abc123", got.ActionID)
	}

	jobs := workers.submittedJobs()
	if len(jobs) != 1 {
		t.Fatalf("submitted %d jobs, want 1", len(jobs))
	}

	if len(jobs[0].Action.Selection.Messages) != 1 {
		t.Errorf("selection resolved %d messages, want 1", len(jobs[0].Action.Selection.Messages))
	}
}

// TestPostActionDeleteReturnsBeforeWorker proves a delete response does not wait
// for the worker's IMAP round-trip (velo-e1m): the handler answers 200 while the
// scripted job is still blocked, with the same action id the worker will own.
func TestPostActionDeleteReturnsBeforeWorker(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	var release sync.Once
	releaseBlock := func() { release.Do(func() { close(block) }) }
	t.Cleanup(releaseBlock)

	started := make(chan *worker.Job, 1)
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		started <- j
		<-block

		return worker.JobResult{ActionID: "ignored", Undoable: true}
	}}
	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedAPIFolder(t, c, "Trash", store.RoleTrash)
	seedActionMessage(t, c, inbox, "thread-delete", 1, "m1@test")

	body := `{"op":"delete","threads":["thread-delete"],"view":"inbox"}`
	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recCh <- authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	}()

	rec := testsupport.Await(t, recCh, testsupport.DefaultTimeout)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got actionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.ActionID == "" || !got.Undoable {
		t.Errorf("response = %+v, want a minted undoable action id", got)
	}

	// The queued job carries the response's action id and is still blocked in
	// the scripted IMAP work when the HTTP response arrived.
	job := testsupport.Await(t, started, testsupport.DefaultTimeout)
	if job.ActionID != got.ActionID {
		t.Errorf("job.ActionID = %q, want response id %q", job.ActionID, got.ActionID)
	}

	releaseBlock()
}

// TestPostActionUnknownOpIs400 proves an unknown op is 400 invalid_request.
func TestPostActionUnknownOpIs400(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, &fakeWorkers{})

	body := `{"op":"explode","threads":["x"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	var env errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &env)

	if env.Error.Code != "invalid_request" {
		t.Errorf("code = %q, want invalid_request", env.Error.Code)
	}
}

// TestPostActionNoWorkerIs503 proves a missing worker is 503 syncing.
func TestPostActionNoWorkerIs503(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	// fakeWorkers with no exec returns worker.ErrNoWorker from Submit.
	h, c := newAPITestServer(t, accounts, &fakeWorkers{})

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-2", 1, "m2@test")

	body := `{"op":"archive","threads":["thread-2"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestPostActionUnknownThreadIs404 proves a key naming no visible row is 404
// (P4).
func TestPostActionUnknownThreadIs404(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, &fakeWorkers{})

	body := `{"op":"archive","threads":["missing"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// TestPostActionCapabilityRefusalIs400 proves a capability refusal (no Archive)
// maps to 400 invalid_request.
func TestPostActionCapabilityRefusalIs400(t *testing.T) {
	t.Parallel()

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Err: mailbox.ErrCannotCreateArchive}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-3", 1, "m3@test")

	body := `{"op":"archive","threads":["thread-3"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestPostActionDeadlineIs502 proves a worker blocking past the deadline returns
// 502 mail_server_error rather than hanging (plan §2).
func TestPostActionDeadlineIs502(t *testing.T) {
	t.Parallel()

	block := make(chan struct{})
	t.Cleanup(func() { close(block) })

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		// Block past the deadline; the fake honours the request context. The
		// block channel is released at test cleanup so no goroutine leaks.
		<-block

		return worker.JobResult{ActionID: "late"}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	user := store.User{
		ID: 42, Key: store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		CreatedAt: time.Unix(1_700_000_000, 0).UTC(), IMAPSecurity: "tls",
	}
	accounts.user = user

	c, err := store.OpenCache(context.Background(), accounts.paths, user.Key.Hash(), nil, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	// A real clock drives the deadline: the default test clock is a static fake
	// whose timer would never fire. 50 ms stays well under the speed budget and
	// the fake worker honours ctx, so nothing sleeps past it.
	h := newTestServer(Deps{
		Auth:          &fakeAuth{userID: user.ID},
		Accounts:      accounts,
		Workers:       workers,
		Clock:         clockwork.NewRealClock(),
		ActionTimeout: 50 * time.Millisecond,
	})

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-4", 1, "m4@test")

	body := `{"op":"archive","threads":["thread-4"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body %s)", rec.Code, rec.Body.String())
	}

	var env errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &env)

	if env.Error.Code != "mail_server_error" {
		t.Errorf("code = %q, want mail_server_error", env.Error.Code)
	}
}

// TestPostUndoUnknownIs404 proves undo of an unknown id is 404.
func TestPostUndoUnknownIs404(t *testing.T) {
	t.Parallel()

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Err: worker.ErrActionNotFound}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodPost, "/api/actions/unknown/undo", "", mutationHeaders())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// TestPostUndoSuccessIs200 proves a valid undo id returns 200 with no body.
func TestPostUndoSuccessIs200(t *testing.T) {
	t.Parallel()

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodPost, "/api/actions/action-7/undo", "", mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := workers.submittedJobs()
	if len(jobs) != 1 || jobs[0].Kind != worker.JobUndo || jobs[0].UndoID != "action-7" {
		t.Fatalf("submitted jobs = %+v, want one JobUndo for action-7", jobs)
	}
}

// TestPostActionRequiresCSRF proves the action endpoints sit behind the CSRF
// wrapper: a mutation without X-Velo/Origin is refused before the worker (021,
// SPEC §5.3).
func TestPostActionRequiresCSRF(t *testing.T) {
	t.Parallel()

	called := false
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		called = true

		return worker.JobResult{ActionID: "x"}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-csrf", 1, "csrf@test")

	body := `{"op":"archive","threads":["thread-csrf"],"view":"inbox"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	if called {
		t.Error("worker ran a CSRF-refused action")
	}
}

// TestPostActionBadViewIs400 proves an unknown view is 400 invalid_request.
func TestPostActionBadViewIs400(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, &fakeWorkers{})

	body := `{"op":"archive","threads":["x"],"view":"nowhere"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	var env errorEnvelope
	_ = json.Unmarshal(rec.Body.Bytes(), &env)

	if env.Error.Code != "invalid_request" {
		t.Errorf("code = %q, want invalid_request", env.Error.Code)
	}
}

// TestPostActionMoveFromRoleView proves a move issued from a role view submits a
// mailbox.View that names the role, so the planner can scope Move-to to the
// view's folder. A Kind-only view makes the move plan zero ops (review B2, SPEC
// §8.4).
func TestPostActionMoveFromRoleView(t *testing.T) {
	t.Parallel()

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{ActionID: "mv1", Undoable: true}
	}}

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-mv", 1, "mv@test")

	body := `{"op":"move","threads":["thread-mv"],"view":"inbox","target":"Archive"}`
	rec := authedRequest(t, h, http.MethodPost, "/api/actions", body, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := workers.submittedJobs()
	if len(jobs) != 1 {
		t.Fatalf("submitted %d jobs, want 1", len(jobs))
	}

	if got := jobs[0].Action.View.Role; got != mailbox.RoleInbox {
		t.Errorf("submitted view role = %q, want %q", got, mailbox.RoleInbox)
	}

	if got := jobs[0].Action.View.Folder; got != "" {
		t.Errorf("submitted view folder = %q, want empty (role view)", got)
	}
}

// TestQueueOnlyRequestsAnswer502WhenNeverQueued proves the two requests that
// answer before the mail server does report a failure when the worker's queue
// stayed full past the action timeout, so the SPA puts the rows back (velo-hvp).
func TestQueueOnlyRequestsAnswer502WhenNeverQueued(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, method, path, body string }{
		{"delete", http.MethodPost, "/api/actions", `{"op":"delete","threads":["thread-full"],"view":"inbox"}`},
		{"discard", http.MethodDelete, "/api/drafts/k1", `{"uid":7,"uidValidity":1,"messageId":"d@test"}`},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			workers := &fakeWorkers{submitErr: context.DeadlineExceeded}
			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			h, c := newAPITestServer(t, accounts, workers)

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			seedActionMessage(t, c, inbox, "thread-full", 1, "m@test")

			rec := authedRequest(t, h, tc.method, tc.path, tc.body, mutationHeaders())
			if rec.Code != http.StatusBadGateway {
				t.Fatalf("status = %d, want 502 (body %s)", rec.Code, rec.Body.String())
			}

			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if env.Error.Code != "mail_server_error" {
				t.Errorf("code = %q, want mail_server_error", env.Error.Code)
			}
		})
	}
}
