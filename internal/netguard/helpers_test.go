package netguard

import (
	"net/netip"
	"testing"
)

// mustParseAddr fails the test if s is not a valid address.
func mustParseAddr(t *testing.T, s string) netip.Addr {
	t.Helper()

	addr, err := netip.ParseAddr(s)
	if err != nil {
		t.Fatalf("parse address %q: %v", s, err)
	}

	return addr
}
