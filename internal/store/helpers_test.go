package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"velo/internal/testsupport"
)

// openTestStore opens a fresh velo.db inside a t.TempDir()-rooted data
// directory and closes it in t.Cleanup (TESTING.md §11.2).
func openTestStore(t *testing.T) *Velo {
	t.Helper()

	v, err := Open(context.Background(), t.TempDir(), nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	return v
}

// testNow is a fixed instant, so store tests never read the clock.
func testNow() time.Time {
	return time.Unix(1_700_000_000, 0).UTC()
}

// mustUser upserts a user with a generated key and returns it.
func mustUser(t *testing.T, v *Velo) User {
	t.Helper()

	rand := testsupport.Random(t)
	key := UserKey{
		IMAPHost: "imap.example.com",
		IMAPPort: 993,
		Username: "user-" + strconv.FormatInt(rand.Int63(), 36),
	}

	u, err := v.UpsertUser(context.Background(), key, testNow())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	return u
}
