package imapc_test

import (
	"testing"

	"velo/internal/imapc/imapctest"
)

// TestFakeMailboxContract runs the shared IMAP mailbox contract against the fake
// in the unit tier (TESTING.md §5.3). The same suite runs against the go-imap
// memory server in test/integration.
func TestFakeMailboxContract(t *testing.T) {
	t.Parallel()

	imapctest.RunMailboxContract(t, func(*testing.T) imapctest.MailboxServer {
		return imapctest.NewFakeMailServer().
			SetCredentials("[REDACTED_EMAIL]", "canary-password").
			SetCapabilities(imapctest.FullCapabilities()).
			SetStartTLS(true)
	})
}

// TestFakeMailboxContractUIDPLUSFallback runs the mailbox contract against a
// fake with UIDPLUS but no MOVE, so the COPY+STORE+EXPUNGE fallback path is
// exercised (plan §3).
func TestFakeMailboxContractUIDPLUSFallback(t *testing.T) {
	t.Parallel()

	imapctest.RunMailboxContract(t, func(*testing.T) imapctest.MailboxServer {
		return imapctest.NewFakeMailServer().
			SetCredentials("[REDACTED_EMAIL]", "canary-password").
			SetCapabilities(imapctest.MinimalCapabilities()).
			SetStartTLS(true)
	})
}
