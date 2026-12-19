package worker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"velo/internal/imapc"
	"velo/internal/store"
)

// TestMarkReadSeenOnServerAndCache proves a mark-read job STOREs \Seen for the
// conversation's unread rows and updates the cache, and is idempotent (018, plan
// §5).
func TestMarkReadSeenOnServerAndCache(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<m1@test>", "One", "", ""))
	h.mail.Append("INBOX", rawMessage("<m2@test>", "Two", "", ""), "\\Seen")
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d, want 2", len(msgs))
	}

	var unreadID int64
	for _, m := range msgs {
		if !messageSeen(m.Flags) {
			unreadID = m.ID
		}
	}

	if unreadID == 0 {
		t.Fatal("no unread message seeded")
	}

	submit := func() JobResult {
		res, err := h.mgr.Submit(context.Background(), h.userID, NewMarkReadJob([]int64{unreadID}), func(ctx context.Context) error {
			return h.mgr.Ensure(ctx, h.params())
		})
		if err != nil {
			t.Fatalf("Submit(mark-read): %v", err)
		}

		return res
	}

	if res := submit(); res.Err != nil {
		t.Fatalf("mark-read error = %v", res.Err)
	}

	storeIssued := false
	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, "STORE ") {
			storeIssued = true
		}
	}

	if !storeIssued {
		t.Errorf("STORE not issued; commands = %v", h.mail.Commands())
	}

	h.readCache(func(c *store.Cache) {
		m, err := c.Message(context.Background(), unreadID)
		if err != nil {
			t.Fatalf("Message: %v", err)
		}

		if !messageSeen(m.Flags) {
			t.Errorf("flags = %v, want \\Seen after mark-read", m.Flags)
		}
	})

	// Idempotent: a second run is a no-op that still succeeds.
	if res := submit(); res.Err != nil {
		t.Fatalf("second mark-read error = %v", res.Err)
	}
}

// TestMarkReadRefusedLeavesUnread proves a refused STORE leaves the cache unread
// and returns a classified error (018, plan §3, P1).
func TestMarkReadRefusedLeavesUnread(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<r1@test>", "Refused", "", ""))
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d, want 1", len(msgs))
	}

	id := msgs[0].ID

	w := mustWorker(t, h)
	w.pool = imapc.NewPool(&refusingStoreOpener{inner: openSession(t, h)},
		h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	res := w.executeJob(context.Background(), NewMarkReadJob([]int64{id}))
	if !errors.Is(res.Err, ErrMailServer) {
		t.Fatalf("refused STORE error = %v, want ErrMailServer", res.Err)
	}

	h.readCache(func(c *store.Cache) {
		m, err := c.Message(context.Background(), id)
		if err != nil {
			t.Fatalf("Message: %v", err)
		}

		if messageSeen(m.Flags) {
			t.Errorf("flags = %v, want still unread after refused STORE", m.Flags)
		}
	})
}

// refusingStoreOpener hands out a session whose STORE is refused.
type refusingStoreOpener struct {
	inner imapc.Session
}

func (o *refusingStoreOpener) Open(context.Context, imapc.Config) (imapc.Session, error) {
	return &refusingStoreSession{Session: o.inner}, nil
}

// refusingStoreSession refuses every STORE with a server NO.
type refusingStoreSession struct {
	imapc.Session
}

func (s *refusingStoreSession) Store(context.Context, imapc.UIDSet, imapc.FlagOp, []imapc.Flag) error {
	return imapc.ErrServerRefused
}
