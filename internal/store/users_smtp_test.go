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
