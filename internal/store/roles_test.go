package store

import (
	"context"
	"testing"
)

// TestFolderRolesPerUser proves role overrides round-trip, replace, delete and
// stay scoped to their user.
func TestFolderRolesPerUser(t *testing.T) {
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

	if err := v.SetFolderRole(ctx, ann.ID, RoleSent, "Sent Items"); err != nil {
		t.Fatalf("SetFolderRole: %v", err)
	}

	roles, err := v.FolderRoles(ctx, ann.ID)
	if err != nil {
		t.Fatalf("FolderRoles: %v", err)
	}

	if roles[RoleSent] != "Sent Items" {
		t.Errorf("sent role = %q, want %q", roles[RoleSent], "Sent Items")
	}

	// A second set for the same role replaces the mapping.
	if err := v.SetFolderRole(ctx, ann.ID, RoleSent, "Sent Mail"); err != nil {
		t.Fatalf("second SetFolderRole: %v", err)
	}

	roles, err = v.FolderRoles(ctx, ann.ID)
	if err != nil {
		t.Fatalf("FolderRoles: %v", err)
	}

	if roles[RoleSent] != "Sent Mail" {
		t.Errorf("sent role = %q after replace, want %q", roles[RoleSent], "Sent Mail")
	}

	// Bob sees none of Ann's overrides.
	bobRoles, err := v.FolderRoles(ctx, bob.ID)
	if err != nil {
		t.Fatalf("FolderRoles bob: %v", err)
	}

	if len(bobRoles) != 0 {
		t.Errorf("bob's roles = %v, want none", bobRoles)
	}

	if err := v.DeleteFolderRole(ctx, ann.ID, RoleSent); err != nil {
		t.Fatalf("DeleteFolderRole: %v", err)
	}

	roles, err = v.FolderRoles(ctx, ann.ID)
	if err != nil {
		t.Fatalf("FolderRoles after delete: %v", err)
	}

	if len(roles) != 0 {
		t.Errorf("roles = %v after delete, want none", roles)
	}
}

// TestSetFolderRoleRequiresRole proves an empty role is refused.
func TestSetFolderRoleRequiresRole(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)
	user := mustUser(t, v)

	if err := v.SetFolderRole(context.Background(), user.ID, "", "inbox"); err == nil {
		t.Error("SetFolderRole accepted an empty role")
	}
}

// TestImageSendersPerUser proves the allowlist adds idempotently, removes and
// stays scoped to its user.
func TestImageSendersPerUser(t *testing.T) {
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

	const (
		firstSender  = "one-at-example-dot-com"
		secondSender = "two-at-example-dot-com"
	)

	for range 2 {
		if err := v.AddImageSender(ctx, ann.ID, firstSender); err != nil {
			t.Fatalf("AddImageSender: %v", err)
		}
	}

	if err := v.AddImageSender(ctx, ann.ID, secondSender); err != nil {
		t.Fatalf("AddImageSender second: %v", err)
	}

	senders, err := v.ImageSenders(ctx, ann.ID)
	if err != nil {
		t.Fatalf("ImageSenders: %v", err)
	}

	if len(senders) != 2 {
		t.Fatalf("senders = %v, want 2 distinct addresses", senders)
	}

	bobSenders, err := v.ImageSenders(ctx, bob.ID)
	if err != nil {
		t.Fatalf("ImageSenders bob: %v", err)
	}

	if len(bobSenders) != 0 {
		t.Errorf("bob's senders = %v, want none", bobSenders)
	}

	if err := v.RemoveImageSender(ctx, ann.ID, firstSender); err != nil {
		t.Fatalf("RemoveImageSender: %v", err)
	}

	senders, err = v.ImageSenders(ctx, ann.ID)
	if err != nil {
		t.Fatalf("ImageSenders after remove: %v", err)
	}

	if len(senders) != 1 || senders[0] != secondSender {
		t.Errorf("senders = %v after remove, want only the other address", senders)
	}
}

// TestAddImageSenderRequiresAddress proves an empty address is refused.
func TestAddImageSenderRequiresAddress(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)
	user := mustUser(t, v)

	if err := v.AddImageSender(context.Background(), user.ID, ""); err == nil {
		t.Error("AddImageSender accepted an empty address")
	}
}
