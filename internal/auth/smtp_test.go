package auth

import (
	"errors"
	"strings"
	"testing"
	"time"
)

// The SMTP credential-update policy (025, SPEC §5.6): a session's separate SMTP
// password is replaced and cleared without rotating its cookie, and another
// session is unaffected.

// openSMTP authenticates raw and returns the session's SMTP password and its
// "set" flag.
func openSMTP(t *testing.T, h *harness, raw string) (string, bool) {
	t.Helper()

	authed, err := h.mgr.Authenticate(h.ctx, raw)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	pass, err := authed.SMTPPassword()
	if err != nil {
		t.Fatalf("SMTPPassword: %v", err)
	}

	return pass, authed.SMTPCredentialsSet
}

// TestUpdateSMTPCredentialsReplaces proves a session's SMTP password is replaced
// under its existing key, without rotating the cookie, and a second session is
// unaffected (SPEC §5.6).
func TestUpdateSMTPCredentialsReplaces(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	original := "smtp-original"
	cookie := h.start(t, user.ID, true, "imap-secret", &original)

	// A second, independent session with its own SMTP password.
	otherSMTP := "smtp-other"
	otherCookie := h.start(t, user.ID, true, "imap-secret", &otherSMTP)

	replacement := "smtp-replaced"
	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "", &replacement); err != nil {
		t.Fatalf("UpdateSMTPCredentials: %v", err)
	}

	// The cookie value is unchanged (no NewSession, no rotation); the password is
	// the replacement.
	got, set := openSMTP(t, h, cookie.Value)
	if !set || got != replacement {
		t.Fatalf("this session SMTP = %q set=%v, want %q set", got, set, replacement)
	}

	// The other session keeps its own secret.
	otherGot, otherSet := openSMTP(t, h, otherCookie.Value)
	if !otherSet || otherGot != otherSMTP {
		t.Fatalf("other session SMTP = %q set=%v, want %q", otherGot, otherSet, otherSMTP)
	}
}

// TestClearSMTPCredentials proves clearing returns the session to "same as IMAP"
// without touching its IMAP password (SPEC §5.6).
func TestClearSMTPCredentials(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	smtp := "smtp-secret"
	cookie := h.start(t, user.ID, true, "imap-secret", &smtp)

	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "", nil); err != nil {
		t.Fatalf("clear: %v", err)
	}

	got, set := openSMTP(t, h, cookie.Value)
	if set || got != "" {
		t.Fatalf("cleared SMTP = %q set=%v, want empty/unset", got, set)
	}

	// The IMAP password still opens.
	authed, err := h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	imap, err := authed.IMAPPassword()
	if err != nil {
		t.Fatalf("IMAPPassword: %v", err)
	}

	if imap != "imap-secret" {
		t.Fatalf("IMAP password = %q, want imap-secret", imap)
	}
}

// TestUpdateSMTPCredentialsUnknownCookie proves a malformed or unknown cookie is
// ErrSignedOut.
func TestUpdateSMTPCredentialsUnknownCookie(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	pass := "x"
	err := h.mgr.UpdateSMTPCredentials(h.ctx, "not-a-cookie", "", &pass)
	if !errors.Is(err, ErrSignedOut) {
		t.Fatalf("UpdateSMTPCredentials(malformed) = %v, want ErrSignedOut", err)
	}
}

// startWithSMTPUsername starts a session carrying a separate SMTP login.
func (h *harness) startWithSMTPUsername(
	t *testing.T, userID int64, username string, smtp *string,
) Cookie {
	t.Helper()

	c, err := h.mgr.Start(h.ctx, StartParams{
		UserID:       userID,
		Remember:     true,
		IMAPPassword: "imap-secret",
		SMTPUsername: username,
		SMTPPassword: smtp,
	})
	if err != nil {
		t.Fatalf("Start: %v", err)
	}

	return c
}

// TestSMTPUsernameRoundTrip proves a separate SMTP login set at sign-in comes
// back from Authenticate, flags the session as having separate credentials even
// with no separate password, and leaves the password hook on "same as IMAP"
// (SPEC §5.6).
func TestSMTPUsernameRoundTrip(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	cookie := h.startWithSMTPUsername(t, user.ID, "send-only", nil)

	authed, err := h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if authed.SMTPUsername != "send-only" || !authed.SMTPCredentialsSet {
		t.Fatalf("username = %q set=%v, want send-only set", authed.SMTPUsername, authed.SMTPCredentialsSet)
	}

	if pass, err := authed.SMTPPassword(); err != nil || pass != "" || authed.SMTPPasswordSet {
		t.Fatalf("SMTPPassword = %q, %v set=%v, want empty and unset (same as IMAP)",
			pass, err, authed.SMTPPasswordSet)
	}
}

// TestSMTPUsernameDefaultsEmpty proves a session with no separate login reports
// "" so the sender falls back to the IMAP username (SPEC §5.6).
func TestSMTPUsernameDefaultsEmpty(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	authed, err := h.mgr.Authenticate(h.ctx, h.start(t, user.ID, true, "imap-secret", nil).Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if authed.SMTPUsername != "" || authed.SMTPCredentialsSet {
		t.Fatalf("username = %q set=%v, want empty/unset", authed.SMTPUsername, authed.SMTPCredentialsSet)
	}
}

// TestUpdateSMTPCredentialsSetsUsername proves the update replaces login and
// password together, and that clearing removes both without rotating the cookie.
func TestUpdateSMTPCredentialsSetsUsername(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	cookie := h.start(t, user.ID, true, "imap-secret", nil)

	pass := "relay-pass"
	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "relay-user", &pass); err != nil {
		t.Fatalf("UpdateSMTPCredentials: %v", err)
	}

	authed, err := h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	got, err := authed.SMTPPassword()
	if err != nil || got != pass || authed.SMTPUsername != "relay-user" || !authed.SMTPCredentialsSet {
		t.Fatalf("after update = %q/%q (%v) set=%v", authed.SMTPUsername, got, err, authed.SMTPCredentialsSet)
	}

	// Username only: the password reverts to same-as-IMAP.
	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "relay-user", nil); err != nil {
		t.Fatalf("UpdateSMTPCredentials username only: %v", err)
	}

	gotPass, set := openSMTP(t, h, cookie.Value)
	if gotPass != "" || !set {
		t.Fatalf("username-only SMTP = %q set=%v, want empty password, set", gotPass, set)
	}

	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "", nil); err != nil {
		t.Fatalf("clear: %v", err)
	}

	authed, err = h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate after clear: %v", err)
	}

	if authed.SMTPUsername != "" || authed.SMTPCredentialsSet {
		t.Fatalf("cleared = %q set=%v, want empty/unset", authed.SMTPUsername, authed.SMTPCredentialsSet)
	}
}

// TestRefreshCarriesSMTPUsername proves the daily re-mint of a remember session
// copies the separate login to the new row (SPEC §5.3, §5.6).
func TestRefreshCarriesSMTPUsername(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	smtp := "relay-pass"
	cookie := h.startWithSMTPUsername(t, user.ID, "relay-user", &smtp)

	h.clock.Advance(25 * time.Hour)

	authed, err := h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if authed.NewCookie == nil {
		t.Fatal("no re-mint at +25h")
	}

	authed, err = h.mgr.Authenticate(h.ctx, authed.NewCookie.Value)
	if err != nil {
		t.Fatalf("Authenticate new cookie: %v", err)
	}

	if authed.SMTPUsername != "relay-user" {
		t.Fatalf("re-minted SMTPUsername = %q, want relay-user", authed.SMTPUsername)
	}
}

// TestNormalizeSMTPUsername proves the login stored for a session is trimmed and
// collapses to "" (same as IMAP) when blank or equal to the IMAP username.
func TestNormalizeSMTPUsername(t *testing.T) {
	t.Parallel()

	tests := []struct{ in, imap, want string }{
		{"relay", "ann", "relay"},
		{"  relay\t", "ann", "relay"},
		{"", "ann", ""},
		{"   ", "ann", ""},
		{"ann", "ann", ""},
		{" ann ", "ann", ""},
	}

	for _, tt := range tests {
		got, err := NormalizeSMTPUsername(tt.in, tt.imap)
		if err != nil || got != tt.want {
			t.Errorf("NormalizeSMTPUsername(%q, %q) = %q, %v, want %q", tt.in, tt.imap, got, err, tt.want)
		}
	}
}

// TestNormalizeSMTPUsernameRejects proves a login with a control character
// (CR, LF, NUL, tab, C1), invalid UTF-8 or more than 254 bytes is refused with
// an error that does not echo the value (SPEC §5.6).
func TestNormalizeSMTPUsernameRejects(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"cr":            "relay\rx",
		"lf":            "relay\nx",
		"crlf injected": "relay\r\nRCPT TO:<x@y>",
		"nul":           "relay\x00x",
		"tab":           "re\tlay",
		"c1 control":    "relay\u0085x",
		"invalid utf8":  "relay\xffx",
		"too long":      strings.Repeat("a", 255),
	}

	for name, in := range tests {
		got, err := NormalizeSMTPUsername(in, "ann")
		if !errors.Is(err, ErrInvalidSMTPUsername) || got != "" {
			t.Errorf("%s: NormalizeSMTPUsername = %q, %v, want ErrInvalidSMTPUsername", name, got, err)
		}

		if err != nil && strings.Contains(err.Error(), "relay") {
			t.Errorf("%s: error echoes the value: %v", name, err)
		}
	}

	// The cap is inclusive: exactly 254 bytes is fine.
	if _, err := NormalizeSMTPUsername(strings.Repeat("a", 254), "ann"); err != nil {
		t.Errorf("254-byte login = %v, want accepted", err)
	}
}
