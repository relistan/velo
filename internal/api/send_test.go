package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"velo/internal/compose"
	"velo/internal/store"
	"velo/internal/worker"
)

// The send, undo and SMTP-credentials endpoint tests (025, SPEC §12.3, §5.6,
// §14.2). The worker is a fake that answers with a fixed send result; a real
// worker's send behaviour is covered in internal/worker. These assert the wire
// contract behind CSRF and auth, the closed error codes and the session flag.

// sendServer builds a server whose worker answers a send with a fixed id and
// deadline, its authenticator recording SMTP-credential changes.
func sendServer(t *testing.T) (http.Handler, *fakeWorkers, *fakeAuth) {
	t.Helper()

	accounts := &fakeAccounts{
		user: store.User{
			ID:           42,
			Key:          store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: addrForDraftTest("ann")},
			IMAPSecurity: "tls",
		},
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
	}
	authFake := &fakeAuth{userID: 42}
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Send: &worker.SendResult{
			SendID:   "send-1",
			Deadline: time.Unix(1_700_000_005, 0).UTC(),
		}}
	}}

	return newTestServer(Deps{Auth: authFake, Accounts: accounts, Workers: workers}), workers, authFake
}

// TestPostSendReturnsDeadline proves POST /api/drafts/{key}/send returns the send
// id and deadline behind CSRF and auth (SPEC §12.3).
func TestPostSendReturnsDeadline(t *testing.T) {
	t.Parallel()

	h, workers, _ := sendServer(t)

	body := `{"to":[{"addr":"` + addrForDraftTest("bob") + `"}],"subject":"Hi","body":{"html":"<p>Hi</p>"}}`
	rec := authedRequest(t, h, http.MethodPost, "/api/drafts/k1/send", body, mutationHeaders())

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out sendResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if out.SendID != "send-1" {
		t.Errorf("send_id = %q, want send-1", out.SendID)
	}

	if out.Deadline == "" || !strings.Contains(out.Deadline, "2023") {
		t.Errorf("deadline = %q, want an RFC 3339 instant", out.Deadline)
	}

	if len(workers.jobs) != 1 || workers.jobs[0].Kind != worker.JobSend {
		t.Fatalf("submitted jobs = %+v, want one JobSend", workers.jobs)
	}
}

// TestPostSendBehindCSRF proves a send without the CSRF pair is refused (SPEC
// §5.3).
func TestPostSendBehindCSRF(t *testing.T) {
	t.Parallel()

	h, workers, _ := sendServer(t)

	rec := authedRequest(t, h, http.MethodPost, "/api/drafts/k1/send", `{"to":[{"addr":"`+addrForDraftTest("bob")+`"}]}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	if len(workers.jobs) != 0 {
		t.Fatal("a CSRF-refused send reached the worker")
	}
}

// TestPostSendBehindAuth proves a send with no session is a signed-out 401 (SPEC
// §14.1).
func TestPostSendBehindAuth(t *testing.T) {
	t.Parallel()

	h, _, authFake := sendServer(t)
	authFake.userID = 0

	rec := authedRequest(t, h, http.MethodPost, "/api/drafts/k1/send", `{"to":[{"addr":"`+addrForDraftTest("bob")+`"}]}`, mutationHeaders())
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}
}

// TestSendNoRecipientsIsInvalid proves a send the worker refuses for an empty
// recipient list maps to 400 invalid_request (plan-review note 9).
func TestSendNoRecipientsIsInvalid(t *testing.T) {
	t.Parallel()

	h, workers, _ := sendServer(t)
	workers.exec = func(*worker.Job) worker.JobResult { return worker.JobResult{Err: worker.ErrSendNoRecipients} }

	rec := authedRequest(t, h, http.MethodPost, "/api/drafts/k1/send", `{"to":[]}`, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, body = %s, want 400", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Errorf("body = %s, want invalid_request", rec.Body.String())
	}
}

// TestSendErrorMapping pins the closed §14.1 codes a send refusal maps to.
func TestSendErrorMapping(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		code string
		want int
	}{
		{"too large", &compose.ErrTooLarge{Scope: "smtp_size", Limit: 10, Actual: 20}, "too_large", http.StatusRequestEntityTooLarge},
		{"upload gone", worker.ErrDraftUploadMissing, "invalid_request", http.StatusBadRequest},
		{"send gone", worker.ErrSendNotFound, "not_found", http.StatusNotFound},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, workers, _ := sendServer(t)
			workers.exec = func(*worker.Job) worker.JobResult { return worker.JobResult{Err: tc.err} }

			rec := authedRequest(t, h, http.MethodPost, "/api/drafts/k1/send",
				`{"to":[{"addr":"`+addrForDraftTest("bob")+`"}]}`, mutationHeaders())
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %s)", rec.Code, tc.want, rec.Body.String())
			}

			if !strings.Contains(rec.Body.String(), tc.code) {
				t.Errorf("body = %s, want code %q", rec.Body.String(), tc.code)
			}
		})
	}
}

// TestPostSendUndo proves an undo returns the draft identity and an unknown id is
// 404 (SPEC §12.3).
func TestPostSendUndo(t *testing.T) {
	t.Parallel()

	h, workers, _ := sendServer(t)
	workers.exec = func(*worker.Job) worker.JobResult {
		return worker.JobResult{DraftIdentity: &worker.DraftIdentity{UID: 7, UIDValidity: 3, MessageID: "draft@test"}}
	}

	rec := authedRequest(t, h, http.MethodPost, "/api/sends/send-1/undo", "", mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out sendUndoResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if out.UID != 7 || out.MessageID != "draft@test" {
		t.Errorf("undo response = %+v, want the draft identity", out)
	}
}

// TestPostSendUndoUnknownIs404 proves an unknown send id is a 404.
func TestPostSendUndoUnknownIs404(t *testing.T) {
	t.Parallel()

	h, workers, _ := sendServer(t)
	workers.exec = func(*worker.Job) worker.JobResult { return worker.JobResult{Err: worker.ErrSendNotFound} }

	rec := authedRequest(t, h, http.MethodPost, "/api/sends/nope/undo", "", mutationHeaders())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}
}

// TestSMTPCredentialsSetAndClear proves PUT re-seals a session's SMTP password and
// DELETE clears it, both updating the live worker (SPEC §5.6).
func TestSMTPCredentialsSetAndClear(t *testing.T) {
	t.Parallel()

	h, workers, authFake := sendServer(t)

	rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials",
		`{"username":"`+addrForDraftTest("ann")+`","password":"smtp-canary"}`, mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if authFake.updateCalls != 1 || authFake.lastSMTPPassword != "smtp-canary" {
		t.Errorf("auth update = %d/%q, want one set of smtp-canary", authFake.updateCalls, authFake.lastSMTPPassword)
	}

	if workers.smtpUpdates != 1 || workers.smtpPassword != "smtp-canary" || !workers.smtpSet {
		t.Errorf("worker update = %d/%q/%v, want one set", workers.smtpUpdates, workers.smtpPassword, workers.smtpSet)
	}

	rec = authedRequest(t, h, http.MethodDelete, "/api/smtp_credentials", "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if authFake.smtpSet {
		t.Error("DELETE left the session's SMTP password set")
	}

	if workers.smtpSet {
		t.Error("DELETE left the worker's SMTP password set")
	}
}

// TestPutSMTPCredentialsRejectsEmpty proves an empty password is a 400 and never
// reaches the authenticator (SPEC §5.6).
func TestPutSMTPCredentialsRejectsEmpty(t *testing.T) {
	t.Parallel()

	h, _, authFake := sendServer(t)

	rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials", `{"username":"ann","password":""}`, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	if authFake.updateCalls != 0 {
		t.Fatal("an empty password reached the authenticator")
	}
}

// TestSessionSMTPFlag proves GET /api/session reports whether a separate SMTP
// password is set (SPEC §5.6, §14.2).
func TestSessionSMTPFlag(t *testing.T) {
	t.Parallel()

	h, _, authFake := sendServer(t)
	authFake.smtpSet = true

	rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out currentSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if !out.SMTPCredentialsSet {
		t.Error("smtpCredentialsSet = false, want true")
	}
}

// TestSendAnotherUsersIDIsNotFound proves each user's outbox is their own: a
// send id minted for another user is not in this worker's outbox (P4). The fake
// worker answers ErrSendNotFound for an id it did not mint.
func TestSendAnotherUsersIDIsNotFound(t *testing.T) {
	t.Parallel()

	h, workers, _ := sendServer(t)

	var sawID string

	workers.exec = func(j *worker.Job) worker.JobResult {
		sawID = j.SendID
		if j.SendID != "mine" {
			return worker.JobResult{Err: worker.ErrSendNotFound}
		}

		return worker.JobResult{DraftIdentity: &worker.DraftIdentity{UID: 1}}
	}

	rec := authedRequest(t, h, http.MethodPost, "/api/sends/someone-else/undo", "", mutationHeaders())
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404 for another user's send id", rec.Code)
	}

	if sawID != "someone-else" {
		t.Fatalf("worker saw id %q", sawID)
	}
}
