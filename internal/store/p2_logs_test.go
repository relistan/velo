package store

import (
	"bytes"
	"context"
	"log/slog"
	"strings"
	"testing"
	"time"

	"velo/internal/testsupport"
)

// TestP2NoSecretCanaryInLogs is the standing P2/P4 check for this package
// (TESTING.md §8.2): a user write and a session write may log the user-key hash
// prefix, but must never log the username, the IMAP host or a sealed blob.
func TestP2NoSecretCanaryInLogs(t *testing.T) {
	t.Parallel()

	const (
		usernameCanary = "P2-CANARY-username-do-not-log"
		hostCanary     = "p2-canary-host-do-not-log.example"
		blobCanary     = "P2-CANARY-session-blob-do-not-log"
	)

	h := testsupport.NewRecordingHandler()
	v, err := Open(context.Background(), t.TempDir(), slog.New(h))
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	ctx := context.Background()
	key := UserKey{IMAPHost: hostCanary, IMAPPort: 993, Username: usernameCanary}

	user, err := v.UpsertUser(ctx, key, testNow())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	session := Session{
		IDHash:     bytes.Repeat([]byte{9}, 32),
		UserID:     user.ID,
		CreatedAt:  testNow(),
		ExpiresAt:  testNow().Add(time.Hour),
		LastSeenAt: testNow(),
		IMAPSecret: []byte(blobCanary),
	}
	if err := v.CreateSession(ctx, session); err != nil {
		t.Fatalf("CreateSession: %v", err)
	}

	text := h.Text()
	for _, canary := range []string{usernameCanary, hostCanary, blobCanary} {
		if strings.Contains(text, canary) {
			t.Errorf("P2/P4: canary %q leaked into logs: %q", canary, text)
		}
	}

	if !strings.Contains(text, key.Hash().prefix()) {
		t.Errorf("log does not carry the user hash prefix: %q", text)
	}
}
