package store

import (
	"bytes"
	"context"
	"errors"
	"strconv"
	"sync"
	"testing"
	"time"
)

// TestUpsertUserReturnsSameID proves the same key always maps to one row and
// that the original id and creation time are preserved.
func TestUpsertUserReturnsSameID(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	first, err := v.UpsertUser(ctx, key, testNow())
	if err != nil {
		t.Fatalf("first UpsertUser: %v", err)
	}

	later := testNow().Add(24 * time.Hour)

	second, err := v.UpsertUser(ctx, key, later)
	if err != nil {
		t.Fatalf("second UpsertUser: %v", err)
	}

	if first.ID != second.ID {
		t.Errorf("id changed on upsert: %d then %d", first.ID, second.ID)
	}

	if !second.CreatedAt.Equal(first.CreatedAt) {
		t.Errorf("created_at changed on upsert: %v then %v", first.CreatedAt, second.CreatedAt)
	}

	// The stored row keeps the key it was first created with.
	stored, err := v.User(ctx, key)
	if err != nil {
		t.Fatalf("User: %v", err)
	}

	if stored.Key != key || stored.ID != first.ID {
		t.Errorf("stored user = %+v, want %+v", stored, first)
	}
}

// TestUpsertUserHostCaseFolds proves a differently-cased host maps to the same
// user, while a different username does not.
func TestUpsertUserHostCaseFolds(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	lower, err := v.UpsertUser(ctx, UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}, testNow())
	if err != nil {
		t.Fatalf("lower host: %v", err)
	}

	upper, err := v.UpsertUser(ctx, UserKey{IMAPHost: "IMAP.EXAMPLE.COM", IMAPPort: 993, Username: "ann"}, testNow())
	if err != nil {
		t.Fatalf("upper host: %v", err)
	}

	if lower.ID != upper.ID {
		t.Errorf("host case folded to different ids: %d then %d", lower.ID, upper.ID)
	}

	other, err := v.UpsertUser(ctx, UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "Ann"}, testNow())
	if err != nil {
		t.Fatalf("other username: %v", err)
	}

	if other.ID == lower.ID {
		t.Error("a differently-cased username collided with the original user")
	}
}

// TestUserLookup proves User finds a stored user and wraps ErrNotFound for an
// unknown one.
func TestUserLookup(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	stored := mustUser(t, v)

	found, err := v.User(ctx, stored.Key)
	if err != nil {
		t.Fatalf("User: %v", err)
	}

	if found.ID != stored.ID || found.Key != stored.Key {
		t.Errorf("User = %+v, want %+v", found, stored)
	}

	_, err = v.User(ctx, UserKey{IMAPHost: "unknown.example.com", IMAPPort: 993, Username: "nobody"})
	if !errors.Is(err, ErrNotFound) {
		t.Errorf("unknown user error = %v, want ErrNotFound", err)
	}
}

// TestDeleteUserCascades proves deleting a user removes its sessions, settings,
// folder roles and image senders.
func TestDeleteUserCascades(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	user := mustUser(t, v)

	if err := v.SaveSettings(ctx, user.ID, DefaultSettings()); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	if err := v.SetFolderRole(ctx, user.ID, RoleSent, "Sent Mail"); err != nil {
		t.Fatalf("SetFolderRole: %v", err)
	}

	if err := v.AddImageSender(ctx, user.ID, "news@example.com"); err != nil {
		t.Fatalf("AddImageSender: %v", err)
	}

	idHash := []byte{1, 2, 3, 4}
	if err := v.CreateSession(ctx, Session{
		IDHash:     idHash,
		UserID:     user.ID,
		CreatedAt:  testNow(),
		ExpiresAt:  testNow().Add(time.Hour),
		LastSeenAt: testNow(),
		IMAPSecret: []byte("sealed"),
	}); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	if err := v.DeleteUser(ctx, user.ID); err != nil {
		t.Fatalf("DeleteUser: %v", err)
	}

	if _, err := v.User(ctx, user.Key); !errors.Is(err, ErrNotFound) {
		t.Errorf("user still present after delete: %v", err)
	}

	sessions, err := v.Sessions(ctx, user.ID)
	if err != nil {
		t.Fatalf("Sessions: %v", err)
	}

	if len(sessions) != 0 {
		t.Errorf("sessions survived the cascade: %d", len(sessions))
	}

	settings, err := v.Settings(ctx, user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if settings.Signature != "" || !settings.ConversationView {
		t.Errorf("settings row survived the cascade: %+v", settings)
	}

	roles, err := v.FolderRoles(ctx, user.ID)
	if err != nil {
		t.Fatalf("FolderRoles: %v", err)
	}

	if len(roles) != 0 {
		t.Errorf("folder roles survived the cascade: %v", roles)
	}

	senders, err := v.ImageSenders(ctx, user.ID)
	if err != nil {
		t.Fatalf("ImageSenders: %v", err)
	}

	if len(senders) != 0 {
		t.Errorf("image senders survived the cascade: %v", senders)
	}
}

// TestConcurrentWritesNoLockError proves parallel upserts and secret writes
// against one handle raise no "database is locked" (WAL + busy_timeout +
// _txlock=immediate, SPEC §9.1).
func TestConcurrentWritesNoLockError(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	const writers = 6

	var wg sync.WaitGroup

	errs := make([]error, writers)

	for i := range writers {
		wg.Add(1)

		go func(i int) {
			defer wg.Done()

			key := UserKey{
				IMAPHost: "imap.example.com", IMAPPort: 993,
				Username: "writer-" + strconv.Itoa(i),
			}

			user, err := v.UpsertUser(ctx, key, testNow())
			if err != nil {
				errs[i] = err

				return
			}

			_, err = v.EnsureSecret(ctx, "image_proxy", 32, bytes.NewReader(bytes.Repeat([]byte{byte(i)}, 32)))
			if err != nil {
				errs[i] = err

				return
			}

			errs[i] = v.SaveSettings(ctx, user.ID, DefaultSettings())
		}(i)
	}

	wg.Wait()

	for i, err := range errs {
		if err != nil {
			t.Errorf("writer %d: %v", i, err)
		}
	}
}
