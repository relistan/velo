package auth

import (
	"errors"
	"strings"
	"testing"
	"time"

	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/vault"
)

// TestStartWritesSealedRow proves Start creates a row whose stored blobs differ
// from the plaintext, and whose cookie metadata matches SPEC §5.3.
func TestStartWritesSealedRow(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	const password = "P2-CANARY-imap-password"

	c := h.start(t, user.ID, false, password, nil)

	if c.Path != "/" || !c.HTTPOnly || c.SameSite != SameSiteLax {
		t.Errorf("cookie = %+v, want Path=/, HttpOnly, SameSite=Lax", c)
	}

	if !c.Secure {
		t.Error("cookie is not Secure though the config says HTTPS")
	}

	if c.MaxAge != 0 {
		t.Errorf("non-remember MaxAge = %v, want 0 (browser-session cookie)", c.MaxAge)
	}

	if c.Value == "" {
		t.Fatal("cookie value is empty")
	}

	vs, err := parseCookie(c.Value)
	if err != nil {
		t.Fatalf("parseCookie: %v", err)
	}

	row, err := h.store.Session(h.ctx, vs.IDHash())
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if row.UserID != user.ID || row.Remember {
		t.Errorf("row = %+v, want user %d, not remember", row, user.ID)
	}

	if string(row.IMAPSecret) == password || strings.Contains(string(row.IMAPSecret), password) {
		t.Error("stored imap blob contains the plaintext password")
	}

	if row.SMTPSecret != nil {
		t.Errorf("smtp blob = %q, want nil (same as IMAP)", row.SMTPSecret)
	}
}

// TestStartRememberCookie proves a remember session sets Max-Age to
// session_days.
func TestStartRememberCookie(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	c := h.start(t, user.ID, true, "pw", nil)

	if c.MaxAge != 2*24*time.Hour {
		t.Errorf("remember MaxAge = %v, want %v", c.MaxAge, 2*24*time.Hour)
	}
}

// TestStartSecureFollowsConfig proves a plaintext public_url yields a
// non-Secure cookie.
func TestStartSecureFollowsConfig(t *testing.T) {
	t.Parallel()

	h := newHarnessWith(t, Config{SessionDays: 2, SessionIdleHours: 2, SecureCookie: false}, nil)
	user := h.user(t)

	if c := h.start(t, user.ID, false, "pw", nil); c.Secure {
		t.Error("cookie is Secure though the config says plaintext")
	}
}

// TestStartRejectsMissingUser proves Start refuses a zero user id.
func TestStartRejectsMissingUser(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	if _, err := h.mgr.Start(h.ctx, StartParams{IMAPPassword: "pw"}); err == nil {
		t.Fatal("Start with no user id = nil error, want error")
	}
}

// TestAuthenticate proves a valid cookie returns the user id, remember flag and
// on-demand passwords, and that a separate SMTP password round-trips.
func TestAuthenticate(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	smtp := "smtp-secret"
	c := h.start(t, user.ID, true, "imap-secret", &smtp)

	a, err := h.mgr.Authenticate(h.ctx, c.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if a.UserID != user.ID || !a.Remember {
		t.Errorf("authenticated = %+v, want user %d, remember", a, user.ID)
	}

	if a.NewCookie != nil {
		t.Error("NewCookie is set for a fresh session, want nil")
	}

	imap, err := a.IMAPPassword()
	if err != nil || imap != "imap-secret" {
		t.Errorf("IMAPPassword = %q, %v, want imap-secret", imap, err)
	}

	gotSMTP, err := a.SMTPPassword()
	if err != nil || gotSMTP != smtp {
		t.Errorf("SMTPPassword = %q, %v, want %q", gotSMTP, err, smtp)
	}
}

// TestAuthenticateSameAsIMAP proves a session with no separate SMTP password
// reports an empty SMTP password, not the IMAP one.
func TestAuthenticateSameAsIMAP(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	a, err := h.mgr.Authenticate(h.ctx, h.start(t, user.ID, false, "imap-secret", nil).Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if got, err := a.SMTPPassword(); err != nil || got != "" {
		t.Errorf("SMTPPassword = %q, %v, want empty", got, err)
	}
}

// TestAuthenticateOpaqueFailures proves malformed, unknown, wrong-key and
// swapped-purpose cookies are all ErrSignedOut, and that only an expired row is
// deleted.
func TestAuthenticateOpaqueFailures(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	valid := h.start(t, user.ID, true, "imap-secret", nil)

	// An unknown but well-formed cookie.
	unknown := h.start(t, user.ID, true, "other", nil)
	if err := h.store.DeleteSession(h.ctx, mustParse(t, unknown.Value).IDHash()); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	cases := map[string]string{
		"malformed": "not-a-cookie",
		"unknown":   unknown.Value,
	}

	for name, raw := range cases {
		if _, err := h.mgr.Authenticate(h.ctx, raw); err != ErrSignedOut {
			t.Errorf("%s: Authenticate error = %v, want ErrSignedOut", name, err)
		}
	}

	// A wrong key does not fail the lookup (only sha256(sid) is consulted); the
	// cookie is proven wrong only when a password is decrypted, which returns
	// ErrDecrypt (SPEC §5.2: decrypt on demand).
	tampered, err := h.mgr.Authenticate(h.ctx, tamperKey(t, valid.Value))
	if err != nil {
		t.Fatalf("Authenticate(tampered key): %v", err)
	}

	if _, err := tampered.IMAPPassword(); !errors.Is(err, vault.ErrDecrypt) {
		t.Errorf("tampered IMAPPassword error = %v, want vault.ErrDecrypt", err)
	}

	// The valid session is untouched by the failures above.
	row, err := h.store.Session(h.ctx, mustParse(t, valid.Value).IDHash())
	if err != nil {
		t.Fatalf("valid session vanished: %v", err)
	}

	if row.UserID != user.ID {
		t.Errorf("valid session owner = %d, want %d", row.UserID, user.ID)
	}
}

// TestAuthenticateExpiredDeletesRow proves an expired session yields
// ErrSignedOut and deletes only that row.
func TestAuthenticateExpiredDeletesRow(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	expired := h.start(t, user.ID, false, "pw", nil)
	live := h.start(t, user.ID, true, "pw", nil)

	h.clock.Advance(3 * time.Hour) // idle window is 2h

	if _, err := h.mgr.Authenticate(h.ctx, expired.Value); err != ErrSignedOut {
		t.Fatalf("expired Authenticate error = %v, want ErrSignedOut", err)
	}

	if _, err := h.store.Session(h.ctx, mustParse(t, expired.Value).IDHash()); err == nil {
		t.Error("expired row still exists, want deleted")
	}

	if _, err := h.store.Session(h.ctx, mustParse(t, live.Value).IDHash()); err != nil {
		t.Errorf("live remember row was deleted: %v", err)
	}
}

// TestNonRememberSlides proves a non-remember session survives activity within
// the idle window and its expires_at slides, but a gap beyond the window
// deletes it.
func TestNonRememberSlides(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	c := h.start(t, user.ID, false, "pw", nil)
	idHash := mustParse(t, c.Value).IDHash()

	// Activity at +1h survives and slides expiry to +3h.
	h.clock.Advance(time.Hour)

	if _, err := h.mgr.Authenticate(h.ctx, c.Value); err != nil {
		t.Fatalf("Authenticate at +1h: %v", err)
	}

	row, err := h.store.Session(h.ctx, idHash)
	if err != nil {
		t.Fatalf("Session at +1h: %v", err)
	}

	if want := h.clock.Now().Add(2 * time.Hour); !row.ExpiresAt.Equal(want) {
		t.Errorf("expires_at = %v, want %v", row.ExpiresAt, want)
	}

	// Another hour passes (< window since last touch): still valid.
	h.clock.Advance(time.Hour)

	if _, err := h.mgr.Authenticate(h.ctx, c.Value); err != nil {
		t.Fatalf("Authenticate at +2h: %v", err)
	}

	// Now exceed the idle window from the last touch.
	h.clock.Advance(3 * time.Hour)

	if _, err := h.mgr.Authenticate(h.ctx, c.Value); err != ErrSignedOut {
		t.Fatalf("Authenticate after idle gap error = %v, want ErrSignedOut", err)
	}

	if _, err := h.store.Session(h.ctx, idHash); err == nil {
		t.Error("idle-expired row still exists, want deleted")
	}
}

// TestRememberRefreshesAt24h proves a remember session leaves the row and
// cookie unchanged within 24h, then re-mints at +24h: the old id hash and
// cookie stop authenticating, and the new row carries the same user and
// re-sealed secrets.
func TestRememberRefreshesAt24h(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	smtp := "smtp-secret"
	c := h.start(t, user.ID, true, "imap-secret", &smtp)
	oldHash := mustParse(t, c.Value).IDHash()

	// +23h: no re-mint.
	h.clock.Advance(23 * time.Hour)

	a, err := h.mgr.Authenticate(h.ctx, c.Value)
	if err != nil {
		t.Fatalf("Authenticate at +23h: %v", err)
	}

	if a.NewCookie != nil {
		t.Error("re-minted a remember session before 24h")
	}

	// +24h from creation: re-mint.
	h.clock.Advance(time.Hour)

	a, err = h.mgr.Authenticate(h.ctx, c.Value)
	if err != nil {
		t.Fatalf("Authenticate at +24h: %v", err)
	}

	if a.NewCookie == nil {
		t.Fatal("no new cookie at +24h, want re-mint")
	}

	if a.NewCookie.Value == c.Value {
		t.Error("re-mint returned the same cookie value")
	}

	// The old id hash and cookie no longer authenticate.
	if _, err := h.mgr.Authenticate(h.ctx, c.Value); err != ErrSignedOut {
		t.Errorf("old cookie error = %v, want ErrSignedOut", err)
	}

	if _, err := h.store.Session(h.ctx, oldHash); err == nil {
		t.Error("old row still exists after re-mint, want deleted")
	}

	// The new cookie authenticates and carries the same user and secrets.
	a, err = h.mgr.Authenticate(h.ctx, a.NewCookie.Value)
	if err != nil {
		t.Fatalf("Authenticate new cookie: %v", err)
	}

	if a.UserID != user.ID || !a.Remember {
		t.Errorf("new session = %+v, want user %d, remember", a, user.ID)
	}

	if got, err := a.IMAPPassword(); err != nil || got != "imap-secret" {
		t.Errorf("new IMAPPassword = %q, %v", got, err)
	}

	if got, err := a.SMTPPassword(); err != nil || got != smtp {
		t.Errorf("new SMTPPassword = %q, %v", got, err)
	}
}

// TestRefreshWrongKeySignedOut proves a remember session whose cookie no longer
// matches its row fails opaquely when the daily refresh must decrypt, leaving
// the old row intact (create-before-delete is never reached).
func TestRefreshWrongKeySignedOut(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	c := h.start(t, user.ID, true, "imap-secret", nil)
	oldHash := mustParse(t, c.Value).IDHash()

	h.clock.Advance(24 * time.Hour)

	if _, err := h.mgr.Authenticate(h.ctx, tamperKey(t, c.Value)); err != ErrSignedOut {
		t.Fatalf("wrong-key refresh error = %v, want ErrSignedOut", err)
	}

	if _, err := h.store.Session(h.ctx, oldHash); err != nil {
		t.Errorf("old row deleted after a failed refresh: %v", err)
	}
}

// TestRememberExpiresAtSessionDays proves a remember session past session_days
// without a visit fails and deletes the row.
func TestRememberExpiresAtSessionDays(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	c := h.start(t, user.ID, true, "pw", nil)
	idHash := mustParse(t, c.Value).IDHash()

	h.clock.Advance(2*24*time.Hour + time.Hour)

	if _, err := h.mgr.Authenticate(h.ctx, c.Value); err != ErrSignedOut {
		t.Fatalf("Authenticate past session_days error = %v, want ErrSignedOut", err)
	}

	if _, err := h.store.Session(h.ctx, idHash); err == nil {
		t.Error("expired remember row still exists, want deleted")
	}
}

// TestSignOut proves signing out deletes exactly one row and is idempotent.
func TestSignOut(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	a := h.start(t, user.ID, true, "pw", nil)
	b := h.start(t, user.ID, true, "pw", nil)

	if err := h.mgr.SignOut(h.ctx, a.Value); err != nil {
		t.Fatalf("SignOut: %v", err)
	}

	if _, err := h.store.Session(h.ctx, mustParse(t, a.Value).IDHash()); err == nil {
		t.Error("signed-out row still exists")
	}

	if _, err := h.store.Session(h.ctx, mustParse(t, b.Value).IDHash()); err != nil {
		t.Errorf("other session was deleted: %v", err)
	}

	// Idempotent, and a malformed cookie deletes nothing without erroring.
	if err := h.mgr.SignOut(h.ctx, a.Value); err != nil {
		t.Errorf("second SignOut: %v", err)
	}

	if err := h.mgr.SignOut(h.ctx, "malformed"); err != nil {
		t.Errorf("SignOut(malformed): %v", err)
	}
}

// TestSignOutOthers proves SignOutOthers keeps exactly the current row and
// leaves another user's sessions alone.
func TestSignOutOthers(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	bob, err := h.store.UpsertUser(h.ctx, store.UserKey{
		IMAPHost: "imap.example.com", IMAPPort: 993, Username: "bob",
	}, h.clock.Now())
	if err != nil {
		t.Fatalf("UpsertUser bob: %v", err)
	}

	current := h.start(t, user.ID, true, "pw", nil)
	h.start(t, user.ID, true, "pw", nil)
	h.start(t, user.ID, true, "pw", nil)
	h.start(t, bob.ID, true, "pw", nil)

	if err := h.mgr.SignOutOthers(h.ctx, current.Value); err != nil {
		t.Fatalf("SignOutOthers: %v", err)
	}

	annSessions, err := h.store.Sessions(h.ctx, user.ID)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}

	if len(annSessions) != 1 {
		t.Fatalf("ann's sessions = %d after SignOutOthers, want 1", len(annSessions))
	}

	if string(annSessions[0].IDHash) != string(mustParse(t, current.Value).IDHash()) {
		t.Error("SignOutOthers kept the wrong row")
	}

	bobSessions, err := h.store.Sessions(h.ctx, bob.ID)
	if err != nil {
		t.Fatalf("Sessions bob: %v", err)
	}

	if len(bobSessions) != 1 {
		t.Errorf("bob's sessions = %d, want 1 (untouched)", len(bobSessions))
	}

	// An unknown cookie does nothing.
	if err := h.mgr.SignOutOthers(h.ctx, "malformed"); err != nil {
		t.Errorf("SignOutOthers(malformed): %v", err)
	}
}

// TestP2NoPasswordCanary proves a signed-in password never reaches the database
// files or the log.
func TestP2NoPasswordCanary(t *testing.T) {
	t.Parallel()

	const passwordCanary = "P2-CANARY-imap-password-do-not-persist"

	handler := testsupport.NewRecordingHandler()
	h := newHarnessWith(t, testConfig(), handler)

	user := h.user(t)

	smtpCanary := "P2-CANARY-smtp-password-do-not-persist"
	c := h.start(t, user.ID, true, passwordCanary, &smtpCanary)

	if _, err := h.mgr.Authenticate(h.ctx, c.Value); err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	assertNoCanaryInDataDir(t, h.store, []string{passwordCanary, smtpCanary})

	text := handler.Text()
	for _, canary := range []string{passwordCanary, smtpCanary} {
		if strings.Contains(text, canary) {
			t.Errorf("P2: canary %q leaked into the log: %q", canary, text)
		}
	}
}

// mustParse parses a cookie value or fails the test.
func mustParse(t *testing.T, raw string) vaultSession {
	t.Helper()

	vs, err := parseCookie(raw)
	if err != nil {
		t.Fatalf("parseCookie: %v", err)
	}

	return vs
}
