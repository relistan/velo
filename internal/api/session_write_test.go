package api

import (
	"net/http"
	"os"
	"testing"

	"velo/internal/auth"
	"velo/internal/store"
)

// The session sign-out and clear-cache tests (031, SPEC §5.5, §9.5): DELETE
// /api/session signs this session out (clearing the cookie) or all others, and
// DELETE /api/cache stops the worker then removes this user's cache files,
// leaving velo.db/uploads intact. Both are behind CSRF + auth and per-user.

// TestDeleteSessionSelf proves a self sign-out calls SignOut and clears the
// cookie with a 204.
func TestDeleteSessionSelf(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	authFake := &fakeAuth{userID: 42}
	h := newAPITestServerWithAuth(t, accounts, nil, authFake)

	rec := authedRequest(t, h, http.MethodDelete, "/api/session", "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}

	if authFake.signOutCalls != 1 || authFake.signOutOthersCalls != 0 {
		t.Errorf("SignOut=%d SignOutOthers=%d, want 1/0", authFake.signOutCalls, authFake.signOutOthersCalls)
	}

	// The cookie is expired so the browser forgets it.
	cookies := rec.Result().Cookies()
	var found *http.Cookie

	for _, c := range cookies {
		if c.Name == auth.CookieName {
			found = c
		}
	}

	if found == nil {
		t.Fatal("no session cookie in the response")
	}

	if found.MaxAge >= 0 {
		t.Errorf("cookie MaxAge = %d, want negative (expired)", found.MaxAge)
	}
}

// TestDeleteSessionOthers proves ?others=1 keeps the current session and calls
// SignOutOthers, without clearing the cookie.
func TestDeleteSessionOthers(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	authFake := &fakeAuth{userID: 42}
	h := newAPITestServerWithAuth(t, accounts, nil, authFake)

	rec := authedRequest(t, h, http.MethodDelete, "/api/session?others=1", "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}

	if authFake.signOutOthersCalls != 1 || authFake.signOutCalls != 0 {
		t.Errorf("SignOutOthers=%d SignOut=%d, want 1/0", authFake.signOutOthersCalls, authFake.signOutCalls)
	}

	// The current cookie stays valid: no expiring cookie is set.
	for _, c := range rec.Result().Cookies() {
		if c.Name == auth.CookieName && c.MaxAge < 0 {
			t.Error("sign-out-everywhere must not clear the current session cookie")
		}
	}
}

// TestDeleteSessionRequiresCSRF proves DELETE /api/session is refused without the
// CSRF header pair.
func TestDeleteSessionRequiresCSRF(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	authFake := &fakeAuth{userID: 42}
	h := newAPITestServerWithAuth(t, accounts, nil, authFake)

	rec := authedRequest(t, h, http.MethodDelete, "/api/session", "", nil)
	if rec.Code != http.StatusForbidden {
		t.Errorf("status = %d, want 403", rec.Code)
	}

	if authFake.signOutCalls != 0 {
		t.Error("a CSRF-refused sign-out reached the manager")
	}
}

// TestDeleteCache proves DELETE /api/cache stops the worker and removes the
// user's cache files, leaving velo.db and uploads/ untouched (031, SPEC §9.5).
func TestDeleteCache(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	hash := accounts.user.Key.Hash()
	// The test server opened a real cache; seed an upload too.
	paths := accounts.paths
	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	uploadDir := paths.UploadsDir(hash)
	if err := os.MkdirAll(uploadDir, 0o700); err != nil {
		t.Fatalf("mkdir uploads: %v", err)
	}

	upload := uploadDir + "/keep.bin"
	if err := os.WriteFile(upload, []byte("data"), 0o600); err != nil {
		t.Fatalf("write upload: %v", err)
	}

	if err := os.WriteFile(paths.VeloDB(), []byte("db"), 0o600); err != nil {
		t.Fatalf("write velo.db: %v", err)
	}

	// Close the open cache handle before deleting the files so the test does not
	// leave a dangling writer (the production path stops the worker first).
	_ = c.Close()

	rec := authedRequest(t, h, http.MethodDelete, "/api/cache", "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, want 204 (body %s)", rec.Code, rec.Body.String())
	}

	if workers.stopCount() != 1 {
		t.Errorf("Stop calls = %d, want 1", workers.stopCount())
	}

	for _, suffix := range []string{"", "-wal", "-shm"} {
		if _, err := os.Stat(paths.CacheDB(hash) + suffix); !os.IsNotExist(err) {
			t.Errorf("cache file %q still present (err %v)", suffix, err)
		}
	}

	if _, err := os.Stat(upload); err != nil {
		t.Errorf("uploads/ must survive clear-cache: %v", err)
	}

	if _, err := os.Stat(paths.VeloDB()); err != nil {
		t.Errorf("velo.db must survive clear-cache: %v", err)
	}

	// A later authenticated request re-runs Ensure (the worker restarts and the
	// cache is rebuilt on first use), so the clear-cache contract is explicit at
	// the seam rather than inferred (plan-review note).
	ensuredBefore := workers.ensuredCount()
	if rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("session after clear-cache = %d, want 200", rec.Code)
	}

	if workers.ensuredCount() <= ensuredBefore {
		t.Error("a request after clear-cache did not re-run Ensure (no rebuild path)")
	}
}

// TestDeleteCacheIdempotent proves clearing an already-missing cache is a
// success.
func TestDeleteCacheIdempotent(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)
	_ = c.Close()

	for range 2 {
		rec := authedRequest(t, h, http.MethodDelete, "/api/cache", "", mutationHeaders())
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, want 204 (body %s)", rec.Code, rec.Body.String())
		}
	}
}

// TestCacheRequiresAuthAndCSRF proves DELETE /api/cache is behind both.
func TestCacheRequiresAuthAndCSRF(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)
	_ = c.Close()

	rec := authedRequest(t, h, http.MethodDelete, "/api/cache", "", nil)
	if rec.Code != http.StatusForbidden {
		t.Errorf("without CSRF = %d, want 403", rec.Code)
	}

	rec = do(t, h, http.MethodDelete, "/api/cache", nil, mutationHeaders())
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("signed out = %d, want 401", rec.Code)
	}

	if workers.stopCount() != 0 {
		t.Error("a refused clear-cache stopped the worker")
	}
}
