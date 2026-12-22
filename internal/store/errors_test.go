package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

// TestOperationsOnClosedStore proves every method reports a database error
// rather than panicking once the handle is closed.
func TestOperationsOnClosedStore(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	dataDir := t.TempDir()
	if err := SeedVelo(ctx, dataDir); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	v, err := Open(ctx, dataDir, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	user, err := v.UpsertUser(ctx, UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}, testNow())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	if err := v.Close(); err != nil {
		t.Fatalf("Close: %v", err)
	}

	session := Session{
		IDHash:     bytes.Repeat([]byte{1}, 32),
		UserID:     user.ID,
		CreatedAt:  testNow(),
		ExpiresAt:  testNow().Add(time.Hour),
		LastSeenAt: testNow(),
		IMAPSecret: []byte("sealed"),
	}

	checks := map[string]error{
		"UpsertUser": func() error {
			_, err := v.UpsertUser(ctx, UserKey{IMAPHost: "h", IMAPPort: 1, Username: "u"}, testNow())
			return err
		}(),
		"User":          func() error { _, err := v.User(ctx, user.Key); return err }(),
		"DeleteUser":    func() error { return v.DeleteUser(ctx, user.ID) }(),
		"CreateSession": func() error { return v.CreateSession(ctx, session) }(),
		"Session":       func() error { _, err := v.Session(ctx, session.IDHash); return err }(),
		"Sessions":      func() error { _, err := v.Sessions(ctx, user.ID); return err }(),
		"DeleteSession": func() error { return v.DeleteSession(ctx, session.IDHash) }(),
		"TouchSession": func() error {
			return v.TouchSession(ctx, session.IDHash, testNow(), testNow().Add(time.Hour))
		}(),
		"DeleteAllSessions": func() error { return v.DeleteAllSessions(ctx, user.ID) }(),
		"DeleteOtherSessions": func() error {
			return v.DeleteOtherSessions(ctx, user.ID, session.IDHash)
		}(),
		"Settings": func() error { _, err := v.Settings(ctx, user.ID); return err }(),
		"SaveSettings": func() error {
			return v.SaveSettings(ctx, user.ID, DefaultSettings())
		}(),
		"FolderRoles": func() error { _, err := v.FolderRoles(ctx, user.ID); return err }(),
		"SetFolderRole": func() error {
			return v.SetFolderRole(ctx, user.ID, RoleSent, "Sent")
		}(),
		"DeleteFolderRole":  func() error { return v.DeleteFolderRole(ctx, user.ID, RoleSent) }(),
		"ImageSenders":      func() error { _, err := v.ImageSenders(ctx, user.ID); return err }(),
		"AddImageSender":    func() error { return v.AddImageSender(ctx, user.ID, "a") }(),
		"RemoveImageSender": func() error { return v.RemoveImageSender(ctx, user.ID, "a") }(),
		"EnsureSecret": func() error {
			_, err := v.EnsureSecret(ctx, "image_proxy", 32, bytes.NewReader(make([]byte, 32)))
			return err
		}(),
	}

	for name, err := range checks {
		if err == nil {
			t.Errorf("%s on a closed store returned nil error", name)
		}
	}
}

// TestEnsureSecretRandomSourceFails proves a failing random source surfaces as
// an error rather than storing a zero secret.
func TestEnsureSecretRandomSourceFails(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)
	sentinel := errors.New("entropy exhausted")

	_, err := v.EnsureSecret(t.Context(), "image_proxy", 32, errReader{sentinel})
	if !errors.Is(err, sentinel) {
		t.Errorf("EnsureSecret error = %v, want %v", err, sentinel)
	}
}

// errReader always fails, standing in for a broken entropy source.
type errReader struct{ err error }

func (r errReader) Read([]byte) (int, error) {
	return 0, r.err
}

// TestUserHashString proves the hash stringifies to its hex text.
func TestUserHashString(t *testing.T) {
	t.Parallel()

	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}.Hash()

	if hash.String() != string(hash) {
		t.Errorf("String = %q, want %q", hash.String(), string(hash))
	}

	// A short hash (never produced by Hash, but possible in hand-built values)
	// logs in full rather than panicking on a slice bound.
	if got := UserHash("abc").prefix(); got != "abc" {
		t.Errorf("prefix of a short hash = %q, want %q", got, "abc")
	}
}

// TestParseUserHashRejectsEmpty proves an empty string is refused.
func TestParseUserHashRejectsEmpty(t *testing.T) {
	t.Parallel()

	if _, err := ParseUserHash(""); err == nil {
		t.Fatal("ParseUserHash(\"\") = nil error, want error")
	}
}
