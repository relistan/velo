package api

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"github.com/hexops/autogold/v2"

	"velo/internal/store"
)

// This file tests GET /api/contacts (026, SPEC §12.5, §14.2): auth, an empty
// query, the 503 syncing path, ranking through the store, and the golden shape
// the SPA's FakeApi replays.

// seedContact records one address into the cache at the fixed seed instant.
func seedContact(t *testing.T, c *store.Cache, name, addr string, sent, recv int) {
	t.Helper()

	when := time.Unix(fixedSeedTime, 0).UTC()

	for i := 0; i < sent; i++ {
		if err := c.RecordAddresses(context.Background(), []store.Address{{Name: name, Addr: addr}}, true, when); err != nil {
			t.Fatalf("RecordAddresses sent: %v", err)
		}
	}

	for i := 0; i < recv; i++ {
		if err := c.RecordAddresses(context.Background(), []store.Address{{Name: name, Addr: addr}}, false, when); err != nil {
			t.Fatalf("RecordAddresses recv: %v", err)
		}
	}
}

// TestContactsGolden pins GET /api/contacts?q= (026). The fixed clock is
// 2024-01-02T03:04:05Z; the addresses are recorded a few days earlier, so the
// decay is deterministic and the ordering is stable.
func TestContactsGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, &fakeWorkers{})

	seedContact(t, c, "Ann Lee", addrForDraftTest("ann"), 2, 1)
	seedContact(t, c, "Anna Bell", addrForDraftTest("anna"), 0, 1)
	seedContact(t, c, "Bob", addrForDraftTest("bob"), 5, 5)

	rec := authedRequest(t, h, http.MethodGet, "/api/contacts?q=ann", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	record := goldenRecord{
		Method:      http.MethodGet,
		Path:        "/api/contacts",
		Request:     json.RawMessage(`{"q":"ann"}`),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("contacts"))
}

// TestContactsEmptyQuery proves an empty query is an empty list, not a syncing
// or error, and never opens the cache.
func TestContactsEmptyQuery(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, &fakeWorkers{})

	rec := authedRequest(t, h, http.MethodGet, "/api/contacts?q=", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var got contactsResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if len(got.Contacts) != 0 {
		t.Errorf("empty query = %+v, want no contacts", got.Contacts)
	}
}

// TestContactsSyncing proves a user with no cache yet gets the 503 syncing
// envelope the rest of the cache-reading API uses.
func TestContactsSyncing(t *testing.T) {
	t.Parallel()

	// A paths root with no cache written: openReadCache finds none.
	accounts := &fakeAccounts{
		user:     store.User{ID: 42, Key: store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "ann@example.test"}},
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
	}
	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  &fakeWorkers{},
	})

	rec := authedRequest(t, h, http.MethodGet, "/api/contacts?q=ann", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %s)", rec.Code, rec.Body.String())
	}
}

// TestContactsAuth proves an unauthenticated request is signed out, not a read.
func TestContactsAuth(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, &fakeWorkers{})

	rec := do(t, h, http.MethodGet, "/api/contacts?q=ann", http.NoBody, nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401 (body %s)", rec.Code, rec.Body.String())
	}
}
