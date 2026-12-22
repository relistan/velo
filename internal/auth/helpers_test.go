package auth

import (
	"bytes"
	"context"
	"log/slog"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/jonboulle/clockwork"

	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/vault"
)

// testConfig is a small but non-trivial session policy: a two-day remember
// lifetime and a two-hour idle lifetime.
func testConfig() Config {
	return Config{SessionDays: 2, SessionIdleHours: 2, SecureCookie: true}
}

// harness bundles a real store, the fake clock and a manager sharing one seeded
// random source, so a test drives time and randomness explicitly.
type harness struct {
	store *store.Velo
	clock *clockwork.FakeClock
	mgr   *Manager
	ctx   context.Context
}

// newHarness opens a real velo.db in t.TempDir() and builds a manager on it.
func newHarness(t *testing.T) *harness {
	t.Helper()

	return newHarnessWith(t, testConfig(), nil)
}

// newHarnessWith is newHarness with an explicit config and slog.Handler.
func newHarnessWith(t *testing.T, cfg Config, handler slog.Handler) *harness {
	t.Helper()

	var logger *slog.Logger
	if handler != nil {
		logger = slog.New(handler)
	}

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
	mgr := NewManager(v, clock, testsupport.Random(t), cfg)

	return &harness{store: v, clock: clock, mgr: mgr, ctx: context.Background()}
}

// user upserts a user with a generated key and returns it.
func (h *harness) user(t *testing.T) store.User {
	t.Helper()

	u, err := h.store.UpsertUser(h.ctx, store.UserKey{
		IMAPHost: "imap.example.com",
		IMAPPort: 993,
		Username: "ann",
	}, h.clock.Now())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	return u
}

// start starts a session and returns the cookie.
func (h *harness) start(t *testing.T, userID int64, remember bool, imap string, smtp *string) Cookie {
	t.Helper()

	c, err := h.mgr.Start(h.ctx, StartParams{
		UserID:       userID,
		Remember:     remember,
		IMAPPassword: imap,
		SMTPPassword: smtp,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	return c
}

// parseCookie is the test's name for vault.ParseCookieValue.
func parseCookie(raw string) (vault.Session, error) {
	return vault.ParseCookieValue(raw)
}

// vaultSession is the vault session type the tests inspect.
type vaultSession = vault.Session

// tamperKey returns the cookie with one base64url character of its key field
// changed, so the sid still names the row but the key no longer opens it: a
// well-formed cookie whose DB row does not match.
func tamperKey(t *testing.T, raw string) string {
	t.Helper()

	fields := strings.SplitN(raw, ".", 2)
	if len(fields) != 2 || len(fields[1]) == 0 {
		t.Fatalf("tamperKey: cookie %q is not two non-empty fields", raw)
	}

	const alphabet = "ABCDEFGHIJKLMNOPQRSTUVWXYZabcdefghijklmnopqrstuvwxyz0123456789-_"

	key := []byte(fields[1])
	at := len(key) / 2
	idx := strings.IndexByte(alphabet, key[at])
	key[at] = alphabet[(idx+1)%len(alphabet)]

	return fields[0] + "." + string(key)
}

// assertNoCanaryInDataDir scans every SQLite file in the store's data directory
// for each canary, so a password still living in velo.db or its WAL cannot pass
// vacuously (SPEC §5.2, TESTING §8.2).
func assertNoCanaryInDataDir(t *testing.T, v *store.Velo, canaries []string) {
	t.Helper()

	entries, err := os.ReadDir(v.Paths().DataDir())
	if err != nil {
		t.Fatalf("ReadDir: %v", err)
	}

	for _, entry := range entries {
		if entry.IsDir() {
			continue
		}

		name := entry.Name()
		if !strings.HasPrefix(name, "velo.db") {
			continue
		}

		data, err := os.ReadFile(filepath.Join(v.Paths().DataDir(), name))
		if err != nil {
			t.Fatalf("ReadFile %s: %v", name, err)
		}

		for _, canary := range canaries {
			if bytes.Contains(data, []byte(canary)) {
				t.Errorf("P2: canary %q found in %s", canary, name)
			}
		}
	}
}
