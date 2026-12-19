package auth

import (
	"net/netip"
	"testing"
)

// mustPrefixes parses trusted proxies or fails the test.
func mustPrefixes(t *testing.T, entries ...string) []netip.Prefix {
	t.Helper()

	prefixes, err := ParseTrustedProxies(entries)
	if err != nil {
		t.Fatalf("ParseTrustedProxies(%v): %v", entries, err)
	}

	return prefixes
}

// TestClientIPPeerWithoutHeader proves the peer is used when there is no
// X-Forwarded-For, trusted or not.
func TestClientIPPeerWithoutHeader(t *testing.T) {
	t.Parallel()

	peer := ip(t, "203.0.113.7")

	if got := ClientIP(peer, nil, nil); got != peer {
		t.Errorf("ClientIP no header = %v, want peer %v", got, peer)
	}
}

// TestClientIPIgnoresHeaderFromUntrustedPeer proves X-Forwarded-For is honoured
// only when the peer is a trusted proxy.
func TestClientIPIgnoresHeaderFromUntrustedPeer(t *testing.T) {
	t.Parallel()

	peer := ip(t, "203.0.113.7")
	trusted := mustPrefixes(t, "10.0.0.0/8")

	if got := ClientIP(peer, []string{"198.51.100.9"}, trusted); got != peer {
		t.Errorf("ClientIP untrusted peer = %v, want peer %v", got, peer)
	}
}

// TestClientIPHonoursHeaderFromTrustedPeer proves a trusted peer's header names
// the client.
func TestClientIPHonoursHeaderFromTrustedPeer(t *testing.T) {
	t.Parallel()

	peer := ip(t, "10.0.0.5")
	trusted := mustPrefixes(t, "10.0.0.0/8")
	client := ip(t, "198.51.100.9")

	if got := ClientIP(peer, []string{"198.51.100.9"}, trusted); got != client {
		t.Errorf("ClientIP trusted peer = %v, want client %v", got, client)
	}
}

// TestClientIPRightToLeftSkipsTrusted proves the walk skips trusted hops and
// takes the first untrusted address from the right.
func TestClientIPRightToLeftSkipsTrusted(t *testing.T) {
	t.Parallel()

	peer := ip(t, "10.0.0.5")
	trusted := mustPrefixes(t, "10.0.0.0/8", "192.168.0.0/16")
	client := ip(t, "198.51.100.9")

	// XFF: client, proxy1(trusted), proxy2(trusted); nearest is peer.
	got := ClientIP(peer, []string{"198.51.100.9, 192.168.1.1, 10.1.1.1"}, trusted)
	if got != client {
		t.Errorf("ClientIP = %v, want client %v", got, client)
	}
}

// TestClientIPAllTrusted proves that when every hop is trusted, the leftmost
// good address is returned.
func TestClientIPAllTrusted(t *testing.T) {
	t.Parallel()

	peer := ip(t, "10.0.0.5")
	trusted := mustPrefixes(t, "10.0.0.0/8")
	leftmost := ip(t, "10.0.0.9")

	if got := ClientIP(peer, []string{"10.0.0.9, 10.0.0.8"}, trusted); got != leftmost {
		t.Errorf("ClientIP all trusted = %v, want leftmost %v", got, leftmost)
	}
}

// TestClientIPMalformedFallsBack proves a malformed hop stops the walk and
// falls back to the last good address to its right, or the peer.
func TestClientIPMalformedFallsBack(t *testing.T) {
	t.Parallel()

	peer := ip(t, "10.0.0.5")
	trusted := mustPrefixes(t, "10.0.0.0/8")
	good := ip(t, "198.51.100.9")

	// Nearest hop is good and untrusted: returned before the malformed one.
	if got := ClientIP(peer, []string{"garbage, 198.51.100.9"}, trusted); got != good {
		t.Errorf("ClientIP = %v, want %v", got, good)
	}

	// Nearest hop is malformed with a trusted hop to its right and no good
	// untrusted address: falls back to the trusted hop (last good), not peer.
	trustedHop := ip(t, "10.0.0.8")
	if got := ClientIP(peer, []string{"198.51.100.9, garbage, 10.0.0.8"}, trusted); got != trustedHop {
		t.Errorf("ClientIP malformed nearest = %v, want last good %v", got, trustedHop)
	}
}

// TestClientIPRepeatedHeaders proves comma-separated and repeated headers are
// flattened in wire order.
func TestClientIPRepeatedHeaders(t *testing.T) {
	t.Parallel()

	peer := ip(t, "10.0.0.5")
	trusted := mustPrefixes(t, "10.0.0.0/8")
	client := ip(t, "198.51.100.9")

	got := ClientIP(peer, []string{"198.51.100.9", "10.2.2.2"}, trusted)
	if got != client {
		t.Errorf("ClientIP repeated headers = %v, want %v", got, client)
	}
}

// TestParseTrustedProxies proves CIDR and bare IPs parse, and garbage is
// refused.
func TestParseTrustedProxies(t *testing.T) {
	t.Parallel()

	prefixes, err := ParseTrustedProxies([]string{"10.0.0.0/8", "192.168.1.1", " 127.0.0.1 "})
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}

	if len(prefixes) != 3 {
		t.Fatalf("prefixes = %d, want 3", len(prefixes))
	}

	if prefixes[1].Bits() != 32 || !prefixes[1].Addr().Is4() {
		t.Errorf("bare IP prefix = %v, want a single /32", prefixes[1])
	}

	for _, bad := range []string{"", "not-an-ip", "10.0.0.0/99", "10.0.0.0/"} {
		if _, err := ParseTrustedProxies([]string{bad}); err == nil {
			t.Errorf("ParseTrustedProxies(%q) = nil error, want error", bad)
		}
	}
}
