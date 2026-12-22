package keystore

import (
	"bytes"
	"context"
	"errors"
	"log/slog"
	"testing"

	"velo/internal/imapc"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/vault"
)

// roamingHarness is the key-store harness plus a real velo.db, a signed-up user
// whose IMAP login the fake server accepts, and a Roaming writer over them.
type roamingHarness struct {
	*harness

	st      *store.Velo
	user    store.User
	roaming *Roaming
	log     *testsupport.RecordingHandler
}

func newRoamingHarness(t *testing.T) *roamingHarness {
	t.Helper()

	h := newHarness(t)
	handler := testsupport.NewRecordingHandler()

	dataDir := t.TempDir()
	if err := store.SeedVelo(context.Background(), dataDir); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	st, err := store.Open(context.Background(), dataDir, slog.New(handler))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	user, err := st.UpsertUserConnection(context.Background(), store.UserKey{
		IMAPHost: "imap.example.test", IMAPPort: 993, Username: "ann",
	}, h.clock.Now(), "tls", false)
	if err != nil {
		t.Fatalf("UpsertUserConnection: %v", err)
	}

	logs := testsupport.NewRecordingHandler()

	return &roamingHarness{
		harness: h,
		st:      st,
		user:    user,
		roaming: NewRoaming(st, h.keys, h.mail.Opener(), testsupport.Random(t), slog.New(logs)),
		log:     logs,
	}
}

// stored reads the user row back.
func (h *roamingHarness) stored(t *testing.T) store.User {
	t.Helper()

	u, err := h.st.UserByID(context.Background(), h.user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	return u
}

func strPtr(s string) *string { return &s }

// TestRoamingSaveSealsUnderMailboxKey proves a saved password lands in the user
// row as a blob that opens only under the key in the user's mailbox, and that the
// plaintext is in neither the row nor the log.
func TestRoamingSaveSealsUnderMailboxKey(t *testing.T) {
	t.Parallel()

	h := newRoamingHarness(t)

	if err := h.roaming.Save(context.Background(), h.user, "canary-password", "relay-user", strPtr("smtp-canary")); err != nil {
		t.Fatalf("Save: %v", err)
	}

	row := h.stored(t)
	if row.SMTPUsername != "relay-user" || len(row.SMTPBlob) == 0 || row.SMTPKeyID == "" {
		t.Fatalf("stored = %q / %d-byte blob / %q, want a login, blob and key id",
			row.SMTPUsername, len(row.SMTPBlob), row.SMTPKeyID)
	}

	if bytes.Contains(row.SMTPBlob, []byte("smtp-canary")) {
		t.Error("the stored blob holds the plaintext password")
	}

	key, err := h.keys.Fetch(context.Background(), login(t, h.mail))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if key.ID() != row.SMTPKeyID {
		t.Errorf("mailbox key id = %s, row key id = %s", key.ID(), row.SMTPKeyID)
	}

	pt, err := vault.OpenWithKey(key, row.SMTPBlob, vault.PurposeUserSMTP, h.user.ID, row.SMTPKeyID)
	if err != nil || string(pt) != "smtp-canary" {
		t.Errorf("OpenWithKey = (%q, %v), want the saved password", pt, err)
	}

	// A different user id cannot open it.
	if _, err := vault.OpenWithKey(key, row.SMTPBlob, vault.PurposeUserSMTP, h.user.ID+1, row.SMTPKeyID); !errors.Is(err, vault.ErrDecrypt) {
		t.Errorf("OpenWithKey for another user = %v, want ErrDecrypt", err)
	}

	if h.log.Contains("smtp-canary") || h.log.Contains("canary-password") {
		t.Errorf("a password reached the log:\n%s", h.log.Text())
	}
}

// TestRoamingSaveLoginOnlyNeedsNoKey proves a nil password stores the login alone,
// clears any stored password and key id, and never touches the mailbox.
func TestRoamingSaveLoginOnlyNeedsNoKey(t *testing.T) {
	t.Parallel()

	h := newRoamingHarness(t)

	if err := h.roaming.Save(context.Background(), h.user, "canary-password", "relay-user", strPtr("old")); err != nil {
		t.Fatalf("first Save: %v", err)
	}

	h.mail.ResetCommands()

	if err := h.roaming.Save(context.Background(), h.user, "canary-password", "other-user", nil); err != nil {
		t.Fatalf("Save(login only): %v", err)
	}

	if cmds := h.mail.Commands(); len(cmds) != 0 {
		t.Errorf("a login-only save touched the mailbox: %v", cmds)
	}

	row := h.stored(t)
	if row.SMTPUsername != "other-user" || row.SMTPBlob != nil || row.SMTPKeyID != "" {
		t.Errorf("stored = %q/%v/%q, want other-user with no blob or key id",
			row.SMTPUsername, row.SMTPBlob, row.SMTPKeyID)
	}
}

// TestRoamingSaveKeyUnavailable proves a key store that fails does not fail the
// save: it clears the superseded stored credentials, and logs
// a warning naming the user hash and stage with no secret in it.
func TestRoamingSaveKeyUnavailable(t *testing.T) {
	t.Parallel()

	cases := map[string]func(*roamingHarness){
		"create refused": func(h *roamingHarness) { h.mail.RefuseCommand("CREATE", true) },
		"append refused": func(h *roamingHarness) {
			h.mail.SeedFolder("Velo")
			h.mail.RefuseCommand("APPEND", true)
		},
		"wrong imap password": func(h *roamingHarness) {},
	}

	for name, setup := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newRoamingHarness(t)

			// A previous roaming save that the new one supersedes.
			if err := h.st.SetUserSMTPCredentials(context.Background(), h.user.ID, "old-user", []byte("old"), "oldkeyid"); err != nil {
				t.Fatalf("seed credentials: %v", err)
			}

			setup(h)

			imapPassword := "canary-password"
			if name == "wrong imap password" {
				imapPassword = "not-the-password"
			}

			if err := h.roaming.Save(context.Background(), h.user, imapPassword, "relay-user", strPtr("smtp-canary")); err != nil {
				t.Fatalf("Save = %v, want nil: a key store failure does not fail the save", err)
			}

			row := h.stored(t)
			if row.SMTPUsername != "" || row.SMTPBlob != nil || row.SMTPKeyID != "" {
				t.Errorf("stored = %q/%v/%q, want the superseded credentials cleared",
					row.SMTPUsername, row.SMTPBlob, row.SMTPKeyID)
			}

			entries := h.log.Entries()
			if len(entries) != 1 || entries[0].Level != slog.LevelWarn || entries[0].Attrs["user_hash"] == "" ||
				entries[0].Attrs["stage"] == "" {
				t.Fatalf("log = %+v, want one warning with user_hash and stage", entries)
			}

			for _, secret := range []string{"smtp-canary", "canary-password", "not-the-password"} {
				if h.log.Contains(secret) {
					t.Errorf("the log holds %q:\n%s", secret, h.log.Text())
				}
			}
		})
	}
}

// TestRoamingSaveLoginFailureStage proves a refused IMAP login is reported at the
// login stage, so an operator can tell it from a mailbox refusal.
func TestRoamingSaveLoginFailureStage(t *testing.T) {
	t.Parallel()

	h := newRoamingHarness(t)

	_, err := h.roaming.ensureKey(context.Background(), h.user, "not-the-password")
	if StageOf(err) != StageLogin || !errors.Is(err, imapc.ErrAuthFailed) {
		t.Fatalf("ensureKey = %v (stage %q), want a login failure", err, StageOf(err))
	}
}

// TestRoamingSaveUsernameAndClear proves SaveUsername keeps the sealed password
// and key id, and Clear removes the login, blob and key id but leaves the key
// message in the mailbox.
func TestRoamingSaveUsernameAndClear(t *testing.T) {
	t.Parallel()

	h := newRoamingHarness(t)
	ctx := context.Background()

	if err := h.roaming.Save(ctx, h.user, "canary-password", "relay-user", strPtr("smtp-canary")); err != nil {
		t.Fatalf("Save: %v", err)
	}

	before := h.stored(t)

	if err := h.roaming.SaveUsername(ctx, h.user.ID, "renamed"); err != nil {
		t.Fatalf("SaveUsername: %v", err)
	}

	row := h.stored(t)
	if row.SMTPUsername != "renamed" || string(row.SMTPBlob) != string(before.SMTPBlob) || row.SMTPKeyID != before.SMTPKeyID {
		t.Errorf("after SaveUsername = %q, blob and key id changed=%v", row.SMTPUsername,
			string(row.SMTPBlob) != string(before.SMTPBlob) || row.SMTPKeyID != before.SMTPKeyID)
	}

	if err := h.roaming.Clear(ctx, h.user.ID); err != nil {
		t.Fatalf("Clear: %v", err)
	}

	row = h.stored(t)
	if row.SMTPUsername != "" || row.SMTPBlob != nil || row.SMTPKeyID != "" {
		t.Errorf("after Clear = %q/%v/%q, want empty", row.SMTPUsername, row.SMTPBlob, row.SMTPKeyID)
	}

	if count := messageCount(t, h.mail, "Velo"); count != 1 {
		t.Errorf("Velo holds %d messages after Clear, want the key message left in place", count)
	}

	if err := h.roaming.Clear(ctx, 9999); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("Clear(unknown user) = %v, want ErrNotFound", err)
	}
}
