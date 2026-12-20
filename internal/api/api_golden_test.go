package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"strconv"
	"testing"
	"time"

	"github.com/hexops/autogold/v2"

	"velo/internal/store"
	"velo/internal/worker"
)

// The cache-reading API golden files (013, TESTING §5.3, §6.2). Each records one
// request and its normalized response, which 013's web FakeApi replays. Ids and
// dates are deterministic (fixed seeds), so no normalization placeholders are
// needed. Regenerate with `go test ./internal/api -update`; review the diff.

// fixedSeedTime is the deterministic timestamp every seeded message carries.
const fixedSeedTime = int64(1_700_000_000)

// goldenInbox seeds a deterministic INBOX + one conversation and returns the
// server handler and the seeded folder.
func goldenInbox(t *testing.T) (http.Handler, store.CachedFolder) {
	t.Helper()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	when := time.Unix(fixedSeedTime+200, 0).UTC()

	if _, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: inbox.ID, UID: 1, MessageID: "m1@test", Subject: "Hello there",
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]", Snippet: "a snippet",
			InternalDate: when, Date: when, Flags: []string{"\\Seen", "\\Flagged"}, BodyState: "none",
		},
		Thread: store.Thread{Key: "goldenThreadA", SubjectNorm: "hello there"},
		New:    true,
		Now:    when,
	}); err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	return h, inbox
}

// recordResponse captures a normalized golden record for a GET.
func recordResponse(t *testing.T, method, path string, query map[string]string, rec *httptest.ResponseRecorder) string {
	t.Helper()

	q, err := json.Marshal(query)
	if err != nil {
		t.Fatalf("marshal query: %v", err)
	}

	record := goldenRecord{
		Method:      method,
		Path:        path,
		Request:     q,
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	return string(out) + "\n"
}

// TestFoldersListGolden pins GET /api/folders (013).
func TestFoldersListGolden(t *testing.T) {
	t.Parallel()

	h, _ := goldenInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/folders", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/folders", nil, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("folders_list"))
}

// TestThreadsInboxGolden pins GET /api/threads?view=inbox in conversation view.
func TestThreadsInboxGolden(t *testing.T) {
	t.Parallel()

	h, _ := goldenInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"view": "inbox"}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("threads_inbox"))
}

// TestFolderCreateGolden pins POST /api/folders (013).
func TestFolderCreateGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		return worker.JobResult{Folder: store.CachedFolder{ID: 3, Name: j.Name}}
	}}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodPost, "/api/folders", `{"name":"Projects"}`, mutationHeaders())

	record := goldenRecord{
		Method:      http.MethodPost,
		Path:        "/api/folders",
		Request:     json.RawMessage(`{"name":"Projects"}`),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("folder_create"))
}

// TestFolderDeleteRefusedGolden pins DELETE /api/folders/{id} for a non-empty
// folder (013).
func TestFolderDeleteRefusedGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Err: worker.ErrFolderNotEmpty}
	}}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodDelete, "/api/folders/5", "", mutationHeaders())

	record := goldenRecord{
		Method:      http.MethodDelete,
		Path:        "/api/folders/5",
		Request:     json.RawMessage("null"),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("folder_delete_refused"))
}

// TestThreadsStarredGolden pins GET /api/threads?view=starred (013, plan §5).
func TestThreadsStarredGolden(t *testing.T) {
	t.Parallel()

	h, _ := goldenInbox(t)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=starred", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"view": "starred"}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("threads_starred"))
}

// TestThreadsFolderGolden pins GET /api/threads?view=folder&folder=<id> (013,
// plan §5). goldenInbox seeds INBOX as the first folder, so its id is 1.
func TestThreadsFolderGolden(t *testing.T) {
	t.Parallel()

	h, inbox := goldenInbox(t)

	rec := authedRequest(t, h, http.MethodGet,
		"/api/threads?view=folder&folder="+strconv.FormatInt(inbox.ID, 10), "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"view": "folder", "folder": strconv.FormatInt(inbox.ID, 10)}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("threads_folder"))
}

// TestThreadsMessagesGolden pins GET /api/threads in conversation-off mode: one
// individual message row from the same view predicate (013, plan §5).
func TestThreadsMessagesGolden(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.ConversationView = false

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	when := time.Unix(fixedSeedTime+200, 0).UTC()

	if _, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: inbox.ID, UID: 1, MessageID: "m1@test", Subject: "Hello there",
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]", Snippet: "a snippet",
			InternalDate: when, Date: when, Flags: []string{"\\Seen", "\\Flagged"}, BodyState: "none",
		},
		Thread: store.Thread{Key: "goldenThreadA", SubjectNorm: "hello there"},
		New:    true,
		Now:    when,
	}); err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"view": "inbox"}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("threads_messages"))
}

// TestThreadsDraftsGolden pins GET /api/threads for the Drafts view: a draft row
// carries the draft's Message-ID, which no other view's row does (velo-r6u).
func TestThreadsDraftsGolden(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.ConversationView = false

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	drafts := seedAPIFolder(t, c, "Drafts", store.RoleDrafts)

	when := time.Unix(fixedSeedTime+200, 0).UTC()

	if _, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: drafts.ID, UID: 1, MessageID: "goldenDraft@test", Subject: "Draft to finish",
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]", Snippet: "a snippet",
			InternalDate: when, Date: when, Flags: []string{"\\Seen", "\\Draft"}, BodyState: "none",
		},
		Thread: store.Thread{Key: "goldenThreadD", SubjectNorm: "draft to finish"},
		New:    true,
		Now:    when,
	}); err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=drafts", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"view": "drafts"}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("threads_drafts"))
}

// TestFolderRenameGolden pins PATCH /api/folders/{id} for a rename-move, whose
// reply carries the moved folder's parentId (013, plan §5, review B2).
func TestFolderRenameGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		return worker.JobResult{Folder: store.CachedFolder{ID: 2, Name: j.Name, ParentID: j.Parent}}
	}}
	h, c := newAPITestServer(t, accounts, workers)

	// Seed Archive (id 1) so the move's parent resolves; Projects is the moved
	// folder (id 2, the URL id).
	archive := seedAPIFolder(t, c, "Archive", "")

	parent := strconv.FormatInt(archive.ID, 10)

	rec := authedRequest(t, h, http.MethodPatch, "/api/folders/2",
		`{"name":"Projects","parent":"`+parent+`"}`, mutationHeaders())

	record := goldenRecord{
		Method:      http.MethodPatch,
		Path:        "/api/folders/2",
		Request:     json.RawMessage(`{"name":"Projects","parent":"` + parent + `"}`),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("folder_rename"))
}
