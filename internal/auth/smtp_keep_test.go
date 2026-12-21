package auth

import (
	"errors"
	"testing"
)

// The username-only SMTP update (velo-bf4, SPEC §5.6): the server never returns
// the separate password, so a client that only edits the login omits the
// password and the saved one is kept.

// TestUpdateSMTPUsernameKeepsPassword proves the username-only update changes
// the login and leaves the sealed separate password openable and unchanged.
func TestUpdateSMTPUsernameKeepsPassword(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	cookie := h.start(t, user.ID, true, "imap-secret", nil)

	pass := "relay-pass"
	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "relay-user", &pass); err != nil {
		t.Fatalf("UpdateSMTPCredentials: %v", err)
	}

	if err := h.mgr.UpdateSMTPUsername(h.ctx, cookie.Value, "other-user"); err != nil {
		t.Fatalf("UpdateSMTPUsername: %v", err)
	}

	authed, err := h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	got, err := authed.SMTPPassword()
	if err != nil || got != pass {
		t.Fatalf("password after username update = %q (%v), want %q kept", got, err, pass)
	}

	if authed.SMTPUsername != "other-user" || !authed.SMTPPasswordSet || !authed.SMTPCredentialsSet {
		t.Fatalf("after update = %q passwordSet=%v set=%v", authed.SMTPUsername, authed.SMTPPasswordSet, authed.SMTPCredentialsSet)
	}

	// Clearing the login alone keeps the password, which still counts as set.
	if err := h.mgr.UpdateSMTPUsername(h.ctx, cookie.Value, ""); err != nil {
		t.Fatalf("UpdateSMTPUsername clear login: %v", err)
	}

	gotPass, set := openSMTP(t, h, cookie.Value)
	if gotPass != pass || !set {
		t.Fatalf("after clearing login = %q set=%v, want %q kept and set", gotPass, set, pass)
	}
}

// TestUpdateSMTPUsernameUnknownCookie proves a malformed or unknown cookie is
// ErrSignedOut for the username-only update too.
func TestUpdateSMTPUsernameUnknownCookie(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	if err := h.mgr.UpdateSMTPUsername(h.ctx, "not-a-cookie", "x"); !errors.Is(err, ErrSignedOut) {
		t.Fatalf("UpdateSMTPUsername(malformed) = %v, want ErrSignedOut", err)
	}
}

// TestSMTPPasswordSetReflectsPassword proves SMTPPasswordSet is the narrow
// fact: false for a login alone, true once a password is sealed.
func TestSMTPPasswordSetReflectsPassword(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := h.user(t)

	cookie := h.start(t, user.ID, true, "imap-secret", nil)

	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "relay-user", nil); err != nil {
		t.Fatalf("username only: %v", err)
	}

	authed, err := h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if !authed.SMTPCredentialsSet || authed.SMTPPasswordSet {
		t.Fatalf("username only: set=%v passwordSet=%v, want true/false", authed.SMTPCredentialsSet, authed.SMTPPasswordSet)
	}

	pass := "relay-pass"
	if err := h.mgr.UpdateSMTPCredentials(h.ctx, cookie.Value, "relay-user", &pass); err != nil {
		t.Fatalf("with password: %v", err)
	}

	authed, err = h.mgr.Authenticate(h.ctx, cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	if !authed.SMTPPasswordSet {
		t.Fatal("passwordSet = false after sealing a password")
	}
}
