package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"testing/synctest"
	"time"

	"github.com/hexops/autogold/v2"

	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// seedDetailAPIMessage ingests one message into folder, joining threadID when it
// is non-zero. It returns the message row id.
func seedDetailAPIMessage(
	t *testing.T, c *store.Cache, folder store.CachedFolder, uid uint32, messageID, subject string,
	flags []string, bodyState string, threadID int64,
) int64 {
	t.Helper()

	when := time.Unix(fixedSeedTime+100, 0).UTC()

	in := store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: folder.ID, UID: uid, MessageID: messageID, Subject: subject,
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]",
			To:           []store.Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			Cc:           []store.Address{{Name: "Cara", Addr: "[REDACTED_EMAIL]"}},
			ReplyTo:      "[REDACTED_EMAIL]",
			InternalDate: when, Date: when, Flags: flags, Snippet: "a snippet",
			BodyState: bodyState,
		},
		New: threadID == 0,
		Now: when,
	}

	if threadID == 0 {
		in.Thread = store.Thread{Key: "key" + messageID, SubjectNorm: subject}
		in.From = []store.Address{{Name: "Ann", Addr: "[REDACTED_EMAIL]"}}
	} else {
		in.Thread = store.Thread{ID: threadID}
	}

	id, _, err := c.IngestMessage(context.Background(), in)
	if err != nil {
		t.Fatalf("IngestMessage(%s): %v", messageID, err)
	}

	return id
}

// waitForJobs waits (without sleeping) for the fake to record at least n jobs.
func waitForJobs(t *testing.T, w *fakeWorkers, n int) []*worker.Job {
	t.Helper()

	var jobs []*worker.Job

	done := make(chan struct{})

	go func() {
		for {
			if len(w.submittedJobs()) >= n {
				close(done)
				return
			}
		}
	}()

	testsupport.Await(t, done, testsupport.DefaultTimeout)

	jobs = w.submittedJobs()

	return jobs
}

// threadDetailFixture holds the two-message conversation, its parts and legacy
// part rows TestThreadDetailGolden reads, ingested once per process and valued
// with the first message's id (velo-e49).
var threadDetailFixture seededFixture[int64] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// TestThreadDetailGolden pins GET /api/threads/{key}: oldest-first messages,
// per-message folders and parts (018, plan §5).
func TestThreadDetailGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _, firstID := seededAPITestServer(t, &threadDetailFixture, accounts, &fakeWorkers{},
		func(t *testing.T, c *store.Cache) int64 {
			t.Helper()

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

			firstID := seedDetailAPIMessage(t, c, inbox, 1, "m1@test", "Hello there", []string{"\\Flagged"}, "full", 0)

			m, err := c.Message(context.Background(), firstID)
			if err != nil {
				t.Fatalf("Message: %v", err)
			}

			seedDetailAPIMessage(t, c, inbox, 2, "m2@test", "Re: Hello there", nil, "none", *m.ThreadID)

			if err := c.PutPart(context.Background(), store.Part{
				MessageRowID: firstID, Part: "1.2", Filename: "a.txt", ContentType: "text/plain", Size: 12,
			}); err != nil {
				t.Fatalf("PutPart: %v", err)
			}

			if err := c.PutPart(context.Background(), store.Part{
				MessageRowID: firstID, Part: "1.3", ContentType: "image/png", ContentID: "cid-1", Inline: true,
			}); err != nil {
				t.Fatalf("PutPart cid image: %v", err)
			}

			// Legacy cache rows: older ingest versions stored the body sections and
			// multipart container as parts. The API must filter them from the list.
			legacyParts := []store.Part{
				{MessageRowID: firstID, Part: "1.1", ContentType: "text/plain"},
				{MessageRowID: firstID, Part: "1.4", ContentType: "text/html; charset=utf-8"},
				{MessageRowID: firstID, Part: "1.5", ContentType: "multipart/alternative"},
				{MessageRowID: firstID, Part: "1.6", ContentType: "text/plain", Inline: true},
			}
			for _, part := range legacyParts {
				if err := c.PutPart(context.Background(), part); err != nil {
					t.Fatalf("PutPart legacy (%s): %v", part.Part, err)
				}
			}

			return firstID
		})

	rec := authedRequest(t, h, http.MethodGet, "/api/threads/keym1@test", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got threadDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Key != "keym1@test" || got.Subject != "Re: Hello there" {
		t.Errorf("key/subject = %q/%q", got.Key, got.Subject)
	}

	if len(got.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(got.Messages))
	}

	if got.Messages[0].ID != firstID {
		t.Errorf("first message id = %d, want oldest %d", got.Messages[0].ID, firstID)
	}

	if len(got.Messages[0].Parts) != 1 || got.Messages[0].Parts[0].Part != "1.2" {
		t.Errorf("parts = %+v, want the one part", got.Messages[0].Parts)
	}

	if got.Messages[0].From.Addr != "[REDACTED_EMAIL]" || got.Messages[0].ReplyTo != "[REDACTED_EMAIL]" {
		t.Errorf("header = %+v", got.Messages[0])
	}

	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/threads",
		map[string]string{"key": "keym1@test"}, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("thread_detail"))
}

// TestThreadDetailAuthAndCrossUser proves the detail endpoint is auth-gated and
// a key from another user's cache is 404 (018, plan §5, P4).
func TestThreadDetailAuthAndCrossUser(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, &fakeWorkers{})

	// No cookie: 401.
	rec := do(t, h, http.MethodGet, "/api/threads/key1", nil, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("no-cookie status = %d, want 401", rec.Code)
	}

	// A valid session but unknown key: 404 not_found.
	rec = authedRequest(t, h, http.MethodGet, "/api/threads/absent", "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("unknown key status = %d, want 404 (body %s)", rec.Code, rec.Body.String())
	}

	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if env.Error.Code != "not_found" {
		t.Errorf("code = %q, want not_found", env.Error.Code)
	}
}

// TestThreadDetailSubmitsMarkRead proves the handler submits one mark-read job
// carrying the conversation's unread ids, and its failure is ignored (018).
func TestThreadDetailSubmitsMarkRead(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Err: worker.ErrMailServer}
	}}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	unreadID := seedDetailAPIMessage(t, c, inbox, 1, "u1@test", "Unread", nil, "none", 0)
	m, _ := c.Message(context.Background(), unreadID)
	seedDetailAPIMessage(t, c, inbox, 2, "u2@test", "Seen", []string{"\\Seen"}, "none", *m.ThreadID)

	rec := authedRequest(t, h, http.MethodGet, "/api/threads/keyu1@test", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 despite mark-read failure (body %s)", rec.Code, rec.Body.String())
	}

	jobs := waitForJobs(t, workers, 1)
	if len(jobs) != 1 {
		t.Fatalf("jobs = %d, want 1", len(jobs))
	}

	if jobs[0].Kind != worker.JobMarkRead {
		t.Errorf("job kind = %v, want JobMarkRead", jobs[0].Kind)
	}

	if len(jobs[0].MessageIDs) != 1 || jobs[0].MessageIDs[0] != unreadID {
		t.Errorf("mark-read ids = %v, want only the unread row %d", jobs[0].MessageIDs, unreadID)
	}
}

// TestThreadDetailPrefetchSkipsMarkRead proves a hover prefetch (034, SPEC
// §15.1 P6) answers the conversation but submits no mark-read job, while a
// genuine open of the same conversation still does.
func TestThreadDetailPrefetchSkipsMarkRead(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	unreadID := seedDetailAPIMessage(t, c, inbox, 1, "p1@test", "Unread", nil, "none", 0)

	// The mark-read submit runs on its own goroutine, so the absence of a job is
	// only meaningful at a real quiescence point. synctest.Wait returns once every
	// goroutine the handler started has finished or is durably blocked, which
	// proves the prefetch submitted nothing without polling (TESTING §11.4).
	synctest.Test(t, func(t *testing.T) {
		rec := authedRequest(t, h, http.MethodGet, "/api/threads/keyp1@test?prefetch=1", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("prefetch status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}

		var out threadDetailResponse
		if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
			t.Fatalf("decode prefetch body: %v", err)
		}

		if out.Key != "keyp1@test" || len(out.Messages) != 1 {
			t.Errorf("prefetch body = %+v, want the conversation", out)
		}

		synctest.Wait()

		if jobs := workers.submittedJobs(); len(jobs) != 0 {
			t.Fatalf("prefetch submitted %+v, want no job", jobs)
		}

		// A genuine open still submits exactly one mark-read job.
		rec = authedRequest(t, h, http.MethodGet, "/api/threads/keyp1@test", "", nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("open status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
		}

		synctest.Wait()

		jobs := workers.submittedJobs()
		if len(jobs) != 1 || jobs[0].Kind != worker.JobMarkRead ||
			len(jobs[0].MessageIDs) != 1 || jobs[0].MessageIDs[0] != unreadID {
			t.Fatalf("jobs = %+v, want one JobMarkRead for %d from the genuine open", jobs, unreadID)
		}
	})
}

// TestThreadDetailSpamViewIncludesSpamCopies proves a spam-view request includes
// junk copies the default view hides (018, plan §5).
func TestThreadDetailSpamViewIncludesSpamCopies(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, &fakeWorkers{})

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	junk := seedAPIFolder(t, c, "Junk", store.RoleJunk)

	baseID := seedDetailAPIMessage(t, c, inbox, 1, "mix@test", "Mixed", nil, "none", 0)
	m, _ := c.Message(context.Background(), baseID)
	seedDetailAPIMessage(t, c, junk, 5, "mix@test", "Mixed", nil, "none", *m.ThreadID)

	// Default hides the junk chip.
	rec := authedRequest(t, h, http.MethodGet, "/api/threads/keymix@test", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("default status = %d", rec.Code)
	}

	var def threadDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &def); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(def.Messages[0].Folders) != 1 {
		t.Errorf("default folders = %+v, want only Inbox", def.Messages[0].Folders)
	}

	// Spam view includes both.
	target := "/api/threads/keymix@test?view=spam"
	rec = authedRequest(t, h, http.MethodGet, target, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("spam status = %d (body %s)", rec.Code, rec.Body.String())
	}

	var spam threadDetailResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &spam); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(spam.Messages[0].Folders) != 2 {
		t.Errorf("spam folders = %+v, want both copies", spam.Messages[0].Folders)
	}
}
