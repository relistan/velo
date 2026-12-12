//go:build !integration && !interop

package netguard

import (
	"context"
	"errors"
	"flag"
	"net"
)

// DefaultDialer returns the connector's default Dialer when none is injected.
//
// In a unit-test binary it refuses to dial, so an unfaked connection attempt
// fails with a clear message instead of reaching the network (TESTING.md
// §11.5); the message names the fix ("inject a Dialer"). Everywhere else,
// including the shipped binary, it is a plain *net.Dialer.
//
// The build tag alone cannot tell a test binary from the production binary
// (both are built without the slow-tier tags), so this also checks
// flag.Lookup("test.v"), which is non-nil under `go test` and nil under
// `go run` and a built binary — without importing "testing" into production.
func DefaultDialer() Dialer {
	if flag.Lookup("test.v") != nil {
		return refusingDialer{}
	}

	return &net.Dialer{}
}

// refusingDialer is DefaultDialer in a unit-test binary.
type refusingDialer struct{}

func (refusingDialer) DialContext(context.Context, string, string) (net.Conn, error) {
	return nil, errors.New(
		"netguard: refusing to dial in a unit-test binary: inject a Dialer " +
			"(or build with -tags integration for real dialing)")
}
