package api

import (
	"net/http"
	"slices"
	"testing"

	"velo/internal/store"
	"velo/internal/worker"
)

// snippetJobIDs waits for n jobs and returns the snippet job's ids, sorted.
func snippetJobIDs(t *testing.T, workers *fakeWorkers, n int) []int64 {
	t.Helper()

	for _, j := range waitForJobs(t, workers, n) {
		if j.Kind == worker.JobSnippets {
			ids := slices.Clone(j.MessageIDs)
			slices.Sort(ids)

			return ids
		}
	}

	t.Fatal("no snippet job")

	return nil
}

func TestListAndConversationAskForMissingSnippets(t *testing.T) {
	t.Parallel()

	for name, conversationView := range map[string]bool{"conversations": true, "messages": false} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			settings := store.DefaultSettings()
			settings.ConversationView = conversationView
			accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
			workers := &fakeWorkers{}
			h, c := newAPITestServer(t, accounts, workers)

			inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
			_ = seedDetailAPIMessage(t, c, inbox, 1, "has@test", "Has one", nil, "full", 0)
			bare := seedDetailAPIMessage(t, c, inbox, 2, "bare@test", "Has none", nil, "full", 0)

			msg, err := c.Message(t.Context(), bare)
			if err != nil {
				t.Fatalf("Message: %v", err)
			}

			// SaveMessage keeps an existing snippet, so replace the row.
			if err := c.DeleteMessage(t.Context(), bare); err != nil {
				t.Fatalf("DeleteMessage: %v", err)
			}

			msg.Snippet = ""
			if bare, err = c.SaveMessage(t.Context(), msg); err != nil {
				t.Fatalf("SaveMessage: %v", err)
			}

			rec := authedRequest(t, h, http.MethodGet, "/api/threads?view=inbox", "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d (body %s)", rec.Code, rec.Body.String())
			}

			if ids := snippetJobIDs(t, workers, 2); !slices.Equal(ids, []int64{bare}) {
				t.Errorf("snippet ids = %v, want only %d", ids, bare)
			}

			if first := workers.submittedJobs()[0]; first.Kind != worker.JobSnippets {
				t.Errorf("first job kind = %v, want snippets ahead of the body prefetch", first.Kind)
			}
		})
	}
}

func TestConversationReadAsksForMissingSnippets(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)

	threadID, err := c.SaveThread(t.Context(), store.Thread{Key: "bare-thread"})
	if err != nil {
		t.Fatalf("SaveThread: %v", err)
	}

	id, err := c.SaveMessage(t.Context(), store.CachedMessage{
		FolderID: inbox.ID, UID: 1, ThreadID: &threadID, MessageID: "bare@test",
		Flags: []string{"\\Seen"}, BodyState: "none",
	})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/threads/bare-thread?prefetch=1", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d (body %s)", rec.Code, rec.Body.String())
	}

	if ids := snippetJobIDs(t, workers, 1); !slices.Equal(ids, []int64{id}) {
		t.Errorf("snippet ids = %v, want %d", ids, id)
	}
}
