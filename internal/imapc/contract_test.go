package imapc_test

import (
	"testing"

	"velo/internal/imapc/imapctest"
)

// TestFakeMailServerContract runs the shared IMAP authentication contract
// against the fake in the unit tier (TESTING.md §5.3).
func TestFakeMailServerContract(t *testing.T) {
	t.Parallel()

	imapctest.RunContract(t, func(*testing.T) imapctest.ContractServer {
		return imapctest.NewFakeMailServer().
			SetCredentials("ann@example.test", "canary-password").
			SetCapabilities(imapctest.FullCapabilities()).
			SetStartTLS(true)
	})
}
