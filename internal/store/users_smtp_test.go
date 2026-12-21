package store

import (
	"context"
	"errors"
	"testing"
)

// The SMTP user-row columns (025, SPEC §5.6, §12.3): the forward migration adds
// them and backfills an existing row, and SetUserSMTP round-trips both dial
// modes.

// TestSchemaV3BackfillsSMTP proves migration 3 adds the SMTP columns and backfills
// an existing user row to "no user endpoint, untrusted" (025).
func TestSchemaV3BackfillsSMTP(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	// A database at version 2 has no SMTP columns, so insert a row with the old
	// column set, then run the full migrations and prove the v3 backfill.
	v := openTestStoreSteps(t, migrations()[:2])

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO users (key_hash, imap_host, imap_port, username, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		string(key.Hash()), key.IMAPHost, key.IMAPPort, key.Username, testNow().Unix()); err != nil {
		t.Fatalf("insert pre-025 user: %v", err)
	}

	if err := migrate(ctx, v.db, migrations()); err != nil {
		t.Fatalf("migrate to 3: %v", err)
	}

	user, err := v.User(ctx, key)
	if err != nil {
		t.Fatalf("User: %v", err)
	}

	if user.SMTPHost != "" || user.SMTPPort != 0 {
		t.Errorf("backfilled SMTP endpoint = %q:%d, want empty (operator default)", user.SMTPHost, user.SMTPPort)
	}

	if user.SMTPTrusted {
		t.Error("backfilled SMTP endpoint is trusted, want untrusted")
	}

	if user.SMTPSecurity != "tls" {
		t.Errorf("backfilled SMTP security = %q, want tls", user.SMTPSecurity)
	}
}

// TestSetUserSMTPRoundTripsBothModes proves SetUserSMTP records a user endpoint
// and a cleared ("operator default") one, read back by UserByID.
func TestSetUserSMTPRoundTripsBothModes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}
	user, err := v.UpsertUser(ctx, key, testNow())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	if err := v.SetUserSMTP(ctx, user.ID, "smtp.example.com", 587, "starttls", false); err != nil {
		t.Fatalf("SetUserSMTP(user): %v", err)
	}

	got, err := v.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if got.SMTPHost != "smtp.example.com" || got.SMTPPort != 587 || got.SMTPSecurity != "starttls" || got.SMTPTrusted {
		t.Fatalf("user SMTP = %q:%d %q trusted=%v, want smtp.example.com:587 starttls untrusted",
			got.SMTPHost, got.SMTPPort, got.SMTPSecurity, got.SMTPTrusted)
	}

	// Clearing returns it to "operator default" (empty host) and trusted.
	if err := v.SetUserSMTP(ctx, user.ID, "", 0, "", true); err != nil {
		t.Fatalf("SetUserSMTP(default): %v", err)
	}

	got, err = v.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if got.SMTPHost != "" || !got.SMTPTrusted {
		t.Fatalf("cleared SMTP = %q trusted=%v, want empty/trusted", got.SMTPHost, got.SMTPTrusted)
	}
}

// TestSetUserSMTPUnknownUser proves an unknown user yields ErrNotFound.
func TestSetUserSMTPUnknownUser(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)

	err := v.SetUserSMTP(context.Background(), 9999, "smtp.example.com", 587, "tls", false)
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("SetUserSMTP(unknown) = %v, want ErrNotFound", err)
	}
}

// The roaming SMTP credential columns (SPEC §5.6, §9.1, migration 5): the forward
// migration adds them and backfills an existing row, and the setters round-trip a
// login, a sealed blob and its key id.

// TestSchemaV5BackfillsUserSMTPCredentials proves migration 5 applies on a
// version 4 database and backfills an existing user to "no stored credentials":
// an empty login, no blob and no key id. A session row's own credentials are not
// touched.
func TestSchemaV5BackfillsUserSMTPCredentials(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	v := openTestStoreSteps(t, migrations()[:4])

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO users (key_hash, imap_host, imap_port, username, created_at)
		VALUES (?, ?, ?, ?, ?)`,
		string(key.Hash()), key.IMAPHost, key.IMAPPort, key.Username, testNow().Unix()); err != nil {
		t.Fatalf("insert v4 user: %v", err)
	}

	if version, err := currentVersion(ctx, v.db); err != nil || version != 4 {
		t.Fatalf("version = %d (%v), want 4 before the migration", version, err)
	}

	if err := migrate(ctx, v.db, migrations()); err != nil {
		t.Fatalf("migrate to 5: %v", err)
	}

	user, err := v.User(ctx, key)
	if err != nil {
		t.Fatalf("User: %v", err)
	}

	if user.SMTPUsername != "" || user.SMTPBlob != nil || user.SMTPKeyID != "" {
		t.Errorf("backfilled credentials = %q/%v/%q, want empty",
			user.SMTPUsername, user.SMTPBlob, user.SMTPKeyID)
	}

	if version, err := currentVersion(ctx, v.db); err != nil || version != 5 {
		t.Errorf("version = %d (%v), want 5 after the migration", version, err)
	}
}

// TestSetUserSMTPCredentialsRoundTrips proves the login, blob and key id are
// stored and read back by UserByID and by the upsert a sign-in uses.
func TestSetUserSMTPCredentialsRoundTrips(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	user := mustUser(t, v)

	if err := v.SetUserSMTPCredentials(ctx, user.ID, "relay-user", []byte("sealed"), "0123456789abcdef"); err != nil {
		t.Fatalf("SetUserSMTPCredentials: %v", err)
	}

	got, err := v.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if got.SMTPUsername != "relay-user" || string(got.SMTPBlob) != "sealed" || got.SMTPKeyID != "0123456789abcdef" {
		t.Fatalf("credentials = %q/%q/%q, want relay-user/sealed/0123456789abcdef",
			got.SMTPUsername, got.SMTPBlob, got.SMTPKeyID)
	}

	again, err := v.UpsertUserConnection(ctx, user.Key, testNow(), "tls", true)
	if err != nil {
		t.Fatalf("UpsertUserConnection: %v", err)
	}

	if again.SMTPUsername != "relay-user" || string(again.SMTPBlob) != "sealed" {
		t.Errorf("a returning sign-in's user lost its credentials: %q/%q", again.SMTPUsername, again.SMTPBlob)
	}

	// A login with no blob stores no key id either.
	if err := v.SetUserSMTPCredentials(ctx, user.ID, "relay-user", nil, "stale-id"); err != nil {
		t.Fatalf("SetUserSMTPCredentials(login only): %v", err)
	}

	got, err = v.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if got.SMTPUsername != "relay-user" || got.SMTPBlob != nil || got.SMTPKeyID != "" {
		t.Errorf("login-only credentials = %q/%v/%q, want relay-user/nil/empty",
			got.SMTPUsername, got.SMTPBlob, got.SMTPKeyID)
	}
}

// TestSetUserSMTPUsernameKeepsBlob proves the login-only setter leaves the sealed
// password and its key id alone.
func TestSetUserSMTPUsernameKeepsBlob(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	user := mustUser(t, v)

	if err := v.SetUserSMTPCredentials(ctx, user.ID, "old-user", []byte("sealed"), "0123456789abcdef"); err != nil {
		t.Fatalf("SetUserSMTPCredentials: %v", err)
	}

	if err := v.SetUserSMTPUsername(ctx, user.ID, "new-user"); err != nil {
		t.Fatalf("SetUserSMTPUsername: %v", err)
	}

	got, err := v.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if got.SMTPUsername != "new-user" || string(got.SMTPBlob) != "sealed" || got.SMTPKeyID != "0123456789abcdef" {
		t.Errorf("credentials = %q/%q/%q, want new-user with the blob and key id kept",
			got.SMTPUsername, got.SMTPBlob, got.SMTPKeyID)
	}
}

// TestClearUserSMTPCredentials proves the clear variant removes the login, blob
// and key id, and leaves the SMTP endpoint columns alone.
func TestClearUserSMTPCredentials(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	user := mustUser(t, v)

	if err := v.SetUserSMTP(ctx, user.ID, "smtp.example.com", 587, "starttls", false); err != nil {
		t.Fatalf("SetUserSMTP: %v", err)
	}

	if err := v.SetUserSMTPCredentials(ctx, user.ID, "relay-user", []byte("sealed"), "0123456789abcdef"); err != nil {
		t.Fatalf("SetUserSMTPCredentials: %v", err)
	}

	if err := v.ClearUserSMTPCredentials(ctx, user.ID); err != nil {
		t.Fatalf("ClearUserSMTPCredentials: %v", err)
	}

	got, err := v.UserByID(ctx, user.ID)
	if err != nil {
		t.Fatalf("UserByID: %v", err)
	}

	if got.SMTPUsername != "" || got.SMTPBlob != nil || got.SMTPKeyID != "" {
		t.Errorf("cleared credentials = %q/%v/%q, want empty", got.SMTPUsername, got.SMTPBlob, got.SMTPKeyID)
	}

	if got.SMTPHost != "smtp.example.com" || got.SMTPPort != 587 {
		t.Errorf("clearing credentials changed the SMTP endpoint: %q:%d", got.SMTPHost, got.SMTPPort)
	}
}

// TestUserSMTPCredentialsUnknownUser proves every setter answers ErrNotFound for
// an unknown user, and that deleting a user takes the credentials with it.
func TestUserSMTPCredentialsUnknownUser(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	if err := v.SetUserSMTPCredentials(ctx, 9999, "u", []byte("b"), "id"); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetUserSMTPCredentials(unknown) = %v, want ErrNotFound", err)
	}

	if err := v.SetUserSMTPUsername(ctx, 9999, "u"); !errors.Is(err, ErrNotFound) {
		t.Errorf("SetUserSMTPUsername(unknown) = %v, want ErrNotFound", err)
	}

	if err := v.ClearUserSMTPCredentials(ctx, 9999); !errors.Is(err, ErrNotFound) {
		t.Errorf("ClearUserSMTPCredentials(unknown) = %v, want ErrNotFound", err)
	}

	user := mustUser(t, v)
	if err := v.SetUserSMTPCredentials(ctx, user.ID, "u", []byte("b"), "id"); err != nil {
		t.Fatalf("SetUserSMTPCredentials: %v", err)
	}

	if err := v.DeleteUser(ctx, user.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	if _, err := v.UserByID(ctx, user.ID); !errors.Is(err, ErrNotFound) {
		t.Errorf("UserByID after delete = %v, want ErrNotFound (credentials gone with the row)", err)
	}
}
