package signin

import (
	"context"
	"log/slog"
	"net/netip"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/keystore"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// testTimeout is the sign-in budget the harness uses. The fake clock never
// really elapses it: only Advance fires it.
const testTimeout = 15 * time.Second

// harness bundles a real store, the fake clock, a manager, a limiter and a fake
// mail server sharing one seeded random source, so a test drives time,
// randomness and the mail server explicitly.
type harness struct {
	store   *store.Velo
	clock   *clockwork.FakeClock
	mgr     *auth.Manager
	limit   *auth.Limiter
	mail    *imapctest.FakeMailServer
	svc     *Service
	keys    *keystore.Store
	events  []SignInEvent
	handler *testsupport.RecordingHandler
}

// newHarness opens a real velo.db in t.TempDir() and builds the service over a
// fake mail server.
func newHarness(t *testing.T) *harness {
	t.Helper()

	return newHarnessWith(t, defaultConfig(), imapctest.FullCapabilities())
}

// defaultConfig is a minimal but non-trivial service policy.
func defaultConfig() Config {
	return Config{
		IMAP:    Endpoint{Host: "imap.example.com", Port: 993, Security: imapc.SecurityTLS},
		SMTP:    Endpoint{Host: "smtp.example.com", Port: 587, Security: imapc.SecurityStartTLS},
		Timeout: testTimeout,
	}
}

// newHarnessWith is newHarness with an explicit config and capability set.
func newHarnessWith(t *testing.T, cfg Config, caps imapc.Capabilities) *harness {
	t.Helper()

	return newHarnessLimits(t, cfg, caps, auth.DefaultLimits())
}

// newHarnessLimits is newHarnessWith with explicit limiter limits, so the
// request-window test can drive a small window instead of sixty full sign-ins.
func newHarnessLimits(t *testing.T, cfg Config, caps imapc.Capabilities, limits auth.Limits) *harness {
	t.Helper()

	handler := testsupport.NewRecordingHandler()
	logger := slog.New(handler)

	dataDir := t.TempDir()
	if err := store.SeedVelo(context.Background(), dataDir); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	v, err := store.Open(context.Background(), dataDir, logger)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	clock := testsupport.NewClock(t)
	rand := testsupport.Random(t)

	mgr := auth.NewManager(v, clock, rand, auth.Config{
		SessionDays: 30, SessionIdleHours: 12, SecureCookie: true,
	})
	limit := auth.NewLimiter(clock, limits)

	mail := imapctest.NewFakeMailServer().
		SetCredentials("[REDACTED_EMAIL]", "canary-password").
		SetCapabilities(caps).
		SetStartTLS(true)

	svc := New(v, mgr, limit, mail, clock, cfg)

	// The key store reads a user's mailbox-held vault key (SPEC §5.6). It touches
	// the mailbox only for a user whose row holds a sealed SMTP password.
	keys := keystore.New(rand, clock, keystore.Config{Timeout: testTimeout})
	svc.Keys = keys

	h := &harness{
		store: v, clock: clock, mgr: mgr, limit: limit, mail: mail, svc: svc, keys: keys, handler: handler,
	}
	svc.OnSignIn = func(_ context.Context, ev SignInEvent) {
		h.events = append(h.events, ev)
	}

	return h
}

// testIP returns a fixed test client address for the request window.
func testIP() netip.Addr {
	return netip.MustParseAddr("10.0.0.1")
}

// goodRequest is a valid sign-in for the fake's credentials.
func goodRequest() Request {
	return Request{
		Username: "[REDACTED_EMAIL]",
		Password: "canary-password",
		ClientIP: testIP(),
	}
}
