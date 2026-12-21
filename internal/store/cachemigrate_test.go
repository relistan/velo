package store

import (
	"context"
	"errors"
	"os"
	"testing"
)

// mustUserKey upserts a user for key and returns it.
func mustUserKey(t *testing.T, v *Velo, key UserKey) User {
	t.Helper()

	u, err := v.UpsertUser(context.Background(), key, testNow())
	if err != nil {
		t.Fatalf("UpsertUser(%+v): %v", key, err)
	}

	return u
}

// TestMigrateUserAdoptsSettings proves settings, senders and roles move onto an
// empty new identity, the old row is deleted and the old cache dir is gone.
func TestMigrateUserAdoptsSettings(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	from := UserKey{IMAPHost: "imap.old.example.com", IMAPPort: 993, Username: "ann"}
	to := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	fromUser := mustUserKey(t, v, from)

	settings := DefaultSettings()
	settings.Signature = "Ann"
	settings.SenderAddress = "ann@relay.example.test"
	if err := v.SaveSettings(ctx, fromUser.ID, settings); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	if err := v.AddImageSender(ctx, fromUser.ID, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("AddImageSender: %v", err)
	}

	if err := v.SetFolderRole(ctx, fromUser.ID, RoleSent, "Sent Items"); err != nil {
		t.Fatalf("SetFolderRole: %v", err)
	}

	// The old user has a cache directory to remove.
	paths := v.Paths()
	if err := paths.EnsureUserDir(from.Hash()); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	toUser := mustUserKey(t, v, to)

	if err := v.MigrateUser(ctx, from, to); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}

	// Settings adopted.
	got, err := v.Settings(ctx, toUser.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.Signature != "Ann" {
		t.Errorf("settings not adopted: signature = %q", got.Signature)
	}

	if got.SenderAddress != "ann@relay.example.test" {
		t.Errorf("sender address not adopted: %q", got.SenderAddress)
	}

	// Senders adopted.
	senders, err := v.ImageSenders(ctx, toUser.ID)
	if err != nil || len(senders) != 1 || senders[0] != "[REDACTED_EMAIL]" {
		t.Errorf("senders not adopted: (%v, %v)", senders, err)
	}

	// Roles adopted.
	roles, err := v.FolderRoles(ctx, toUser.ID)
	if err != nil || roles[RoleSent] != "Sent Items" {
		t.Errorf("roles not adopted: (%v, %v)", roles, err)
	}

	// Old row gone.
	if _, err := v.User(ctx, from); !errors.Is(err, ErrNotFound) {
		t.Errorf("old user still exists: %v", err)
	}

	// Old cache dir gone.
	if _, err := os.Stat(paths.UserDir(from.Hash())); !errors.Is(err, os.ErrNotExist) {
		t.Errorf("old cache dir still exists: %v", err)
	}
}

// TestMigrateUserDoesNotClobber proves a configured new identity keeps its own
// settings and senders.
func TestMigrateUserDoesNotClobber(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	from := UserKey{IMAPHost: "imap.old.example.com", IMAPPort: 993, Username: "ann"}
	to := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	fromUser := mustUserKey(t, v, from)
	toUser := mustUserKey(t, v, to)

	oldSettings := DefaultSettings()
	oldSettings.Signature = "old"
	if err := v.SaveSettings(ctx, fromUser.ID, oldSettings); err != nil {
		t.Fatalf("SaveSettings old: %v", err)
	}

	newSettings := DefaultSettings()
	newSettings.Signature = "new"
	if err := v.SaveSettings(ctx, toUser.ID, newSettings); err != nil {
		t.Fatalf("SaveSettings new: %v", err)
	}

	if err := v.AddImageSender(ctx, fromUser.ID, "old-sender@example.test"); err != nil {
		t.Fatalf("AddImageSender old: %v", err)
	}

	if err := v.AddImageSender(ctx, toUser.ID, "new-sender@example.test"); err != nil {
		t.Fatalf("AddImageSender new: %v", err)
	}

	if err := v.MigrateUser(ctx, from, to); err != nil {
		t.Fatalf("MigrateUser: %v", err)
	}

	got, err := v.Settings(ctx, toUser.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.Signature != "new" {
		t.Errorf("new settings clobbered: signature = %q, want \"new\"", got.Signature)
	}

	senders, err := v.ImageSenders(ctx, toUser.ID)
	if err != nil {
		t.Fatalf("ImageSenders: %v", err)
	}

	if len(senders) != 2 {
		t.Errorf("senders = %v, want both kept", senders)
	}
}

// TestMigrateUserUnknownFromIsNoOp proves an absent old key changes nothing.
func TestMigrateUserUnknownFromIsNoOp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	from := UserKey{IMAPHost: "imap.old.example.com", IMAPPort: 993, Username: "ann"}
	to := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	toUser := mustUserKey(t, v, to)

	if err := v.MigrateUser(ctx, from, to); err != nil {
		t.Fatalf("MigrateUser(unknown from) = %v, want nil", err)
	}

	if _, err := v.User(ctx, to); err != nil {
		t.Errorf("to user disturbed by no-op migration: %v", err)
	}

	_ = toUser
}

// TestMigrateUserRefusesUsernameChange proves a different username is never
// adopted.
func TestMigrateUserRefusesUsernameChange(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	from := UserKey{IMAPHost: "imap.old.example.com", IMAPPort: 993, Username: "ann"}
	to := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "bob"}

	fromUser := mustUserKey(t, v, from)
	mustUserKey(t, v, to)

	settings := DefaultSettings()
	settings.Signature = "ann"
	if err := v.SaveSettings(ctx, fromUser.ID, settings); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	if err := v.MigrateUser(ctx, from, to); err != nil {
		t.Fatalf("MigrateUser = %v, want nil (no-op)", err)
	}

	// Both rows survive; nothing was adopted.
	if _, err := v.User(ctx, from); err != nil {
		t.Errorf("from user deleted on username change: %v", err)
	}

	toUser, err := v.User(ctx, to)
	if err != nil {
		t.Fatalf("to user: %v", err)
	}

	got, err := v.Settings(ctx, toUser.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.Signature != "" {
		t.Errorf("settings adopted across usernames: signature = %q", got.Signature)
	}
}

// TestMigrateUserSameKeyIsNoOp proves migrating a key to itself does nothing.
func TestMigrateUserSameKeyIsNoOp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}
	mustUserKey(t, v, key)

	if err := v.MigrateUser(ctx, key, key); err != nil {
		t.Fatalf("MigrateUser(self) = %v, want nil", err)
	}

	if _, err := v.User(ctx, key); err != nil {
		t.Errorf("self-migration deleted the user: %v", err)
	}
}
