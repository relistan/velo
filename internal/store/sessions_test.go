package store

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

// newSession builds a session for a user with a unique id hash and sealed
// blobs, using the supplied timestamps.
func newSession(t *testing.T, userID int64, tag byte) Session {
	t.Helper()

	idHash := make([]byte, 32)
	for i := range idHash {
		idHash[i] = tag
	}

	return Session{
		IDHash:       idHash,
		UserID:       userID,
		CreatedAt:    testNow(),
		ExpiresAt:    testNow().Add(time.Hour),
		LastSeenAt:   testNow(),
		Remember:     tag%2 == 0,
		IMAPSecret:   []byte("imap-sealed-" + string(rune('a'+tag%26))),
		SMTPSecret:   []byte("smtp-sealed-" + string(rune('a'+tag%26))),
		SMTPUsername: "send-" + string(rune('a'+tag%26)),
	}
}

// TestSessionRoundTrip proves sealed blobs and timestamps come back
// byte-for-byte, keyed by sha256(sid).
func TestSessionRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)
	want := newSession(t, user.ID, 7)

	if err := v.CreateSession(ctx, want); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	got, err := v.Session(ctx, want.IDHash)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if !bytes.Equal(got.IDHash, want.IDHash) {
		t.Errorf("id hash = %x, want %x", got.IDHash, want.IDHash)
	}

	if !bytes.Equal(got.IMAPSecret, want.IMAPSecret) {
		t.Errorf("imap secret = %q, want %q", got.IMAPSecret, want.IMAPSecret)
	}

	if !bytes.Equal(got.SMTPSecret, want.SMTPSecret) {
		t.Errorf("smtp secret = %q, want %q", got.SMTPSecret, want.SMTPSecret)
	}

	if got.SMTPUsername != want.SMTPUsername {
		t.Errorf("smtp username = %q, want %q", got.SMTPUsername, want.SMTPUsername)
	}

	if got.UserID != user.ID || got.Remember != want.Remember {
		t.Errorf("session = %+v, want user %d, remember %v", got, user.ID, want.Remember)
	}

	if !got.ExpiresAt.Equal(want.ExpiresAt) || !got.LastSeenAt.Equal(want.LastSeenAt) {
		t.Errorf("timestamps = %v/%v, want %v/%v", got.ExpiresAt, got.LastSeenAt, want.ExpiresAt, want.LastSeenAt)
	}
}

// TestSessionSMTPSecretNullable proves a nil SMTP secret ("same as IMAP")
// round-trips as nil.
func TestSessionSMTPSecretNullable(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)
	s := newSession(t, user.ID, 2)
	s.SMTPSecret = nil

	if err := v.CreateSession(ctx, s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	got, err := v.Session(ctx, s.IDHash)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if got.SMTPSecret != nil {
		t.Errorf("smtp secret = %q, want nil", got.SMTPSecret)
	}
}

// TestUpdateSessionSMTPReplacesAndClears proves UpdateSessionSMTP sets the
// separate login and sealed password together, and that an empty login with a nil
// blob returns the session to same-as-IMAP (SPEC §5.6).
func TestUpdateSessionSMTPReplacesAndClears(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)
	s := newSession(t, user.ID, 4)
	s.SMTPSecret = nil
	s.SMTPUsername = ""

	if err := v.CreateSession(ctx, s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if err := v.UpdateSessionSMTP(ctx, s.IDHash, "relay-user", []byte("sealed")); err != nil {
		t.Fatalf("UpdateSessionSMTP set: %v", err)
	}

	got, err := v.Session(ctx, s.IDHash)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if got.SMTPUsername != "relay-user" || !bytes.Equal(got.SMTPSecret, []byte("sealed")) {
		t.Errorf("after set = %q/%q, want relay-user/sealed", got.SMTPUsername, got.SMTPSecret)
	}

	if err := v.UpdateSessionSMTP(ctx, s.IDHash, "", nil); err != nil {
		t.Fatalf("UpdateSessionSMTP clear: %v", err)
	}

	got, err = v.Session(ctx, s.IDHash)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if got.SMTPUsername != "" || got.SMTPSecret != nil {
		t.Errorf("after clear = %q/%q, want empty/nil", got.SMTPUsername, got.SMTPSecret)
	}
}

// TestUpdateSessionSMTPUsernameKeepsSecret proves the username-only update
// changes the login and leaves the sealed password alone, and that an unknown id
// is ErrNotFound (SPEC §5.6, velo-bf4).
func TestUpdateSessionSMTPUsernameKeepsSecret(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)
	s := newSession(t, user.ID, 5)
	s.SMTPSecret = []byte("sealed")
	s.SMTPUsername = "old-user"

	if err := v.CreateSession(ctx, s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if err := v.UpdateSessionSMTPUsername(ctx, s.IDHash, "new-user"); err != nil {
		t.Fatalf("UpdateSessionSMTPUsername: %v", err)
	}

	got, err := v.Session(ctx, s.IDHash)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if got.SMTPUsername != "new-user" || !bytes.Equal(got.SMTPSecret, []byte("sealed")) {
		t.Errorf("after update = %q/%q, want new-user/sealed", got.SMTPUsername, got.SMTPSecret)
	}

	if err := v.UpdateSessionSMTPUsername(ctx, []byte("no-such-session-id-hash-0000000"), "x"); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown id = %v, want ErrNotFound", err)
	}
}

// TestSessionRejectsEmptyInputs proves a session needs an id hash and an IMAP
// blob.
func TestSessionRejectsEmptyInputs(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)

	if err := v.CreateSession(ctx, Session{UserID: user.ID, IMAPSecret: []byte("x")}); err == nil {
		t.Error("CreateSession accepted an empty id hash")
	}

	if err := v.CreateSession(ctx, Session{IDHash: []byte{1}, UserID: user.ID}); err == nil {
		t.Error("CreateSession accepted an empty imap secret")
	}
}

// TestSessionUnknown proves an unknown id hash yields ErrNotFound.
func TestSessionUnknown(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)

	if _, err := v.Session(t.Context(), []byte{0xde, 0xad}); !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown session error = %v, want ErrNotFound", err)
	}

	if err := v.DeleteSession(t.Context(), []byte{0xde, 0xad}); !errors.Is(err, ErrNotFound) {
		t.Errorf("delete unknown session error = %v, want ErrNotFound", err)
	}
}

// TestSessionsListAndDeleteOther proves a user's sessions list and that
// DeleteOtherSessions keeps exactly the named one.
func TestSessionsListAndDeleteOther(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)
	keep := newSession(t, user.ID, 1)
	other := newSession(t, user.ID, 2)

	for _, s := range []Session{keep, other} {
		if err := v.CreateSession(ctx, s); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
	}

	list, err := v.Sessions(ctx, user.ID)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}

	if len(list) != 2 {
		t.Fatalf("sessions = %d, want 2", len(list))
	}

	if err := v.DeleteOtherSessions(ctx, user.ID, keep.IDHash); err != nil {
		t.Fatalf("DeleteOtherSessions: %v", err)
	}

	list, err = v.Sessions(ctx, user.ID)
	if err != nil {
		t.Fatalf("Sessions after delete: %v", err)
	}

	if len(list) != 1 || !bytes.Equal(list[0].IDHash, keep.IDHash) {
		t.Fatalf("after DeleteOtherSessions sessions = %+v, want only the kept one", list)
	}

	if err := v.DeleteSession(ctx, keep.IDHash); err != nil {
		t.Fatalf("DeleteSession: %v", err)
	}

	list, err = v.Sessions(ctx, user.ID)
	if err != nil {
		t.Fatalf("Sessions after delete: %v", err)
	}

	if len(list) != 0 {
		t.Errorf("sessions = %d after deleting the keept one, want 0", len(list))
	}
}

// TestSessionTouch proves TouchSession rewrites last_seen_at and expires_at in
// place, leaving the blobs and user untouched, and that an unknown id yields
// ErrNotFound.
func TestSessionTouch(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)
	s := newSession(t, user.ID, 3)

	if err := v.CreateSession(ctx, s); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	seen := testNow().Add(time.Hour)
	expires := testNow().Add(2 * time.Hour)

	if err := v.TouchSession(ctx, s.IDHash, seen, expires); err != nil {
		t.Fatalf("TouchSession: %v", err)
	}

	got, err := v.Session(ctx, s.IDHash)
	if err != nil {
		t.Fatalf("Session: %v", err)
	}

	if !got.LastSeenAt.Equal(seen) || !got.ExpiresAt.Equal(expires) {
		t.Errorf("timestamps = %v/%v, want %v/%v", got.LastSeenAt, got.ExpiresAt, seen, expires)
	}

	if !bytes.Equal(got.IMAPSecret, s.IMAPSecret) || got.UserID != user.ID {
		t.Errorf("touch changed identity or blob: %+v", got)
	}

	if err := v.TouchSession(ctx, []byte{0xde, 0xad}, seen, expires); !errors.Is(err, ErrNotFound) {
		t.Errorf("touch unknown session error = %v, want ErrNotFound", err)
	}
}

// TestSessionDeleteAll proves DeleteAllSessions removes every session of the
// user and nothing of another user's.
func TestSessionDeleteAll(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	ann := mustUser(t, v)

	bob, err := v.UpsertUser(ctx, UserKey{
		IMAPHost: "imap.example.com", IMAPPort: 993, Username: "bob",
	}, testNow())
	if err != nil {
		t.Fatalf("UpsertUser bob: %v", err)
	}

	for _, s := range []Session{newSession(t, ann.ID, 1), newSession(t, ann.ID, 2), newSession(t, bob.ID, 3)} {
		if err := v.CreateSession(ctx, s); err != nil {
			t.Fatalf("CreateSession: %v", err)
		}
	}

	if err := v.DeleteAllSessions(ctx, ann.ID); err != nil {
		t.Fatalf("DeleteAllSessions: %v", err)
	}

	annSessions, err := v.Sessions(ctx, ann.ID)
	if err != nil {
		t.Fatalf("Sessions ann: %v", err)
	}

	if len(annSessions) != 0 {
		t.Errorf("ann's sessions = %d after DeleteAllSessions, want 0", len(annSessions))
	}

	bobSessions, err := v.Sessions(ctx, bob.ID)
	if err != nil {
		t.Fatalf("Sessions bob: %v", err)
	}

	if len(bobSessions) != 1 {
		t.Errorf("bob's sessions = %d after deleting ann's, want 1", len(bobSessions))
	}
}

// TestSessionsArePerUser proves one user's sessions never appear under another.
func TestSessionsArePerUser(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	ann := mustUser(t, v)

	bob, err := v.UpsertUser(ctx, UserKey{
		IMAPHost: "imap.example.com", IMAPPort: 993, Username: "bob",
	}, testNow())
	if err != nil {
		t.Fatalf("UpsertUser bob: %v", err)
	}

	if err := v.CreateSession(ctx, newSession(t, ann.ID, 1)); err != nil {
		t.Fatalf("CreateSession ann: %v", err)
	}

	if err := v.CreateSession(ctx, newSession(t, bob.ID, 2)); err != nil {
		t.Fatalf("CreateSession bob: %v", err)
	}

	annSessions, err := v.Sessions(ctx, ann.ID)
	if err != nil {
		t.Fatalf("Sessions ann: %v", err)
	}

	if len(annSessions) != 1 || annSessions[0].UserID != ann.ID {
		t.Errorf("ann's sessions = %+v, want exactly her own", annSessions)
	}
}
