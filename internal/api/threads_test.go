package api

import (
	"context"
	"encoding/json"
	"net/http"
	"strconv"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/store"
	"velo/internal/worker"
)

// seedAPIFolder saves a folder in the API test's cache.
func seedAPIFolder(t *testing.T, c *store.Cache, name, role string) store.CachedFolder {
	t.Helper()

	var rolePtr *string
	if role != "" {
		rolePtr = &role
	}

	id, err := c.SaveFolder(context.Background(), store.CachedFolder{
		Name: name, Delim: "/", Role: rolePtr, Total: 3, Unread: 1,
	})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	return store.CachedFolder{ID: id, Name: name, Role: rolePtr}
}

// TestFoldersEndpointShape proves GET /api/folders returns the folder list with
// its delimiter and the §2.8 row shape (013).
func TestFoldersEndpointShape(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedAPIFolder(t, c, "Sent", store.RoleSent)

	rec := authedRequest(t, h, http.MethodGet, "/api/folders", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got foldersResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Delim != "/" {
		t.Errorf("delim = %q, want /", got.Delim)
	}

	if len(got.Folders) != 2 {
		t.Fatalf("folders = %d, want 2", len(got.Folders))
	}

	// Deterministic order by id: INBOX first.
	if got.Folders[0].ID != inbox.ID || got.Folders[0].Name != "INBOX" {
		t.Errorf("first folder = %+v, want INBOX", got.Folders[0])
	}

	if got.Folders[0].Role == nil || *got.Folders[0].Role != store.RoleInbox {
		t.Errorf("INBOX role = %v, want inbox", got.Folders[0].Role)
	}
}

// TestSessionAuthGate proves a missing or wrong cookie is an opaque 401
// signed_out, while a valid cookie reaches the handler and touches the worker
// (013, plan §2.3).
func TestSessionAuthGate(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, _ := newAPITestServer(t, accounts, workers)

	// No cookie: 401 signed_out.
	rec := do(t, h, http.MethodGet, "/api/folders", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-cookie status = %d, want 401", rec.Code)
	}

	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if env.Error.Code != "signed_out" {
		t.Errorf("code = %q, want signed_out", env.Error.Code)
	}

	// Wrong cookie value: still 401.
	rec = do(t, h, http.MethodGet, "/api/folders", nil, map[string]string{
		"Cookie": "velo_session=bogus",
	})
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("wrong-cookie status = %d, want 401", rec.Code)
	}

	// Valid cookie: 200, and Touch/Ensure were called.
	rec = authedRequest(t, h, http.MethodGet, "/api/folders", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("valid-cookie status = %d, want 200", rec.Code)
	}

	if workers.touchedCount() != 1 {
		t.Errorf("Touch calls = %d, want 1", workers.touchedCount())
	}

	if workers.ensuredCount() != 1 {
		t.Errorf("Ensure calls = %d, want 1", workers.ensuredCount())
	}
}

// TestRemintedCookieIsSet proves a re-minted remember cookie is returned on an
// authenticated request (013, plan §2.3).
func TestRemintedCookieIsSet(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	newCookie := auth.Cookie{Value: "renewed.value", Path: "/", Secure: true, HTTPOnly: true, SameSite: auth.SameSiteLax}
	authFake := &fakeAuth{userID: 42, newCookie: &newCookie}
	h := newAPITestServerWithAuth(t, accounts, nil, authFake)

	rec := do(t, h, http.MethodGet, "/api/folders", nil,
		map[string]string{"Cookie": auth.CookieName + "=" + testSessionValue})

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) == 0 {
		t.Fatal("no Set-Cookie on a re-minted session")
	}

	if cookies[0].Value != "renewed.value" || cookies[0].Name != auth.CookieName {
		t.Errorf("re-minted cookie = %+v, want renewed.value", cookies[0])
	}
}

// TestThreadsBadViewIs400 proves an unknown view or a folder view without a valid
// folder id is 400 invalid_request (013, plan §2.7).
func TestThreadsBadViewIs400(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	for _, target := range []string{
		"/api/threads?view=nonsense",
		"/api/threads?view=folder",
		"/api/threads?view=folder&folder=abc",
	} {
		rec := authedRequest(t, h, http.MethodGet, target, "", nil)
		if rec.Code != http.StatusBadRequest {
			t.Errorf("%s status = %d, want 400", target, rec.Code)
		}

		var env errorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v", err)
		}

		if env.Error.Code != "invalid_request" {
			t.Errorf("%s code = %q, want invalid_request", target, env.Error.Code)
		}
	}
}

// TestThreadsInboxPage proves GET /api/threads?view=inbox returns the aggregated
// conversation rows (013).
func TestThreadsInboxPage(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	if _, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: inbox.ID, UID: 1, MessageID: "m1@test", Subject: "Hello", FromAddr: "[REDACTED_EMAIL]",
			InternalDate: time.Unix(1_700_000_200, 0).UTC(), Date: time.Unix(1_700_000_200, 0).UTC(),
			Snippet: "hi", BodyState: "none",
		},
		Thread: store.Thread{Key: "threadkey", SubjectNorm: "hello"},
		New:    true,
		Now:    time.Unix(1_700_000_200, 0).UTC(),
	}); err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Total != 1 || len(got.Items) != 1 {
		t.Errorf("total/items = %d/%d, want 1/1", got.Total, len(got.Items))
	}
}

// TestThreadsDraftsStayMessageRows proves Drafts always lists message rows, even
// with conversation view on. Each draft is an editable message the SPA reopens
// in compose, and the row id is the parse-back key (037, SPEC §12.1).
func TestThreadsDraftsStayMessageRows(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.ConversationView = true

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	drafts := seedAPIFolder(t, c, "Drafts", store.RoleDrafts)

	id := seedDetailAPIMessage(t, c, drafts, 1, "draft@test", "Draft to finish", []string{"\\Seen", "\\Draft"}, "none", 0)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=drafts", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got struct {
		Items []json.RawMessage `json:"items"`
	}
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(got.Items) != 1 {
		t.Fatalf("items = %d, want 1", len(got.Items))
	}

	// A thread row carries `key`; a draft must instead carry the message `id`.
	var row map[string]json.RawMessage
	if err := json.Unmarshal(got.Items[0], &row); err != nil {
		t.Fatalf("decode row: %v", err)
	}

	if _, threaded := row["key"]; threaded {
		t.Fatalf("drafts row is a conversation: %s", got.Items[0])
	}

	var rowID int64
	if err := json.Unmarshal(row["id"], &rowID); err != nil {
		t.Fatalf("draft row has no message id: %v (%s)", err, got.Items[0])
	}

	if rowID != id {
		t.Errorf("draft row id = %d, want %d", rowID, id)
	}
}

// TestThreadsDraftRowsCarryMessageID proves a Drafts row exposes the draft's
// Message-ID, the one identity stable across saves (each save appends a new
// copy, so the row id and UID change), and that no other view's row carries it.
// The SPA matches it against DraftSaveResponse.messageId to hide a discarded
// draft's row at once (velo-r6u, SPEC §12.1).
func TestThreadsDraftRowsCarryMessageID(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.ConversationView = false

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	drafts := seedAPIFolder(t, c, "Drafts", store.RoleDrafts)
	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	seedDetailAPIMessage(t, c, drafts, 1, "draft-1@test", "Draft to finish", []string{"\\Seen", "\\Draft"}, "none", 0)
	seedDetailAPIMessage(t, c, inbox, 1, "inbox-1@test", "Hello", []string{"\\Seen"}, "none", 0)

	messageID := func(view string) (string, bool) {
		t.Helper()

		rec := authedRequest(t, h, http.MethodGet, "/api/threads?view="+view, "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("%s: status = %d, want 200 (body %s)", view, rec.Code, rec.Body.String())
		}

		var got struct {
			Items []map[string]json.RawMessage `json:"items"`
		}
		if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
			t.Fatalf("%s: decode: %v", view, err)
		}

		if len(got.Items) != 1 {
			t.Fatalf("%s: items = %d, want 1", view, len(got.Items))
		}

		raw, present := got.Items[0]["messageId"]
		if !present {
			return "", false
		}

		var id string
		if err := json.Unmarshal(raw, &id); err != nil {
			t.Fatalf("%s: messageId: %v", view, err)
		}

		return id, true
	}

	if id, ok := messageID("drafts"); !ok || id != "draft-1@test" {
		t.Errorf("drafts row messageId = %q (present %v), want draft-1@test", id, ok)
	}

	if id, ok := messageID("inbox"); ok {
		t.Errorf("inbox row carries messageId %q, want none", id)
	}
}

// TestFolderCreateEndpoint proves POST /api/folders goes through the worker and
// answers 201 with the created folder (013).
func TestFolderCreateEndpoint(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		return worker.JobResult{Folder: store.CachedFolder{ID: 7, Name: j.Name}}
	}}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodPost, "/api/folders", `{"name":"Projects"}`, mutationHeaders())
	if rec.Code != http.StatusCreated {
		t.Fatalf("status = %d, want 201 (body %s)", rec.Code, rec.Body.String())
	}

	var got folderMutationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Folder.ID != 7 || got.Folder.Name != "Projects" {
		t.Errorf("created folder = %+v, want Projects/7", got.Folder)
	}
}

// TestFolderDeleteRefusals proves the 409 refusal codes map from worker sentinels
// (013, plan §2.8).
func TestFolderDeleteRefusals(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
		code string
	}{
		{"empty", worker.ErrFolderNotEmpty, "folder_not_empty"},
		{"children", worker.ErrFolderHasChildren, "folder_has_children"},
		{"exists", worker.ErrFolderExists, "folder_exists"},
		{"missing", worker.ErrFolderNotFound, "not_found"},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			err := tc.err
			workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
				return worker.JobResult{Err: err}
			}}
			h, _ := newAPITestServer(t, accounts, workers)

			rec := authedRequest(t, h, http.MethodDelete, "/api/folders/5", "", mutationHeaders())

			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if env.Error.Code != tc.code {
				t.Errorf("code = %q, want %q (status %d)", env.Error.Code, tc.code, rec.Code)
			}
		})
	}
}

// TestFolderMutationsRequireCSRF proves a state-changing folder request without
// the X-Velo/Origin pair is refused 403 before reaching the worker (013).
func TestFolderMutationsRequireCSRF(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	called := false
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		called = true

		return worker.JobResult{}
	}}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodPost, "/api/folders", `{"name":"X"}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status = %d, want 403", rec.Code)
	}

	if called {
		t.Error("worker ran a CSRF-refused request")
	}
}

// TestFolderRenameMoveEndpoint proves PATCH /api/folders/{id} resolves the parent
// id and threads it into the rename job, so the moved folder's reply carries the
// right parentId (013, review B2).
func TestFolderRenameMoveEndpoint(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}

	var gotParent *int64

	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		gotParent = j.Parent

		return worker.JobResult{Folder: store.CachedFolder{ID: j.ID, Name: j.Name, ParentID: j.Parent}}
	}}
	h, c := newAPITestServer(t, accounts, workers)

	archive := seedAPIFolder(t, c, "Archive", "")
	projects := seedAPIFolder(t, c, "Projects", "")

	body := `{"name":"Projects","parent":"` + strconv.FormatInt(archive.ID, 10) + `"}`

	rec := authedRequest(t, h, http.MethodPatch, "/api/folders/"+strconv.FormatInt(projects.ID, 10),
		body, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if gotParent == nil || *gotParent != archive.ID {
		t.Fatalf("worker job parent = %v, want %d", gotParent, archive.ID)
	}

	var got folderMutationResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Folder.ParentID == nil || *got.Folder.ParentID != archive.ID {
		t.Errorf("reply parentId = %v, want %d", got.Folder.ParentID, archive.ID)
	}
}

// twoPageInboxFixture holds an INBOX with 26 one-message threads, ingested once
// per process (velo-e49).
var twoPageInboxFixture seededFixture[struct{}] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// TestThreadsSizeFallsBackToSetting proves an invalid or absent size falls back
// to the user's Settings.PageSize, not a hard-coded 50 (013, review finding 1).
func TestThreadsSizeFallsBackToSetting(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.PageSize = 25

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}

	// 26 rows is the smallest fixture that still needs two pages at
	// PageSize=25, so a request that fell back to the setting returns 25 items
	// (and a hard-coded 50 would return all 26) — the distinguishing case.
	h, _, _ := seededAPITestServer(t, &twoPageInboxFixture, accounts, nil,
		func(t *testing.T, c *store.Cache) struct{} {
			t.Helper()

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

			for i := 1; i <= 26; i++ {
				uid := uint32(i)
				when := time.Unix(1_700_000_000+int64(i), 0).UTC()

				if _, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
					Message: store.CachedMessage{
						FolderID: inbox.ID, UID: uid, MessageID: "m" + strconv.Itoa(i) + "@test",
						Subject: "S", FromAddr: "[REDACTED_EMAIL]", InternalDate: when, Date: when,
						BodyState: "none",
					},
					Thread: store.Thread{Key: "key-" + strconv.Itoa(i), SubjectNorm: "s"},
					New:    true,
					Now:    when,
				}); err != nil {
					t.Fatalf("IngestMessage: %v", err)
				}
			}

			return struct{}{}
		})

	// Both invalid forms (a number outside the allowed set, and a non-number)
	// must reach the fallback branch: parseSize returns 0 for each, and only a
	// valid 25/50/100 is honoured. This is the parse-level half of the proof.
	for _, raw := range []string{"7", "abc"} {
		if got := parseSize(raw); got != 0 {
			t.Errorf("parseSize(%q) = %d, want 0 (fall back to Settings.PageSize)", raw, got)
		}
	}

	for _, raw := range []struct {
		in   string
		want int
	}{
		{"25", 25}, {"50", 50}, {"100", 100},
	} {
		if got := parseSize(raw.in); got != raw.want {
			t.Errorf("parseSize(%q) = %d, want %d", raw.in, got, raw.want)
		}
	}

	// The wire-level half: a present-but-invalid size falls back to the user's
	// Settings.PageSize (25), not a hard-coded 50. 26 conversations is the
	// smallest fixture that needs two pages at PageSize=25, so the response has
	// 25 rows (a hard-coded 50 would return all 26). One request proves the
	// shared fallback branch end to end; the parse assertions above prove both
	// invalid forms reach it.
	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox&size=abc", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(got.Items) != 25 {
		t.Errorf("items = %d, want 25 (Settings.PageSize)", len(got.Items))
	}
}

// TestThreadsListSchedulesPrefetchForUncachedMessages proves a list load
// enqueues a prefetch for every uncached message visible on the page, read or
// unread, and skips cached full/text bodies (velo-39k). The job is enqueued off
// the request path, so the response still answers 200 before the worker fetches
// anything.
func TestThreadsListSchedulesPrefetchForUncachedMessages(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	unreadID := seedDetailAPIMessage(t, c, inbox, 1, "u1@test", "Unread", nil, "none", 0)
	_ = seedDetailAPIMessage(t, c, inbox, 2, "r1@test", "Cached full", []string{"\\Seen"}, "full", 0)
	readUncachedID := seedDetailAPIMessage(t, c, inbox, 3, "r2@test", "Read uncached", []string{"\\Seen"}, "none", 0)
	_ = seedDetailAPIMessage(t, c, inbox, 4, "t1@test", "Cached text", nil, "text", 0)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := waitForJobs(t, workers, 1)
	var prefetch *worker.Job

	for _, j := range jobs {
		if j.Kind == worker.JobPrefetch {
			prefetch = j
		}
	}

	if prefetch == nil {
		t.Fatalf("no prefetch job enqueued: %+v", jobs)
	}

	want := []int64{readUncachedID, unreadID}
	if len(prefetch.MessageIDs) != len(want) || prefetch.MessageIDs[0] != want[0] || prefetch.MessageIDs[1] != want[1] {
		t.Errorf("prefetch ids = %v, want %v (uncached only, newest first)", prefetch.MessageIDs, want)
	}
}

// TestThreadsDraftsSchedulesPrefetchForVisibleDrafts proves opening Drafts
// prefetches every visible uncached draft row, including seen ones, and skips
// cached drafts, so opening a draft is immediate (velo-c25, velo-39k).
func TestThreadsDraftsSchedulesPrefetchForVisibleDrafts(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	drafts := seedAPIFolder(t, c, "Drafts", store.RoleDrafts)
	first := seedDetailAPIMessage(t, c, drafts, 1, "d1@test", "Draft one", []string{"\\Seen", "\\Draft"}, "none", 0)
	second := seedDetailAPIMessage(t, c, drafts, 2, "d2@test", "Draft two", []string{"\\Seen", "\\Draft"}, "none", 0)
	_ = seedDetailAPIMessage(t, c, drafts, 3, "d3@test", "Draft cached", []string{"\\Seen", "\\Draft"}, "full", 0)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=drafts", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := waitForJobs(t, workers, 1)
	var prefetch *worker.Job

	for _, j := range jobs {
		if j.Kind == worker.JobPrefetch {
			prefetch = j
		}
	}

	if prefetch == nil {
		t.Fatalf("no prefetch job enqueued: %+v", jobs)
	}

	if len(prefetch.MessageIDs) != 2 {
		t.Fatalf("prefetch ids = %v, want both draft rows", prefetch.MessageIDs)
	}

	got := map[int64]bool{}
	for _, id := range prefetch.MessageIDs {
		got[id] = true
	}

	if !got[first] || !got[second] {
		t.Errorf("prefetch ids = %v, want %d and %d", prefetch.MessageIDs, first, second)
	}
}

// TestThreadsConversationViewPrefetchesConversationMessages proves the
// conversation view prefetches every uncached message of its page's
// conversations, including read ones, and skips a cached middle message
// (velo-39k).
func TestThreadsConversationViewPrefetchesConversationMessages(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	rootID := seedDetailAPIMessage(t, c, inbox, 1, "root@test", "Conversation", nil, "none", 0)

	root, err := c.Message(context.Background(), rootID)
	if err != nil {
		t.Fatalf("Message(root): %v", err)
	}

	_ = seedDetailAPIMessage(t, c, inbox, 2, "cached@test", "Re: Conversation", []string{"\\Seen"}, "full", *root.ThreadID)
	replyID := seedDetailAPIMessage(t, c, inbox, 3, "reply@test", "Re: Conversation", []string{"\\Seen"}, "none", *root.ThreadID)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := waitForJobs(t, workers, 1)
	var prefetch *worker.Job

	for _, j := range jobs {
		if j.Kind == worker.JobPrefetch {
			prefetch = j
		}
	}

	if prefetch == nil {
		t.Fatalf("no prefetch job enqueued: %+v", jobs)
	}

	want := []int64{replyID, rootID}
	if len(prefetch.MessageIDs) != len(want) || prefetch.MessageIDs[0] != want[0] || prefetch.MessageIDs[1] != want[1] {
		t.Errorf("prefetch ids = %v, want %v (conversation messages newest first, cached skipped)", prefetch.MessageIDs, want)
	}
}

// TestThreadsMessageViewPrefetchesFirst25Uncached proves the conversation-off
// view prefetches at most the first page's 25 uncached messages, skipping a
// cached row, even when the page lists more uncached messages (velo-39k).
func TestThreadsMessageViewPrefetchesFirst25Uncached(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.ConversationView = false

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	ids := make([]int64, 0, 30)

	for uid := uint32(1); uid <= 30; uid++ {
		state := "none"
		if uid == 30 {
			state = "full"
		}

		ids = append(ids, seedDetailAPIMessage(t, c, inbox, uid,
			"m"+strconv.FormatUint(uint64(uid), 10)+"@test", "Message", nil, state, 0))
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := waitForJobs(t, workers, 1)
	var prefetch *worker.Job

	for _, j := range jobs {
		if j.Kind == worker.JobPrefetch {
			prefetch = j
		}
	}

	if prefetch == nil {
		t.Fatalf("no prefetch job enqueued: %+v", jobs)
	}

	if len(prefetch.MessageIDs) != 25 {
		t.Fatalf("prefetch ids = %v (%d), want 25 uncached first-page messages", prefetch.MessageIDs, len(prefetch.MessageIDs))
	}

	// Newest order is UID 30 down to 1; UID 30 is cached, so the 25 uncached
	// selected are UID 29 down to UID 5.
	for i := 0; i < 25; i++ {
		want := ids[28-i]
		if prefetch.MessageIDs[i] != want {
			t.Errorf("prefetch id[%d] = %d, want UID %d (%d)", i, prefetch.MessageIDs[i], 29-i, want)
		}
	}
}

// TestThreadsPrefetchInterleavesConversations proves the conversation view does
// not let one long conversation consume the whole 25-message prefetch budget:
// every visible conversation's newest message is queued first, then the long
// thread's remaining messages (velo-39k).
func TestThreadsPrefetchInterleavesConversations(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	// Two short conversations are created first, so the long conversation (created
	// last) is the newest visible row by the thread id tiebreak.
	shortOne := seedDetailAPIMessage(t, c, inbox, 1, "short1@test", "Short one", nil, "none", 0)
	shortTwo := seedDetailAPIMessage(t, c, inbox, 2, "short2@test", "Short two", nil, "none", 0)

	longRoot := seedDetailAPIMessage(t, c, inbox, 10, "long0@test", "Long", nil, "none", 0)

	root, err := c.Message(context.Background(), longRoot)
	if err != nil {
		t.Fatalf("Message(long root): %v", err)
	}

	longIDs := []int64{longRoot}
	for i := 1; i < 30; i++ {
		id := seedDetailAPIMessage(t, c, inbox, uint32(10+i),
			"long"+strconv.Itoa(i)+"@test", "Re: Long", nil, "none", *root.ThreadID)
		longIDs = append(longIDs, id)
	}

	longNewest := longIDs[len(longIDs)-1]

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	jobs := waitForJobs(t, workers, 1)
	var prefetch *worker.Job

	for _, j := range jobs {
		if j.Kind == worker.JobPrefetch {
			prefetch = j
		}
	}

	if prefetch == nil {
		t.Fatalf("no prefetch job enqueued: %+v", jobs)
	}

	if len(prefetch.MessageIDs) != 25 {
		t.Fatalf("prefetch ids = %v (%d), want the 25-message bound", prefetch.MessageIDs, len(prefetch.MessageIDs))
	}

	// Newest message of each conversation first: long thread, then shortTwo,
	// then shortOne (thread id descending on the identical seed dates).
	wantHead := []int64{longNewest, shortTwo, shortOne}
	for i, want := range wantHead {
		if prefetch.MessageIDs[i] != want {
			t.Errorf("prefetch id[%d] = %d, want %d (%v)", i, prefetch.MessageIDs[i], want, wantHead)
		}
	}

	// The remaining 22 slots are the long conversation's next-newest messages.
	for i := 0; i < 22; i++ {
		want := longIDs[len(longIDs)-2-i]
		if prefetch.MessageIDs[3+i] != want {
			t.Errorf("prefetch id[%d] = %d, want long-thread message %d", 3+i, prefetch.MessageIDs[3+i], want)
		}
	}
}

// TestThreadsEveryViewSchedulesPrefetchForUncachedMessages proves every list
// view, not only Inbox and Drafts, asks the worker to prefetch its page's
// uncached message bodies (velo-39k).
func TestThreadsEveryViewSchedulesPrefetchForUncachedMessages(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		seed func(t *testing.T, c *store.Cache) (target string, messageID int64)
	}{
		{
			name: "starred",
			seed: func(t *testing.T, c *store.Cache) (string, int64) {
				inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
				id := seedDetailAPIMessage(t, c, inbox, 1, "star@test", "Starred", []string{"\\Flagged"}, "none", 0)

				return "/api/threads?view=starred", id
			},
		},
		{
			name: "all",
			seed: func(t *testing.T, c *store.Cache) (string, int64) {
				inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
				id := seedDetailAPIMessage(t, c, inbox, 1, "all@test", "All", nil, "none", 0)

				return "/api/threads?view=all", id
			},
		},
		{
			name: "sent",
			seed: func(t *testing.T, c *store.Cache) (string, int64) {
				sent := seedAPIFolder(t, c, "Sent", store.RoleSent)
				id := seedDetailAPIMessage(t, c, sent, 1, "sent@test", "Sent", []string{"\\Seen"}, "none", 0)

				return "/api/threads?view=sent", id
			},
		},
		{
			name: "spam",
			seed: func(t *testing.T, c *store.Cache) (string, int64) {
				junk := seedAPIFolder(t, c, "Junk", store.RoleJunk)
				id := seedDetailAPIMessage(t, c, junk, 1, "spam@test", "Spam", nil, "none", 0)

				return "/api/threads?view=spam", id
			},
		},
		{
			name: "trash",
			seed: func(t *testing.T, c *store.Cache) (string, int64) {
				trash := seedAPIFolder(t, c, "Trash", store.RoleTrash)
				id := seedDetailAPIMessage(t, c, trash, 1, "trash@test", "Trash", nil, "none", 0)

				return "/api/threads?view=trash", id
			},
		},
		{
			name: "folder",
			seed: func(t *testing.T, c *store.Cache) (string, int64) {
				archive := seedAPIFolder(t, c, "Archive", store.RoleArchive)
				id := seedDetailAPIMessage(t, c, archive, 1, "folder@test", "Folder", nil, "none", 0)

				return "/api/threads?view=folder&folder=" + strconv.FormatInt(archive.ID, 10), id
			},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			workers := &fakeWorkers{}
			h, c := newAPITestServer(t, accounts, workers)

			target, messageID := tc.seed(t, c)

			rec := authedRequest(t, h, http.MethodGet, target, "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
			}

			jobs := waitForJobs(t, workers, 1)
			var prefetch *worker.Job

			for _, j := range jobs {
				if j.Kind == worker.JobPrefetch {
					prefetch = j
				}
			}

			if prefetch == nil {
				t.Fatalf("no prefetch job enqueued: %+v", jobs)
			}

			if len(prefetch.MessageIDs) != 1 || prefetch.MessageIDs[0] != messageID {
				t.Errorf("prefetch ids = %v, want [%d]", prefetch.MessageIDs, messageID)
			}
		})
	}
}
