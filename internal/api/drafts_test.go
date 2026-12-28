package api

import (
	"bytes"
	"encoding/json"
	"errors"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/mail"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"velo/internal/compose"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// This file tests the drafts and uploads endpoints (024, plan §5): upload shape
// and cap, draft save validation and error mapping, read ownership, and discard.

// draftTestAccounts returns fake accounts backed by a fresh temp dir, so the
// upload endpoint has somewhere to write.
func draftTestAccounts(t *testing.T) *fakeAccounts {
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
	accounts.settings.SenderName = "Ann Lee"

	return accounts
}

// addrForDraftTest builds a test address from parts.
func addrForDraftTest(local string) string { return local + "@" + "example.test" }

// draftExec is a scripted worker exec that answers draft jobs from a map keyed by
// job kind, so the API tests never touch a mail server.
func draftExec(save func(*worker.DraftSave) worker.JobResult,
	discard func(worker.DraftIdentity) worker.JobResult,
	read func(int64) worker.JobResult) func(*worker.Job) worker.JobResult {
	return func(j *worker.Job) worker.JobResult {
		switch j.Kind {
		case worker.JobDraftSave:
			return save(j.Draft)
		case worker.JobDraftDiscard:
			return discard(j.DraftClaim)
		case worker.JobDraftRead:
			return read(j.MessageID)
		default:
			return worker.JobResult{}
		}
	}
}

// draftServer builds an API test server whose workers answer draft jobs via exec.
func draftServer(t *testing.T, accounts *fakeAccounts, exec func(*worker.Job) worker.JobResult) http.Handler {
	t.Helper()

	workers := &fakeWorkers{exec: exec}

	return newTestServer(Deps{
		Auth:           &fakeAuth{userID: 42},
		Accounts:       accounts,
		Workers:        workers,
		UploadMaxBytes: 2048,
		Rand:           strings.NewReader(strings.Repeat("\x01", 64)),
	})
}

// draftSaveBody builds a PUT body with the given fields.
func draftSaveBody() map[string]any {
	return map[string]any{
		"to":      []map[string]string{{"name": "Bob", "addr": addrForDraftTest("bob")}},
		"subject": "Hello",
		"body":    map[string]any{"html": "<p>Hi</p>"},
		"full":    true,
	}
}

// encodeJSON marshals v and fails the test on error.
func encodeJSON(t *testing.T, v any) string {
	t.Helper()

	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatalf("marshal: %v", err)
	}

	return string(raw)
}

// multipartBody builds a one-file multipart body with the given filename and
// content.
func multipartBody(t *testing.T, filename string, data []byte) (string, string) {
	t.Helper()

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	part, err := mw.CreateFormFile("file", filename)
	if err != nil {
		t.Fatalf("CreateFormFile: %v", err)
	}

	if _, err := part.Write(data); err != nil {
		t.Fatalf("write part: %v", err)
	}

	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	return buf.String(), mw.FormDataContentType()
}

// TestUploadEndpoint proves POST /api/uploads stores one file and returns its id,
// name, size and type, and that the bytes land in the user's uploads/ (024).
func TestUploadEndpoint(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	h := draftServer(t, accounts, nil)

	body, ct := multipartBody(t, "notes.txt", []byte("some notes"))

	headers := mutationHeaders()
	headers["Content-Type"] = ct
	headers["Cookie"] = "velo_session=" + testSessionValue

	rec := do(t, h, http.MethodPost, "/api/uploads", strings.NewReader(body), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got uploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.UploadID == "" || got.Name != "notes.txt" || got.Size != int64(len("some notes")) {
		t.Errorf("upload = %+v, want id, notes.txt, %d bytes", got, len("some notes"))
	}

	if got.Type == "" {
		t.Errorf("type = %q, want a content type (CreateFormFile sends application/octet-stream)", got.Type)
	}

	// The bytes are on disk under this user's uploads/.
	uploaded, data, err := accounts.paths.LoadUpload(accounts.user.Key.Hash(), got.UploadID)
	if err != nil {
		t.Fatalf("LoadUpload: %v", err)
	}

	if string(data) != "some notes" || uploaded.Name != "notes.txt" {
		t.Errorf("stored upload = %+v / %q", uploaded, data)
	}
}

// TestUploadEndpointRejectsOverCap proves a file larger than the injected cap is a
// 413, not the 1 MiB JSON cap (024, plan §4).
func TestUploadEndpointRejectsOverCap(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	h := draftServer(t, accounts, nil)

	body, ct := multipartBody(t, "big.bin", bytes.Repeat([]byte("x"), 4096))

	headers := mutationHeaders()
	headers["Content-Type"] = ct
	headers["Cookie"] = "velo_session=" + testSessionValue

	rec := do(t, h, http.MethodPost, "/api/uploads", strings.NewReader(body), headers)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413; body = %s", rec.Code, rec.Body.String())
	}
}

// TestUploadEndpointCapBoundary proves the cap is the per-file limit, not the
// whole multipart body: a file of exactly the cap size uploads even though the
// envelope pushes the request past it (024 review note 1).
func TestUploadEndpointCapBoundary(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	h := draftServer(t, accounts, nil)

	// The injected cap is 2048; send exactly that many bytes.
	body, ct := multipartBody(t, "exact.bin", bytes.Repeat([]byte("x"), 2048))

	headers := mutationHeaders()
	headers["Content-Type"] = ct
	headers["Cookie"] = "velo_session=" + testSessionValue

	rec := do(t, h, http.MethodPost, "/api/uploads", strings.NewReader(body), headers)
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (a file at the cap must fit); body = %s", rec.Code, rec.Body.String())
	}

	var got uploadResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Size != 2048 {
		t.Errorf("size = %d, want 2048", got.Size)
	}

	// One byte over the cap is refused.
	body, ct = multipartBody(t, "over.bin", bytes.Repeat([]byte("x"), 2049))

	headers["Content-Type"] = ct

	rec = do(t, h, http.MethodPost, "/api/uploads", strings.NewReader(body), headers)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413 one byte over the cap; body = %s", rec.Code, rec.Body.String())
	}
}

// TestUploadEndpointRequiresCSRF proves the upload is a protected write.
func TestUploadEndpointRequiresCSRF(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	h := draftServer(t, accounts, nil)

	body, ct := multipartBody(t, "notes.txt", []byte("x"))

	rec := do(t, h, http.MethodPost, "/api/uploads", strings.NewReader(body), map[string]string{
		"Content-Type": ct,
		"Cookie":       "velo_session=" + testSessionValue,
	})
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403 without X-Velo/Origin", rec.Code)
	}
}

// TestUploadEndpointRejectsTwoFiles proves more than one file is refused.
func TestUploadEndpointRejectsTwoFiles(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	h := draftServer(t, accounts, nil)

	var buf bytes.Buffer
	mw := multipart.NewWriter(&buf)

	for _, name := range []string{"a.txt", "b.txt"} {
		part, err := mw.CreateFormFile("file", name)
		if err != nil {
			t.Fatalf("CreateFormFile: %v", err)
		}

		_, _ = part.Write([]byte("x"))
	}

	_ = mw.Close()

	headers := mutationHeaders()
	headers["Content-Type"] = mw.FormDataContentType()
	headers["Cookie"] = "velo_session=" + testSessionValue

	rec := do(t, h, http.MethodPost, "/api/uploads", &buf, headers)
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 for two files; body = %s", rec.Code, rec.Body.String())
	}
}

// TestDraftSaveValidation proves a malformed body, bad key and bad recipient are
// 400 invalid_request with no worker work (024, plan §4).
func TestDraftSaveValidation(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		key  string
		body string
	}{
		{name: "bad_json", key: "k1", body: "{not json"},
		{name: "bad_recipient", key: "k1", body: encodeJSON(t, map[string]any{
			"to":   []map[string]string{{"addr": "not an address"}},
			"body": map[string]any{"html": "<p>x</p>"},
		})},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			accounts := draftTestAccounts(t)
			h := draftServer(t, accounts, func(*worker.Job) worker.JobResult {
				t.Error("worker ran for an invalid request")

				return worker.JobResult{}
			})

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/"+c.key, c.body, mutationHeaders())
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}

			if !strings.Contains(rec.Body.String(), "invalid_request") {
				t.Errorf("body = %s, want invalid_request", rec.Body.String())
			}
		})
	}

	t.Run("bad_key", func(t *testing.T) {
		t.Parallel()

		accounts := draftTestAccounts(t)
		h := draftServer(t, accounts, func(*worker.Job) worker.JobResult {
			t.Error("worker ran for a bad key")

			return worker.JobResult{}
		})

		// A key with a separator is refused before any work.
		rec := authedRequest(t, h, http.MethodPut, "/api/drafts/"+strings.Repeat("a", 200), encodeJSON(t, draftSaveBody()), mutationHeaders())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400 for an over-long key", rec.Code)
		}
	})
}

// TestDraftSaveReturnsIdentity proves a successful save returns the identity the
// next save must send, with the omit/duplicate flags (024).
func TestDraftSaveReturnsIdentity(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)

	h := draftServer(t, accounts, draftExec(
		func(d *worker.DraftSave) worker.JobResult {
			// From is filled from the account + settings, never the client.
			if d.Message.From.Addr != accounts.user.Key.Username || d.Message.From.Name != "Ann Lee" {
				t.Errorf("From = %+v, want the account address and sender name", d.Message.From)
			}

			return worker.JobResult{Draft: &worker.DraftResult{
				UID: 7, UIDValidity: 9, MessageID: "draft@example.test", OmittedAttachments: true,
			}}
		},
		func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
		func(int64) worker.JobResult { return worker.JobResult{} },
	))

	rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got draftSaveResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Draft.UID != 7 || got.Draft.UIDValidity != 9 || got.Draft.MessageID != "draft@example.test" {
		t.Errorf("identity = %+v", got.Draft)
	}

	if !got.Draft.OmittedAttachments {
		t.Errorf("OmittedAttachments = false, want true")
	}
}

// TestDraftSaveErrorMapping proves worker sentinels map onto the closed codes: a
// too-large build is 413 with the numbers, a server failure opaque 502 (024).
func TestDraftSaveErrorMapping(t *testing.T) {
	t.Parallel()

	tooLarge := worker.JobResult{Err: &compose.ErrTooLarge{Scope: "attachment_mb", Limit: 1024, Actual: 4096}}
	serverErr := worker.JobResult{Err: worker.ErrMailServer}
	missingUpload := worker.JobResult{Err: worker.ErrDraftUploadMissing}
	badID := worker.JobResult{Err: compose.ErrBadMessageID}
	// A From whose domain would mint an unreadable Message-ID is the account's
	// problem, not a mail-server failure, so it stays a 400 (024 review B5).
	unmintable := worker.JobResult{Err: compose.ErrUnmintableID}

	cases := []struct {
		name string
		res  worker.JobResult
		want int
		code string
	}{
		{name: "too_large", res: tooLarge, want: http.StatusRequestEntityTooLarge, code: "too_large"},
		{name: "server_error", res: serverErr, want: http.StatusBadGateway, code: "mail_server_error"},
		{name: "missing_upload", res: missingUpload, want: http.StatusBadRequest, code: "invalid_request"},
		{name: "bad_message_id", res: badID, want: http.StatusBadRequest, code: "invalid_request"},
		{name: "unmintable_from", res: unmintable, want: http.StatusBadRequest, code: "invalid_request"},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			h := draftServer(t, draftTestAccounts(t), func(*worker.Job) worker.JobResult { return c.res })

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
			if rec.Code != c.want {
				t.Fatalf("status = %d, want %d; body = %s", rec.Code, c.want, rec.Body.String())
			}

			if !strings.Contains(rec.Body.String(), c.code) {
				t.Errorf("body = %s, want code %q", rec.Body.String(), c.code)
			}
		})
	}
}

// TestDraftReadOwnership proves a parse-back of an id that is not the user's draft
// is a 404 (P4).
func TestDraftReadOwnership(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		res  worker.JobResult
	}{
		{name: "foreign_id", res: worker.JobResult{Err: worker.ErrDraftNotFound}},
		{name: "no_parsed", res: worker.JobResult{}},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			h := draftServer(t, draftTestAccounts(t), func(*worker.Job) worker.JobResult { return c.res })

			rec := authedRequest(t, h, http.MethodGet, "/api/drafts/7", "", nil)
			if rec.Code != http.StatusNotFound {
				t.Fatalf("status = %d, want 404; body = %s", rec.Code, rec.Body.String())
			}
		})
	}
}

// TestDraftParseReturnsComposeState proves a parse-back returns the compose state
// and attachment refs (024).
func TestDraftParseReturnsComposeState(t *testing.T) {
	t.Parallel()

	parsed := &compose.ParsedDraft{
		Message: compose.Message{
			MessageID: "draft@example.test",
			To:        []compose.Address{{Name: "Bob", Addr: addrForDraftTest("bob")}},
			Subject:   "Hello",
			Body:      compose.Body{HTML: "<p>Hi</p>"},
		},
		Attachments: []compose.ParsedAttachment{{Part: "2", Filename: "notes.txt", ContentType: "text/plain", Size: 5}},
	}

	h := draftServer(t, draftTestAccounts(t), func(*worker.Job) worker.JobResult {
		return worker.JobResult{Draft: &worker.DraftResult{
			UID: 7, UIDValidity: 9, MessageID: parsed.Message.MessageID, Parsed: parsed,
		}}
	})

	rec := authedRequest(t, h, http.MethodGet, "/api/drafts/7", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var got draftParseResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.MessageID != "draft@example.test" || got.Subject != "Hello" {
		t.Errorf("parsed = %+v", got)
	}

	if len(got.Attachments) != 1 || got.Attachments[0].Part != "2" || got.Attachments[0].Name != "notes.txt" {
		t.Errorf("attachments = %+v, want the part ref", got.Attachments)
	}

	if got.UID != 7 || got.UIDValidity != 9 {
		t.Errorf("identity = uid %d / validity %d, want 7 / 9", got.UID, got.UIDValidity)
	}
}

// TestDraftDiscard proves DELETE discards the claimed copy and is a 204 (024).
func TestDraftDiscard(t *testing.T) {
	t.Parallel()

	seenCh := make(chan worker.DraftIdentity, 1)
	block := make(chan struct{})
	var release sync.Once
	releaseBlock := func() { release.Do(func() { close(block) }) }
	t.Cleanup(releaseBlock)

	h := draftServer(t, draftTestAccounts(t), draftExec(
		func(*worker.DraftSave) worker.JobResult { return worker.JobResult{} },
		func(claim worker.DraftIdentity) worker.JobResult {
			<-block
			seenCh <- claim

			return worker.JobResult{Draft: &worker.DraftResult{}}
		},
		func(int64) worker.JobResult { return worker.JobResult{} },
	))

	body := encodeJSON(t, map[string]any{"uid": 12, "uidValidity": 34, "messageId": "draft@example.test"})

	// The response must arrive while the worker is still blocked on the delete;
	// a synchronous regression fails the Await deadline instead of hanging.
	recCh := make(chan *httptest.ResponseRecorder, 1)
	go func() {
		recCh <- authedRequest(t, h, http.MethodDelete, "/api/drafts/k1", body, mutationHeaders())
	}()

	rec := testsupport.Await(t, recCh, testsupport.DefaultTimeout)
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204; body = %s", rec.Code, rec.Body.String())
	}

	releaseBlock()
	seen := testsupport.Await(t, seenCh, testsupport.DefaultTimeout)

	if seen.UID != 12 || seen.UIDValidity != 34 || seen.MessageID != "draft@example.test" {
		t.Errorf("discard claim = %+v", seen)
	}
}

// TestDraftSaveFromUsesSenderAddress proves the From the worker sees is the
// sending address from Settings when one is set, and the IMAP login when it is
// blank, with the sender name either way. A relay such as SES authorizes the
// identity mail is sent as, which need not be the login.
func TestDraftSaveFromUsesSenderAddress(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name          string
		senderAddress string
		want          string
	}{
		{name: "set", senderAddress: "ann@relay." + "example.test", want: "ann@relay." + "example.test"},
		{name: "blank_falls_back_to_login", senderAddress: "", want: addrForDraftTest("ann")},
	}

	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			accounts := draftTestAccounts(t)
			accounts.settings.SenderAddress = c.senderAddress

			var from compose.Address

			h := draftServer(t, accounts, draftExec(
				func(d *worker.DraftSave) worker.JobResult {
					from = d.Message.From

					return worker.JobResult{Draft: &worker.DraftResult{}}
				},
				func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
				func(int64) worker.JobResult { return worker.JobResult{} },
			))

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			if from.Addr != c.want || from.Name != "Ann Lee" {
				t.Errorf("worker From = %+v, want %q named Ann Lee", from, c.want)
			}
		})
	}
}

// TestDraftSaveSenderAddressSurvivesUnusableLogin proves a sending address makes
// a draft possible when the IMAP login is not an address at all (a bare username
// or an IAM-style login), which is the case the setting exists for.
func TestDraftSaveSenderAddressSurvivesUnusableLogin(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	accounts.user.Key.Username = "not-an-address"
	accounts.settings.SenderAddress = addrForDraftTest("ann")

	var from compose.Address

	h := draftServer(t, accounts, draftExec(
		func(d *worker.DraftSave) worker.JobResult {
			from = d.Message.From

			return worker.JobResult{Draft: &worker.DraftResult{}}
		},
		func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
		func(int64) worker.JobResult { return worker.JobResult{} },
	))

	rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if from.Addr != addrForDraftTest("ann") {
		t.Errorf("worker From = %q, want the sending address", from.Addr)
	}
}

// TestDraftSaveRefusesNoFrom proves a session with no valid account address cannot
// save (P4: the SPA cannot supply From).
func TestDraftSaveRefusesNoFrom(t *testing.T) {
	t.Parallel()

	accounts := draftTestAccounts(t)
	accounts.user.Key.Username = "not-an-address"

	h := draftServer(t, accounts, func(*worker.Job) worker.JobResult {
		t.Error("worker ran with no valid From")

		return worker.JobResult{}
	})

	rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
}

// TestDraftSaveNormalizesMessageID proves a bracketed or padded client Message-ID
// is trimmed before it reaches the worker, so the next save replaces rather than
// duplicating (024 review B2). compose writes the id inside angle brackets, so a
// verbatim bracketed id nests them and the verified delete never matches.
func TestDraftSaveNormalizesMessageID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		sent string
		want string
	}{
		{name: "bare", sent: "draft@" + "example.test", want: "draft@" + "example.test"},
		{name: "bracketed", sent: "<draft@" + "example.test>", want: "draft@" + "example.test"},
		{name: "padded_bracketed", sent: "  <draft@" + "example.test> ", want: "draft@" + "example.test"},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			var seen string

			h := draftServer(t, draftTestAccounts(t), draftExec(
				func(d *worker.DraftSave) worker.JobResult {
					seen = d.MessageID

					if d.Message.MessageID != c.want {
						t.Errorf("Message.MessageID = %q, want %q", d.Message.MessageID, c.want)
					}

					return worker.JobResult{Draft: &worker.DraftResult{MessageID: c.want}}
				},
				func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
				func(int64) worker.JobResult { return worker.JobResult{} },
			))

			body := draftSaveBody()
			body["messageId"] = c.sent

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			if seen != c.want {
				t.Errorf("worker MessageID = %q, want the trimmed %q", seen, c.want)
			}

			var got draftSaveResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if got.Draft.MessageID != c.want {
				t.Errorf("reply MessageID = %q, want %q", got.Draft.MessageID, c.want)
			}
		})
	}
}

// TestDraftSaveNormalizesReplaceMessageID proves the claim's Message-ID is
// normalized the same way, so a bracketed claim still matches the server's id
// instead of always reporting a duplicate (024 review B2).
func TestDraftSaveNormalizesReplaceMessageID(t *testing.T) {
	t.Parallel()

	var seen worker.DraftIdentity
	h := draftServer(t, draftTestAccounts(t), draftExec(
		func(d *worker.DraftSave) worker.JobResult {
			seen = d.Replace

			return worker.JobResult{Draft: &worker.DraftResult{}}
		},
		func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
		func(int64) worker.JobResult { return worker.JobResult{} },
	))

	body := draftSaveBody()
	body["messageId"] = "<draft@" + "example.test>"
	body["replace"] = map[string]any{
		"uid": 3, "uidValidity": 44, "messageId": "<draft@" + "example.test>",
	}

	rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if seen.MessageID != "draft@"+"example.test" {
		t.Errorf("replace MessageID = %q, want the trimmed id", seen.MessageID)
	}

	if seen.UID != 3 || seen.UIDValidity != 44 {
		t.Errorf("replace identity = %+v, want uid 3 and uidValidity 44", seen)
	}
}

// TestDraftSaveRejectsJunkMessageID proves a value that is not a plausible
// local@domain is a 400 invalid_request with no worker work, rather than an
// opaque 502 or a draft whose id no client can parse (024 review B2).
func TestDraftSaveRejectsJunkMessageID(t *testing.T) {
	t.Parallel()

	junk := []string{
		"no-at-sign",
		"@example.test",
		"local@",
		"a@b@c",
		"loc al@example.test",
		"hdr@example.test\r\nX-Injected: yes",
		"<>",
		// The relaxed rule (024 review B4) accepts IDN domains, so the
		// header-breaking, quote and over-long cases are pinned explicitly.
		"a@b\"c",
		"a@b\\c",
		"a@b\tc",
		"a@b\rc",
		// C1 controls and the Unicode separators and format characters are one
		// atom-wise incompatible too: each would let the header fold or make the
		// id unreadable (024 review B5, non-blocking note 1).
		"a@b\u0085c",
		"a@b\u009fc",
		"a@b\u00a0c",
		"a@b\u2028c",
		"a@b\u2029c",
		"a@b\u202ec",
		"a@b\ufeffc",
		strings.Repeat("a", compose.MaxMessageIDLen) + "@" + "example.test",
		// The RFC 5322 specials end go-message's atom early, so an id carrying one
		// outside a literal was accepted, written, and then read back empty: the
		// verified delete took the conflict path and every autosave appended
		// another copy (024 review B6). Both parts are pinned.
		"a(b)" + "@" + "example.test",
		"a)" + "@" + "example.test",
		"a," + "@" + "example.test",
		"a:" + "@" + "example.test",
		"a;" + "@" + "example.test",
		"a[" + "@" + "example.test",
		"a]b" + "@" + "example.test",
		"draft" + "@" + "b(c",
		"draft" + "@" + "b,c",
		"draft" + "@" + "b:c",
		"draft" + "@" + "b;c",
		"draft" + "@" + "b[c",
		"draft" + "@" + "b]c",
		// A literal must be the whole domain, so a bracket in the middle is not a
		// literal and the parser stops at it.
		"draft" + "@" + "[b]c",
	}

	for _, id := range junk {
		id := id

		t.Run(id, func(t *testing.T) {
			t.Parallel()

			h := draftServer(t, draftTestAccounts(t), func(*worker.Job) worker.JobResult {
				t.Error("worker ran for a junk Message-ID")

				return worker.JobResult{}
			})

			body := draftSaveBody()
			body["messageId"] = id

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
			}

			if !strings.Contains(rec.Body.String(), "invalid_request") {
				t.Errorf("body = %s, want invalid_request", rec.Body.String())
			}
		})
	}
}

// TestDraftDiscardRejectsJunkMessageID proves a discard claim's Message-ID is
// held to the same rule (024 review B2).
func TestDraftDiscardRejectsJunkMessageID(t *testing.T) {
	t.Parallel()

	h := draftServer(t, draftTestAccounts(t), func(*worker.Job) worker.JobResult {
		t.Error("worker ran for a junk claim")

		return worker.JobResult{}
	})

	body := encodeJSON(t, map[string]any{"uid": 1, "messageId": "no-at-sign"})

	rec := authedRequest(t, h, http.MethodDelete, "/api/drafts/k1", body, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}
}

// TestDraftSaveAcceptsServerMintedMessageID proves the validator accepts the ids
// the server itself mints, so a draft whose From has a single-label host or an
// internationalized domain can be saved more than once (024 review B4). It mints
// the id the way the worker does — compose.Build with the account's From — then
// echoes it in a second save, which a dotted-ASCII-only rule refused with a 400,
// leaving the draft write-once (400 on every autosave, or a duplicate per
// autosave if the SPA dropped the id).
func TestDraftSaveAcceptsServerMintedMessageID(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		from   string
		domain string
	}{
		{name: "single_label", from: "ann@" + "mailhost", domain: "mailhost"},
		{name: "idn", from: "ann@" + "bücher.example", domain: "bücher.example"},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			accounts := draftTestAccounts(t)
			accounts.user.Key.Username = c.from

			// One IDSource shared across both saves, as the worker's is, and a
			// scripted worker that builds through compose, so save #1 mints exactly
			// the id production would and save #2 must accept the echoed one.
			ids := compose.NewIDs(strings.NewReader(strings.Repeat("\x02", 256)))

			// The ids each save carried, in order, so the second save is proved to
			// have been accepted with the id the first one returned.
			var seen []string

			exec := draftExec(
				func(d *worker.DraftSave) worker.JobResult {
					seen = append(seen, d.MessageID)

					built, err := compose.Build(d.Message, compose.Options{
						Now: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), IDs: ids, IncludeBcc: true,
					})
					if err != nil {
						t.Errorf("compose.Build: %v", err)

						return worker.JobResult{}
					}

					return worker.JobResult{Draft: &worker.DraftResult{
						UID: 1, UIDValidity: 7, MessageID: built.MessageID,
					}}
				},
				func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
				func(int64) worker.JobResult { return worker.JobResult{} },
			)

			h := draftServer(t, accounts, exec)

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
			if rec.Code != http.StatusOK {
				t.Fatalf("first save status = %d, body = %s", rec.Code, rec.Body.String())
			}

			var first draftSaveResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &first); err != nil {
				t.Fatalf("decode first: %v", err)
			}

			if want := "@" + c.domain; !strings.HasSuffix(first.Draft.MessageID, want) {
				t.Fatalf("minted MessageID = %q, want a %q domain", first.Draft.MessageID, want)
			}

			// The §12.1 flow: echo the id the save returned.
			body := draftSaveBody()
			body["messageId"] = first.Draft.MessageID
			body["replace"] = map[string]any{
				"uid": first.Draft.UID, "uidValidity": first.Draft.UIDValidity,
				"messageId": first.Draft.MessageID,
			}

			rec = authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
			if rec.Code != http.StatusOK {
				t.Fatalf("second save status = %d, want 200; body = %s", rec.Code, rec.Body.String())
			}

			var second draftSaveResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &second); err != nil {
				t.Fatalf("decode second: %v", err)
			}

			if second.Draft.MessageID != first.Draft.MessageID {
				t.Errorf("second MessageID = %q, want the first save's %q",
					second.Draft.MessageID, first.Draft.MessageID)
			}

			if len(seen) != 2 {
				t.Fatalf("worker ran %d saves, want 2", len(seen))
			}

			if seen[0] != "" {
				t.Errorf("first save carried MessageID %q, want empty (mint)", seen[0])
			}

			if seen[1] != first.Draft.MessageID {
				t.Errorf("second save carried MessageID %q, want the echoed %q",
					seen[1], first.Draft.MessageID)
			}
		})
	}
}

// TestDraftSaveNormalizesFromAddress proves the From the worker sees is the
// mailbox net/mail parses back, not the raw account string: a leading space or an
// inner tab would otherwise make compose mint "<token>@ from" — a Message-ID the
// validator must refuse and no client can match (024 review B4).
func TestDraftSaveNormalizesFromAddress(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		username string
		want     string
	}{
		{name: "surrounding_space", username: "  " + "ann@mailhost" + " ", want: "ann@" + "mailhost"},
		{name: "inner_tab", username: "ann@" + "\t" + "mailhost", want: "ann@" + "mailhost"},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			accounts := draftTestAccounts(t)
			accounts.user.Key.Username = c.username

			var from compose.Address

			h := draftServer(t, accounts, draftExec(
				func(d *worker.DraftSave) worker.JobResult {
					from = d.Message.From

					return worker.JobResult{Draft: &worker.DraftResult{}}
				},
				func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
				func(int64) worker.JobResult { return worker.JobResult{} },
			))

			rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			if from.Addr != c.want {
				t.Errorf("worker From = %q, want the normalized %q", from.Addr, c.want)
			}
		})
	}
}

// TestDraftSaveMessageIDBoundIsRoundTrip proves the accepted Message-ID length is
// derived from the header rather than picked: an id at compose.MaxMessageIDLen
// passes the validator, survives compose.Build → compose.ParseDraft, and is
// accepted on a second save; one octet over is a 400. Testing plausibleMessageID
// alone is what let 024 review B5 ship — the validator accepted ids the writer
// folded. The API has no bound of its own: compose owns the number and the rule.
func TestDraftSaveMessageIDBoundIsRoundTrip(t *testing.T) {
	t.Parallel()

	const suffix = "@" + "example.test"

	atMax := strings.Repeat("a", compose.MaxMessageIDLen-len(suffix)) + suffix

	// The id at the bound must be readable back by the parser the worker's
	// verified delete runs (go-message's Message-ID accessor via ParseDraft).
	built, err := compose.Build(compose.Message{
		From:      compose.Address{Addr: addrForDraftTest("ann")},
		To:        []compose.Address{{Addr: addrForDraftTest("bob")}},
		Subject:   "Hello",
		Body:      compose.Body{HTML: "<p>Hi</p>"},
		MessageID: atMax,
	}, compose.Options{
		Now:        time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
		IDs:        compose.NewIDs(strings.NewReader(strings.Repeat("\x03", 64))),
		IncludeBcc: true,
	})
	if err != nil {
		t.Fatalf("compose.Build(id at the bound) = %v, want it accepted", err)
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatalf("compose.ParseDraft: %v", err)
	}

	if parsed.Message.MessageID != atMax {
		t.Fatalf("parsed MessageID is %d octets, want the %d-octet id back",
			len(parsed.Message.MessageID), len(atMax))
	}

	// Through the handler: the save at the bound is accepted and the echoed id
	// is accepted again (the §12.1 second save), while one octet over is 400.
	var seen []string

	h := draftServer(t, draftTestAccounts(t), draftExec(
		func(d *worker.DraftSave) worker.JobResult {
			seen = append(seen, d.MessageID)

			return worker.JobResult{Draft: &worker.DraftResult{MessageID: d.MessageID}}
		},
		func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
		func(int64) worker.JobResult { return worker.JobResult{} },
	))

	for i := 0; i < 2; i++ {
		body := draftSaveBody()
		body["messageId"] = atMax

		rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
		if rec.Code != http.StatusOK {
			t.Fatalf("save #%d at the bound status = %d, body = %s", i+1, rec.Code, rec.Body.String())
		}
	}

	if len(seen) != 2 || seen[0] != atMax || seen[1] != atMax {
		t.Fatalf("worker saw ids %v, want the at-bound id twice", lens(seen))
	}

	over := strings.Repeat("a", compose.MaxMessageIDLen-len(suffix)+1) + suffix

	body := draftSaveBody()
	body["messageId"] = over

	rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("save one octet over the bound status = %d, want 400; body = %s", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), "invalid_request") {
		t.Errorf("body = %s, want invalid_request", rec.Body.String())
	}
}

// TestDraftSaveAcceptedMessageIDsRoundTrip is the reverse direction the earlier
// tests lacked, and the reason 024 review B6 shipped: they only swept ids the
// server *mints*, so an id the validator accepted but the header parser could not
// re-read ("a(b)@example.test") was never exercised. Every id in the table here is
// one the validator accepts; each must survive compose.Build → compose.ParseDraft
// unchanged and be accepted twice by the handler, because that is exactly what
// the §12.1 second save does with the echoed id.
//
// The address-literal rows are the B4 guard: a literal From mints
// "<token>@[127.0.0.1]", so the specials inside the brackets must stay legal.
func TestDraftSaveAcceptedMessageIDsRoundTrip(t *testing.T) {
	t.Parallel()

	accepted := []string{
		"draft@" + "example.test",
		"draft@" + "mailhost",
		"draft@" + "bücher.example",
		"draft@" + "例え.テスト",
		"draft@" + "[127.0.0.1]",
		"draft@" + "[IPv6:::1]",
		"a.b@" + "c.d",
		"a!b#c$d%e&f'g*h+i-j@" + "k.example",
		"a/b=c?d^e_f`g{h}i|j~k@" + "l.example",
	}

	for _, id := range accepted {
		id := id

		t.Run(id, func(t *testing.T) {
			t.Parallel()

			if !plausibleMessageID(id) {
				t.Fatalf("validator refuses %q, which the writer can carry", id)
			}

			built, err := compose.Build(compose.Message{
				From:      compose.Address{Addr: addrForDraftTest("ann")},
				To:        []compose.Address{{Addr: addrForDraftTest("bob")}},
				Subject:   "Hello",
				Body:      compose.Body{HTML: "<p>Hi</p>"},
				MessageID: id,
			}, compose.Options{
				Now:        time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC),
				IDs:        compose.NewIDs(strings.NewReader(strings.Repeat("\x05", 64))),
				IncludeBcc: true,
			})
			if err != nil {
				t.Fatalf("compose.Build(%q) = %v, want it accepted", id, err)
			}

			parsed, err := compose.ParseDraft(built.Raw)
			if err != nil {
				t.Fatalf("compose.ParseDraft: %v", err)
			}

			if parsed.Message.MessageID != id {
				t.Fatalf("id %q parsed back as %q", id, parsed.Message.MessageID)
			}

			// Through the handler, twice: the first save accepts it and the echoed
			// second save must be accepted too, or the draft is write-once.
			var seen []string

			h := draftServer(t, draftTestAccounts(t), draftExec(
				func(d *worker.DraftSave) worker.JobResult {
					seen = append(seen, d.MessageID)

					return worker.JobResult{Draft: &worker.DraftResult{MessageID: d.MessageID}}
				},
				func(worker.DraftIdentity) worker.JobResult { return worker.JobResult{} },
				func(int64) worker.JobResult { return worker.JobResult{} },
			))

			for i := 0; i < 2; i++ {
				body := draftSaveBody()
				body["messageId"] = id

				rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, body), mutationHeaders())
				if rec.Code != http.StatusOK {
					t.Fatalf("save #%d status = %d, body = %s", i+1, rec.Code, rec.Body.String())
				}
			}

			if len(seen) != 2 || seen[0] != id || seen[1] != id {
				t.Fatalf("worker saw ids %v, want (id=None) %q", seen, id)
			}
		})
	}
}

// lens maps a list of ids to their lengths, so a failure message about
// near-1000-octet ids stays readable.
func lens(ids []string) []int {
	out := make([]int, 0, len(ids))

	for _, id := range ids {
		out = append(out, len(id))
	}

	return out
}

// TestDraftMessageIDValidatorAgreesWithBuild sweeps the From forms net/mail
// accepts through the real production path and asserts the two halves of the id
// rule never disagree (024 review B4 + B5): every id the worker mints passes the
// API validator and round-trips through compose.ParseDraft, or Build refuses the
// account address outright. The failure this guards is the one both reviews
// found — a rule in the validator that the writer does not obey (B4 refused what
// the server minted; B5 accepted what the reader could not carry). The reverse
// direction — every id the validator *accepts* is written and read back — is
// TestDraftSaveAcceptedMessageIDsRoundTrip, because a sweep of minted ids alone
// is exactly how the specials slipped through (024 review B6).
func TestDraftMessageIDValidatorAgreesWithBuild(t *testing.T) {
	t.Parallel()

	froms := []string{
		addrForDraftTest("ann"),
		"ann@" + "mailhost",
		"ann@" + "bücher.example",
		"ann@" + "[127.0.0.1]",
		// Go 1.26 and 1.27 disagree on whether an RFC 5322 IPv6 literal keeps
		// the "IPv6:" prefix; the IPv4-mapped form is accepted by both.
		"ann@" + "[::ffff:127.0.0.1]",
		`"a b"@` + "example.test",
		`"a@b c"@` + "example.test",
		"ann@" + "localhost",
		"ann@" + "例え.テスト",
		`"x"@` + "solohost",
		// A domain carrying a separator or format character no longer mints: the
		// id it would produce is one the validator must refuse.
		"ann@" + "\u00a0" + "example.test",
		"ann@" + "\u202e" + "example.test",
		// A very long but header-safe domain mints an id that still fits.
		"ann@" + strings.Repeat("d", compose.MaxMintingDomainLen-5) + ".tst",
	}

	ids := compose.NewIDs(strings.NewReader(strings.Repeat("\x04", 4096)))

	for _, raw := range froms {
		raw := raw

		t.Run(strconv.QuoteToASCII(raw), func(t *testing.T) {
			t.Parallel()

			// Normalize the way the handler does, then build exactly as the worker
			// does, so the sweep exercises the production From path.
			parsed, err := mail.ParseAddress((&mail.Address{Name: "Ann Lee", Address: raw}).String())
			if err != nil {
				// Every row above is a mailbox net/mail accepts; a refusal means
				// the row changed shape, not that the row is an odd input to
				// skip past (024 review non-blocking note 1).
				t.Fatalf("net/mail refuses the fixed row %q: %v", raw, err)
			}

			built, berr := compose.Build(compose.Message{
				From:    compose.Address{Name: "Ann Lee", Addr: parsed.Address},
				To:      []compose.Address{{Addr: addrForDraftTest("bob")}},
				Subject: "Hello",
				Body:    compose.Body{HTML: "<p>Hi</p>"},
			}, compose.Options{Now: time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC), IDs: ids, IncludeBcc: true})
			if berr != nil {
				// Refusing the account address is the only acceptable alternative:
				// it must never be the "minted something unreadable" error, which
				// would mean the minting guard let it through.
				if !errors.Is(berr, compose.ErrUnmintableID) {
					t.Fatalf("Build(from %q) = %v, want success or ErrUnmintableID", raw, berr)
				}

				// And the API must classify the worker's refusal as a bad account
				// address, not an opaque server error.
				h := draftServer(t, draftTestAccounts(t), func(*worker.Job) worker.JobResult {
					return worker.JobResult{Err: berr}
				})

				rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", encodeJSON(t, draftSaveBody()), mutationHeaders())
				if rec.Code != http.StatusBadRequest {
					t.Fatalf("save with unmintable From status = %d, want 400; body = %s", rec.Code, rec.Body.String())
				}

				if !strings.Contains(rec.Body.String(), "invalid_request") {
					t.Errorf("body = %s, want invalid_request", rec.Body.String())
				}

				return
			}

			if !plausibleMessageID(built.MessageID) {
				t.Fatalf("minted id %q is refused by the validator", built.MessageID)
			}

			back, perr := compose.ParseDraft(built.Raw)
			if perr != nil {
				t.Fatalf("ParseDraft: %v", perr)
			}

			if back.Message.MessageID != built.MessageID {
				t.Fatalf("minted id %q did not round-trip (got %q)", built.MessageID, back.Message.MessageID)
			}
		})
	}
}

// TestDraftParsePassesMessageID proves the row's Message-ID reaches the worker,
// which needs it to open a draft whose row is stale.
func TestDraftParsePassesMessageID(t *testing.T) {
	t.Parallel()

	got := make(chan string, 1)
	h := draftServer(t, draftTestAccounts(t), func(j *worker.Job) worker.JobResult {
		got <- j.DraftClaim.MessageID

		return worker.JobResult{Err: worker.ErrDraftNotFound}
	})

	authedRequest(t, h, http.MethodGet, "/api/drafts/7?messageId="+url.QueryEscape("<a+b@example.test>"), "", nil)

	if id := <-got; id != "a+b@example.test" {
		t.Errorf("job Message-ID = %q, want a+b@example.test", id)
	}
}
