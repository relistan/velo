package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/hexops/autogold/v2"

	"velo/internal/store"
	"velo/internal/worker"
)

// The drafts and uploads golden files (024, TESTING §5.3, §6.2). They pin the
// wire shape of PUT /api/drafts/{key} and POST /api/uploads so 026's compose UI
// and the web FakeApi build against a fixed contract, and a later shape change
// fails here (plan-review note 3). Ids and the upload random source are injected,
// so the goldens are byte-stable. Regenerate with `go test ./internal/api
// -update`; review the diff.

// goldenDraftServer builds a server whose workers answer a save with a fixed
// identity and whose upload random source is deterministic.
func goldenDraftServer(t *testing.T) http.Handler {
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

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Draft: &worker.DraftResult{
			UID: 3, UIDValidity: 44, MessageID: "draft-id@" + "example.test",
		}}
	}}

	return newTestServer(Deps{
		Auth:           &fakeAuth{userID: 42},
		Accounts:       accounts,
		Workers:        workers,
		UploadMaxBytes: 1 << 20,
		Rand:           strings.NewReader(strings.Repeat("\x02", 64)),
	})
}

// TestDraftSaveGolden pins PUT /api/drafts/{key} (024).
func TestDraftSaveGolden(t *testing.T) {
	t.Parallel()

	h := goldenDraftServer(t)

	reqBody := `{"to":[{"name":"Bob","addr":"` + addrForDraftTest("bob") + `"}],` +
		`"cc":[{"addr":"` + addrForDraftTest("cy") + `"}],` +
		`"subject":"Hello","body":{"html":"<p>Hi</p>"},` +
		`"inReplyTo":"parent-id@example.test","full":true}`

	rec := authedRequest(t, h, http.MethodPut, "/api/drafts/k1", reqBody, mutationHeaders())

	record := goldenRecord{
		Method:      http.MethodPut,
		Path:        "/api/drafts/k1",
		Request:     json.RawMessage(reqBody),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("draft_save"))
}

// TestUploadGolden pins POST /api/uploads (024).
func TestUploadGolden(t *testing.T) {
	t.Parallel()

	h := goldenDraftServer(t)

	body, ct := multipartBody(t, "notes.txt", []byte("golden upload"))

	headers := mutationHeaders()
	headers["Content-Type"] = ct
	headers["Cookie"] = "velo_session=" + testSessionValue

	rec := do(t, h, http.MethodPost, "/api/uploads", strings.NewReader(body), headers)

	record := goldenRecord{
		Method:      http.MethodPost,
		Path:        "/api/uploads",
		Request:     json.RawMessage(`{"file":"notes.txt"}`),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("upload"))
}

// goldenSendServer builds a server whose worker answers a send with a fixed id
// and deadline.
func goldenSendServer(t *testing.T) http.Handler {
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

	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Send: &worker.SendResult{
			SendID:   "golden-send",
			Deadline: time.Unix(fixedSeedTime+5, 0).UTC(),
		}}
	}}

	return newTestServer(Deps{Auth: &fakeAuth{userID: 42}, Accounts: accounts, Workers: workers})
}

// TestSendGolden pins POST /api/drafts/{key}/send (025, SPEC §12.3). 026/027's
// compose UI replays it; the send route is not wired into the SPA's FakeApi until
// then (plan-review note 5).
func TestSendGolden(t *testing.T) {
	t.Parallel()

	h := goldenSendServer(t)

	reqBody := `{"to":[{"name":"Bob","addr":"` + addrForDraftTest("bob") + `"}],` +
		`"subject":"Hello","body":{"html":"<p>Hi</p>"},"full":true}`

	rec := authedRequest(t, h, http.MethodPost, "/api/drafts/k1/send", reqBody, mutationHeaders())

	record := goldenRecord{
		Method:      http.MethodPost,
		Path:        "/api/drafts/k1/send",
		Request:     json.RawMessage(reqBody),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("send"))
}
