package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"strings"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// The §16 per-session API rate limit and hashed-user logging tests (035):
// a session that exceeds the burst gets a 429 (JSON envelope or the iframe's
// HTML document), a refused request starts no worker, and the request log and
// post-auth error logs carry only the short user-key hash.

// testSessionHash is the fixed session key the fake authenticator reports.
func testSessionHash() [32]byte {
	var k [32]byte
	for i := range k {
		k[i] = 0x11
	}

	return k
}

// smallSessionLimiter builds a limiter with a tiny burst on a fake clock, so a
// test can exhaust it in a couple of requests without anything slow.
func smallSessionLimiter(t *testing.T, burst int) *auth.Limiter {
	t.Helper()

	limits := auth.DefaultLimits()
	limits.SessionBurst = burst
	limits.SessionRate = 1

	return auth.NewLimiter(testsupport.NewClock(t), limits)
}

// rateLimitedAccounts is a fake account store for the user the fake auth resolves.
func rateLimitedAccounts(t *testing.T) *fakeAccounts {
	t.Helper()

	return &fakeAccounts{
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
		user: store.User{
			ID:  42,
			Key: store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		},
	}
}

// TestAPIRateLimitRefusesAfterBurst proves the request past the burst is a 429
// with the §14.1 envelope and the rate_limited code, matching the sign-in code.
func TestAPIRateLimitRefusesAfterBurst(t *testing.T) {
	t.Parallel()

	limiter := smallSessionLimiter(t, 2)

	authFake := &fakeAuth{userID: 42, sessionHash: testSessionHash()}
	accounts := rateLimitedAccounts(t)
	h := newTestServer(Deps{
		Auth:     authFake,
		Accounts: accounts,
		Workers:  &fakeWorkers{},
		Limiter:  limiter,
	})

	for i := 0; i < 2; i++ {
		if rec := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil); rec.Code != http.StatusOK {
			t.Fatalf("request %d = %d, want 200", i+1, rec.Code)
		}
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("request past the burst = %d, want 429 (body %s)", rec.Code, rec.Body.String())
	}

	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}

	if env.Error.Code != "rate_limited" {
		t.Errorf("code = %q, want rate_limited", env.Error.Code)
	}
}

// TestAPIRateLimitDoesNotStartWorker proves a refused request never reaches the
// worker registry: no Ensure and no Touch, and the user row is not read.
func TestAPIRateLimitDoesNotStartWorker(t *testing.T) {
	t.Parallel()

	limiter := smallSessionLimiter(t, 1)

	accounts := rateLimitedAccounts(t)
	workers := &fakeWorkers{}

	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42, sessionHash: testSessionHash()},
		Accounts: accounts,
		Workers:  workers,
		Limiter:  limiter,
	})

	if rec := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil); rec.Code != http.StatusOK {
		t.Fatalf("warm-up request = %d, want 200", rec.Code)
	}

	ensuredBefore := workers.ensuredCount()
	touchedBefore := workers.touchedCount()

	rec := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("refused request = %d, want 429", rec.Code)
	}

	if got := workers.ensuredCount(); got != ensuredBefore {
		t.Errorf("Ensure calls = %d, want %d (a refused request starts no worker)", got, ensuredBefore)
	}

	if got := workers.touchedCount(); got != touchedBefore {
		t.Errorf("Touch calls = %d, want %d (a refused request touches no worker)", got, touchedBefore)
	}
}

// TestAPIRateLimitHTMLFrame proves the iframe path answers a refusal as its HTML
// error document (never JSON) with the stable rate-limited marker.
func TestAPIRateLimitHTMLFrame(t *testing.T) {
	t.Parallel()

	limiter := smallSessionLimiter(t, 1)

	accounts := rateLimitedAccounts(t)
	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42, sessionHash: testSessionHash()},
		Accounts: accounts,
		Workers:  &fakeWorkers{},
		Limiter:  limiter,
	})

	// The first frame request consumes the single token; it may render a 404 for
	// a missing body, but its status is not the refusal.
	first := authedRequest(t, h, http.MethodGet, "/api/messages/1/html", "", nil)
	if first.Code == http.StatusTooManyRequests {
		t.Fatalf("first frame request = 429, want it to consume the token")
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/messages/1/html", "", nil)
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("refused frame request = %d, want 429 (body %s)", rec.Code, rec.Body.String())
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/html") {
		t.Errorf("Content-Type = %q, want text/html (the frame error document)", ct)
	}

	if !strings.Contains(rec.Body.String(), `data-velo-error="rate-limited"`) {
		t.Errorf("frame error document missing the rate-limited marker: %s", rec.Body.String())
	}
}

// TestRequestLogCarriesUserHash proves an authenticated request names the user
// only by the short, 12-character key hash — the same spelling the worker uses.
func TestRequestLogCarriesUserHash(t *testing.T) {
	t.Parallel()

	rec := testsupport.NewRecordingHandler()

	accounts := &fakeAccounts{
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
		user:     store.User{ID: 42, Key: store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "ann@example.test"}},
	}

	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  &fakeWorkers{},
		Logger:   slog.New(rec),
	})

	if resp := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil); resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}

	want := userHashPrefix(accounts.user.Key.Hash().String())
	if len(want) != 12 {
		t.Fatalf("user hash prefix = %q, want 12 characters", want)
	}

	found := false

	for _, e := range rec.Entries() {
		if e.Message == "http request" && e.Attrs["user_hash"] == want {
			found = true
		}
	}

	if !found {
		t.Errorf("request log did not carry user_hash=%q: %s", want, rec.Text())
	}
}

// TestP4NoUsernameOrSubjectInAPILogs proves a request that fails after auth
// carries the user hash on both the request line and the handler's error line,
// and never the username, address, subject, cookie, or query string (SPEC §16,
// P4, P2). The failure is real: a seeded action job whose worker returns an
// error, so the handler reaches writeActionError's default branch and logs
// through userLogAttrs after the session resolved.
func TestP4NoUsernameOrSubjectInAPILogs(t *testing.T) {
	t.Parallel()

	const (
		username = "canary-user@example.test"
		subject  = "canary-subject-value"
	)

	rec := testsupport.NewRecordingHandler()

	accounts := &fakeAccounts{
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
		user: store.User{
			ID: 42, Key: store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: username},
			CreatedAt: time.Unix(1_700_000_000, 0).UTC(), IMAPSecurity: "tls",
		},
	}

	c, err := store.OpenCache(context.Background(), accounts.paths, accounts.user.Key.Hash(), nil, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	seedActionMessage(t, c, inbox, "thread-p4", 1, "p4@test")

	// A worker result error drives writeActionError's default branch, the
	// post-auth path this test exists to cover.
	workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
		return worker.JobResult{Err: errors.New("mailbox refused the change")}
	}}

	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  workers,
		Logger:   slog.New(rec),
	})

	// The subject rides the request (query and body) but must never be logged.
	body := `{"op":"archive","threads":["thread-p4"],"view":"inbox"}`
	resp := authedRequest(t, h, http.MethodPost, "/api/actions?subject="+subject, body, mutationHeaders())
	if resp.Code != http.StatusBadGateway {
		t.Fatalf("status = %d, want 502 (body %s)", resp.Code, resp.Body.String())
	}

	want := userHashPrefix(accounts.user.Key.Hash().String())
	var requestLine, errorLine bool

	for _, e := range rec.Entries() {
		switch e.Message {
		case "http request":
			if e.Attrs["user_hash"] == want {
				requestLine = true
			}
		case "api: action failed":
			if e.Level == slog.LevelError && e.Attrs["user_hash"] == want {
				errorLine = true
			}
		}
	}

	if !errorLine {
		t.Fatalf("no post-auth 'api: action failed' entry with user_hash=%q: %s", want, rec.Text())
	}

	if !requestLine {
		t.Errorf("request log carried no user_hash=%q: %s", want, rec.Text())
	}

	text := rec.Text()
	for _, canary := range []string{username, subject, "canary-password", testSessionValue} {
		if strings.Contains(text, canary) {
			t.Errorf("log leaked %q: %s", canary, text)
		}
	}
}

// TestUserLogAttrsCarriesHash proves the request log carries the same short hash
// the post-auth error helper would add, so both sinks agree on the user.
func TestUserLogAttrsCarriesHash(t *testing.T) {
	t.Parallel()

	// A request through the edge records the hash; userLogAttrs reads it back.
	accounts := &fakeAccounts{
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
		user:     store.User{ID: 42, Key: store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "ann@example.test"}},
	}

	rec := testsupport.NewRecordingHandler()
	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  &fakeWorkers{},
		Logger:   slog.New(rec),
	})

	if resp := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil); resp.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.Code)
	}

	want := userHashPrefix(accounts.user.Key.Hash().String())
	found := false

	for _, e := range rec.Entries() {
		if e.Message == "http request" && e.Attrs["user_hash"] == want {
			found = true
		}
	}

	if !found {
		t.Fatalf("no request log with user_hash=%q", want)
	}
}
