package api

import (
	"context"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/auth"
	"velo/internal/events"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// sseWriter is a streaming http.ResponseWriter for directly driving the SSE
// handler without a socket (TESTING §5.1: handler unit tier). Each Write is
// captured verbatim on a channel so a test can read a frame or a keep-alive
// comment as it is flushed.
type sseWriter struct {
	header http.Header
	status int

	ch chan string
}

func newSSEWriter() *sseWriter {
	return &sseWriter{header: make(http.Header), ch: make(chan string, 16)}
}

func (w *sseWriter) Header() http.Header { return w.header }

func (w *sseWriter) WriteHeader(status int) { w.status = status }

func (w *sseWriter) Write(b []byte) (int, error) {
	select {
	case w.ch <- string(b):
	default:
	}

	return len(b), nil
}

func (w *sseWriter) Flush() {}

// newEventsTestServer builds an edge whose /api/events route uses the supplied
// hub and clock, with an authenticator for user 42.
func newEventsTestServer(t *testing.T, hub *events.Hub, clock clockwork.Clock) (http.Handler, *fakeWorkers) {
	t.Helper()

	accounts := &fakeAccounts{
		user: store.User{
			ID:           42,
			Key:          store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
			CreatedAt:    time.Unix(1_700_000_000, 0).UTC(),
			IMAPSecurity: "tls",
		},
		settings: store.DefaultSettings(),
	}

	workers := &fakeWorkers{}

	return newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  workers,
		Events:   hub,
		Clock:    clock,
	}), workers
}

// eventsRequest builds an authenticated GET /api/events request bound to ctx.
func eventsRequest(t *testing.T, ctx context.Context) *http.Request {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, "/api/events", nil).WithContext(ctx)
	req.Header.Set("Cookie", auth.CookieName+"="+testSessionValue)

	return req
}

// TestServeEventsWritesFrame proves an event published to the hub reaches the
// wire as an `event:`/`data:` frame with the §14.3 payload (020, plan §5).
func TestServeEventsWritesFrame(t *testing.T) {
	t.Parallel()

	hub := events.New()
	clock := clockwork.NewFakeClockAt(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	h, _ := newEventsTestServer(t, hub, clock)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newSSEWriter()
	done := make(chan struct{})

	go func() {
		defer close(done)
		h.ServeHTTP(w, eventsRequest(t, ctx))
	}()

	// The handler subscribes and then arms the keep-alive timer; once the timer
	// exists the subscription is live, so a publish cannot race it.
	if err := clock.BlockUntilContext(ctx, 1); err != nil {
		t.Fatalf("BlockUntil timer: %v", err)
	}

	hub.Publish(42, events.Event{
		Name: events.NameCounts,
		Data: events.Counts{Folders: []events.CountsFolder{{ID: 1, Total: 3, Unread: 2}}},
	})

	frame := awaitFrame(t, w.ch)
	if frame != "event: counts\ndata: {\"folders\":[{\"id\":1,\"total\":3,\"unread\":2}]}\n\n" {
		t.Fatalf("frame = %q, want the counts frame", frame)
	}

	if ct := w.header.Get("Content-Type"); ct != "text/event-stream" {
		t.Errorf("Content-Type = %q, want text/event-stream", ct)
	}

	if cc := w.header.Get("Cache-Control"); cc != "no-cache" {
		t.Errorf("Cache-Control = %q, want no-cache", cc)
	}

	if xa := w.header.Get("X-Accel-Buffering"); xa != "no" {
		t.Errorf("X-Accel-Buffering = %q, want no", xa)
	}

	cancel()
	awaitDone(t, done)
}

// TestServeEventsKeepAlive proves the injected clock drives the 25 s keep-alive
// comment, and that it is a comment, never an event (020, plan §5).
func TestServeEventsKeepAlive(t *testing.T) {
	t.Parallel()

	hub := events.New()
	clock := clockwork.NewFakeClockAt(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	h, _ := newEventsTestServer(t, hub, clock)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newSSEWriter()
	done := make(chan struct{})

	go func() {
		defer close(done)
		h.ServeHTTP(w, eventsRequest(t, ctx))
	}()

	if err := clock.BlockUntilContext(ctx, 1); err != nil {
		t.Fatalf("BlockUntil timer: %v", err)
	}

	clock.Advance(keepAliveInterval)

	frame := awaitFrame(t, w.ch)
	if frame != ": keep-alive\n\n" {
		t.Fatalf("keep-alive frame = %q, want the comment", frame)
	}

	cancel()
	awaitDone(t, done)
}

// TestServeEventsTouchesWorkerWhileStreamOpen proves an open event stream
// counts as activity (SPEC §7): the handler touches the worker on subscribe and
// on every keep-alive tick, so a worker cannot idle-stop under a live stream.
func TestServeEventsTouchesWorkerWhileStreamOpen(t *testing.T) {
	t.Parallel()

	hub := events.New()
	clock := clockwork.NewFakeClockAt(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	h, workers := newEventsTestServer(t, hub, clock)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	w := newSSEWriter()
	done := make(chan struct{})

	go func() {
		defer close(done)
		h.ServeHTTP(w, eventsRequest(t, ctx))
	}()

	if err := clock.BlockUntilContext(ctx, 1); err != nil {
		t.Fatalf("BlockUntil timer: %v", err)
	}

	// One touch from authentication and one from the stream subscribing.
	if got := workers.touchedCount(); got != 2 {
		t.Fatalf("Touch calls after subscribe = %d, want 2 (auth plus stream)", got)
	}

	for i := range 2 {
		// The handler re-arms after writing the frame: wait, or the advance is lost.
		if err := clock.BlockUntilContext(ctx, 1); err != nil {
			t.Fatalf("BlockUntil re-armed timer: %v", err)
		}

		clock.Advance(keepAliveInterval)

		if frame := awaitFrame(t, w.ch); frame != ": keep-alive\n\n" {
			t.Fatalf("keep-alive frame = %q, want the comment", frame)
		}

		if got, want := workers.touchedCount(), 3+i; got != want {
			t.Fatalf("Touch calls after keep-alive %d = %d, want %d", i+1, got, want)
		}
	}

	cancel()
	awaitDone(t, done)
}

// TestServeEventsStopsOnCancel proves a client disconnect returns the handler
// and stops its keep-alive timer (020, plan §3 goleak hazard).
func TestServeEventsStopsOnCancel(t *testing.T) {
	t.Parallel()

	hub := events.New()
	clock := clockwork.NewFakeClockAt(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	h, _ := newEventsTestServer(t, hub, clock)

	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan struct{})

	go func() {
		defer close(done)
		h.ServeHTTP(newSSEWriter(), eventsRequest(t, ctx))
	}()

	if err := clock.BlockUntilContext(ctx, 1); err != nil {
		t.Fatalf("BlockUntil timer: %v", err)
	}

	cancel()
	awaitDone(t, done)
}

// TestServeEventsHubCloseReturns proves closing the hub ends the stream so
// shutdown drains promptly (020, plan §3).
func TestServeEventsHubCloseReturns(t *testing.T) {
	t.Parallel()

	hub := events.New()
	clock := clockwork.NewFakeClockAt(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
	h, _ := newEventsTestServer(t, hub, clock)

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})

	go func() {
		defer close(done)
		h.ServeHTTP(newSSEWriter(), eventsRequest(t, ctx))
	}()

	if err := clock.BlockUntilContext(ctx, 1); err != nil {
		t.Fatalf("BlockUntil timer: %v", err)
	}

	hub.Close()
	awaitDone(t, done)
}

// TestServeEventsSignedOut proves authentication runs before any streaming
// header, so a signed-out request is the normal 401 JSON (plan §3).
func TestServeEventsSignedOut(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{
		user:     store.User{ID: 42, Key: store.UserKey{Username: "[REDACTED_EMAIL]"}},
		settings: store.DefaultSettings(),
	}

	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 0}, // every cookie signed out
		Accounts: accounts,
		Workers:  &fakeWorkers{},
		Events:   events.New(),
	})

	rec := authedRequest(t, h, http.MethodGet, "/api/events", "", nil)
	if rec.Code != http.StatusUnauthorized {
		t.Fatalf("status = %d, want 401", rec.Code)
	}

	if ct := rec.Header().Get("Content-Type"); !strings.Contains(ct, "application/json") {
		t.Errorf("Content-Type = %q, want a JSON envelope, never a stream", ct)
	}
}

// TestServeEventsUnavailable proves a nil hub is a 503, not a hang.
func TestServeEventsUnavailable(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{
		user:     store.User{ID: 42, Key: store.UserKey{Username: "[REDACTED_EMAIL]"}},
		settings: store.DefaultSettings(),
	}

	h := newTestServer(Deps{Auth: &fakeAuth{userID: 42}, Accounts: accounts, Workers: &fakeWorkers{}})

	rec := authedRequest(t, h, http.MethodGet, "/api/events", "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}
}

// awaitFrame reads the next streamed write or fails the test.
func awaitFrame(t *testing.T, ch <-chan string) string {
	t.Helper()

	return testsupport.Await(t, ch, testsupport.DefaultTimeout)
}

// awaitDone waits for the handler goroutine to return.
func awaitDone(t *testing.T, done <-chan struct{}) {
	t.Helper()

	testsupport.Await(t, done, testsupport.DefaultTimeout)
}
