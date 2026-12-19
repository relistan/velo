package auth

import (
	"errors"
	"testing"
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
	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, &replacement); err != nil {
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

	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, nil); err != nil {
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
	err := h.mgr.UpdateSMTPCredentials(h.ctx, "not-a-cookie", &pass)
	if !errors.Is(err, ErrSignedOut) {
		t.Fatalf("UpdateSMTPCredentials(malformed) = %v, want ErrSignedOut", err)
	}
}
