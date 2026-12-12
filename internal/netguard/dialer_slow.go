//go:build integration || interop

package netguard

import "net"

// DefaultDialer returns the connector's default Dialer when none is injected.
// In the integration and interop tiers, and in any build with those tags, it is
// a plain *net.Dialer: those tiers exist to dial for real (TESTING.md §11.5).
func DefaultDialer() Dialer {
	return &net.Dialer{}
}
