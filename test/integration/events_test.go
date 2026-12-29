//go:build integration

package integration

// This test exercises the event stream over a real HTTP boundary (TESTING §5.1,
// §2.2): a loopback httptest.NewServer serving the real api edge, a real SSE
// response read frame by frame off the wire, a publish through the hub, and a
// clean teardown. The unit tier drives the handler with a fake writer; here the
// bytes cross a socket.

import (
	"bufio"
	"context"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"github.com/jonboulle/clockwork"

	"velo/internal/api"
	"velo/internal/auth"
	"velo/internal/events"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// sseAuth authenticates one fixed cookie for user 42.
type sseAuth struct{}

func (sseAuth) Authenticate(_ context.Context, raw string) (auth.Authenticated, error) {
	if raw != "sid.key" {
		return auth.Authenticated{}, auth.ErrSignedOut
	}

	return auth.Authenticated{
		UserID:       42,
		IMAPPassword: func() (string, error) { return "canary-password", nil },
		SMTPPassword: func() (string, error) { return "", nil },
	}, nil
}

// UpdateSMTPCredentials is a no-op: the events route never sets credentials.
func (sseAuth) UpdateSMTPCredentials(context.Context, string, string, *string) error { return nil }

// UpdateSMTPUsername is a no-op for the same reason.
func (sseAuth) UpdateSMTPUsername(context.Context, string, string) error { return nil }

// SignOut and SignOutOthers are no-ops: the events route never signs out.
func (sseAuth) SignOut(context.Context, string) error       { return nil }
func (sseAuth) SignOutOthers(context.Context, string) error { return nil }

// sseAccounts answers the account lookups the auth edge makes.
type sseAccounts struct{}

func (sseAccounts) UserByID(_ context.Context, id int64) (store.User, error) {
	return store.User{
		ID:           id,
		Key:          store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		IMAPSecurity: "tls",
	}, nil
}

func (sseAccounts) Settings(_ context.Context, _ int64) (store.Settings, error) {
	return store.DefaultSettings(), nil
}

func (sseAccounts) SaveSettings(_ context.Context, _ int64, _ store.Settings) error { return nil }

func (sseAccounts) Paths() store.Paths { return store.NewPaths("") }

func (sseAccounts) ImageSenders(_ context.Context, _ int64) ([]string, error) {
	return nil, nil
}

func (sseAccounts) AddImageSender(_ context.Context, _ int64, _ string) error    { return nil }
func (sseAccounts) RemoveImageSender(_ context.Context, _ int64, _ string) error { return nil }

// sseWorkers is a no-op worker registry: the events route only touches the
// authenticator and the hub.
type sseWorkers struct{}

func (sseWorkers) Touch(int64) {}

// SetSMTPCredentials is a no-op: the events route never sets credentials.
func (sseWorkers) SetSMTPCredentials(int64, string, string, bool) {}

// SetSMTPUsername is a no-op for the same reason.
func (sseWorkers) SetSMTPUsername(int64, string) {}

// Stop is a no-op: the events route never clears a cache.
func (sseWorkers) Stop(context.Context, int64) error { return nil }

func (sseWorkers) Ensure(_ context.Context, _ worker.StartParams) error { return nil }

func (sseWorkers) Submit(
	_ context.Context, _ int64, _ *worker.Job, _ func(context.Context) error,
) (worker.JobResult, error) {
	return worker.JobResult{}, worker.ErrNoWorker
}

// SearchHits is unused by the events route; it holds none.
func (sseWorkers) SearchHits(int64, string) ([]int64, bool) { return nil, false }

// Enqueue is unused by the events route; it reports no worker.
func (sseWorkers) Enqueue(
	_ context.Context, _ int64, _ *worker.Job, _ func(context.Context) error,
) error {
	return worker.ErrNoWorker
}

// TestEventStreamOverHTTP proves /api/events streams a published event over a
// real socket and tears down cleanly when the hub closes (020, plan §5).
func TestEventStreamOverHTTP(t *testing.T) {
	t.Parallel()

	hub := events.New()
	clock := clockwork.NewRealClock()

	handler := api.New(api.Deps{
		Auth:     sseAuth{},
		Accounts: sseAccounts{},
		Workers:  sseWorkers{},
		Events:   hub,
		Clock:    clock,
		Logger:   slog.New(slog.DiscardHandler),
	})

	srv := httptest.NewServer(handler)
	defer srv.Close()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, srv.URL+"/api/events", nil)
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.AddCookie(&http.Cookie{Name: auth.CookieName, Value: "sid.key"})

	resp, err := srv.Client().Do(req)
	if err != nil {
		t.Fatalf("GET /api/events: %v", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusOK {
		t.Fatalf("status = %d, want 200", resp.StatusCode)
	}

	if ct := resp.Header.Get("Content-Type"); ct != "text/event-stream" {
		t.Fatalf("Content-Type = %q, want text/event-stream", ct)
	}

	reader := bufio.NewReader(resp.Body)

	// The handler subscribes before it writes the streaming header, so by the time
	// this client sees the 200 the subscription exists and a publish cannot race
	// it. No sleep is needed (TESTING §3.1).
	hub.Publish(42, events.Event{
		Name: events.NameCounts,
		Data: events.Counts{Folders: []events.CountsFolder{{ID: 1, Total: 3, Unread: 2}}},
	})

	gotEvent, err := readLine(t, reader)
	if err != nil {
		t.Fatalf("read event line: %v", err)
	}

	if gotEvent != "event: counts" {
		t.Fatalf("event line = %q, want %q", gotEvent, "event: counts")
	}

	gotData, err := readLine(t, reader)
	if err != nil {
		t.Fatalf("read data line: %v", err)
	}

	if !strings.HasPrefix(gotData, "data: ") || !strings.Contains(gotData, `"total":3`) {
		t.Fatalf("data line = %q, want the counts payload", gotData)
	}

	// Closing the hub ends the stream; the body must then report EOF, proving
	// the handler returned and did not leak (plan §5: close and assert teardown).
	hub.Close()

	drained := make(chan error, 1)

	go func() {
		_, drainErr := io.Copy(io.Discard, reader)
		drained <- drainErr
	}()

	// Watchdog only: a passing run reads EOF immediately. The timer is the
	// sanctioned testsupport.Await guard (TESTING §3.3), not a delay.
	if err := testsupport.Await(t, drained, testsupport.DefaultTimeout); err != nil {
		t.Fatalf("stream did not reach EOF after hub.Close: %v", err)
	}

	if err := resp.Body.Close(); err != nil {
		t.Fatalf("close body: %v", err)
	}
}

// readLine reads one newline-terminated line, failing on a read error.
func readLine(t *testing.T, r *bufio.Reader) (string, error) {
	t.Helper()

	line, err := r.ReadString('\n')
	if err != nil {
		return "", err
	}

	return strings.TrimRight(line, "\r\n"), nil
}
