package worker

import (
	"context"
	"testing"
	"time"

	"velo/internal/smtpc/smtpctest"
)

// TestSetSMTPUsernameKeepsPassword proves a live username-only change updates the
// login the worker authenticates with and leaves the separate password it holds
// in place (SPEC §5.6, velo-bf4). The fake accepts only the new login with the
// relay password, so a dropped password or a stale login is refused at AUTH.
func TestSetSMTPUsernameKeepsPassword(t *testing.T) {
	t.Parallel()

	h, smtp := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
		h.mgr.cfg.SMTPAuth = true
	}})

	smtp.SetCredentials("renamed-user", "relay-pass")

	p := h.params()
	p.SMTPUsername = "relay-user"
	p.SMTPPassword = func() (string, error) { return "relay-pass", nil }
	p.SMTPPasswordSet = true

	if err := h.mgr.Ensure(context.Background(), p); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	h.mgr.SetSMTPUsername(h.userID, "renamed-user")

	_, pub := publishAndWorker(t, h)
	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)

	awaitSendState(t, pub, "sent")

	if sent := len(smtp.Sent()); sent != 1 {
		t.Fatalf("SMTP accepted %d messages, want 1 (renamed login with the kept password)", sent)
	}
}
