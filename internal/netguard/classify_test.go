package netguard

import (
	"testing"
)

// TestIsGlobal is the item's most important unit test: every address class
// SPEC.md §6.3 calls non-global, in v4, v6 and IPv4-mapped spelling, plus a set
// of genuine globals that must be accepted. The table is written from the SPEC
// and the IANA registry, never from the classifier's own prefix list.
func TestIsGlobal(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		addr string
		want bool
	}{
		// Globals: accepted.
		{"public v4", "93.184.216.34", true},
		{"public v4 2", "8.8.8.8", true},
		{"public v6", "2606:4700:4700::1111", true},
		{"public v4-in-v6 mapped", "::ffff:93.184.216.34", true},

		// Unspecified.
		{"unspecified v4", "0.0.0.0", false},
		{"unspecified v6", "::", false},

		// Loopback.
		{"loopback v4", "127.0.0.1", false},
		{"loopback v4 range", "127.255.255.254", false},
		{"loopback v6", "::1", false},
		{"loopback v4-in-v6", "::ffff:127.0.0.1", false},

		// Private (RFC 1918, RFC 4193).
		{"private 10/8", "10.0.0.1", false},
		{"private 172.16/12", "172.16.5.4", false},
		{"private 192.168/16", "192.168.1.1", false},
		{"private v4-in-v6", "::ffff:10.1.2.3", false},
		{"ULA fc00::/7", "fd12:3456:789a::1", false},

		// CGNAT.
		{"cgnat", "100.64.0.1", false},
		{"cgnat high", "100.127.255.254", false},
		{"cgnat v4-in-v6", "::ffff:100.64.0.1", false},

		// Link-local.
		{"link-local v4", "169.254.1.1", false},
		{"link-local v6", "fe80::1", false},

		// Multicast.
		{"multicast v4", "224.0.0.1", false},
		{"multicast v6", "ff02::1", false},
		{"interface-local multicast v6", "ff01::1", false},

		// Otherwise non-global (SPEC "otherwise non-global" + IANA).
		{"this-network 0/8", "0.1.2.3", false},
		{"this-network 0/8 v4-in-v6", "::ffff:0.1.2.3", false},
		{"192.0.0/24", "192.0.0.8", false},
		{"documentation TEST-NET-1", "192.0.2.5", false},
		{"documentation TEST-NET-1 v4-in-v6", "::ffff:192.0.2.1", false},
		{"6to4 relay anycast", "192.88.99.1", false},
		{"benchmarking 198.18/15", "198.18.0.1", false},
		{"benchmarking 198.18/15 v4-in-v6", "::ffff:198.18.0.1", false},
		{"documentation TEST-NET-2", "198.51.100.7", false},
		{"documentation TEST-NET-3", "203.0.113.9", false},
		{"reserved 240/4", "240.0.0.1", false},
		{"reserved 240/4 v4-in-v6", "::ffff:240.0.0.1", false},
		{"broadcast", "255.255.255.255", false},
		{"link-local v4-in-v6", "::ffff:169.254.1.1", false},
		{"multicast v4-in-v6", "::ffff:224.0.0.1", false},
		{"deprecated site-local fec0::/10", "fec0::1", false},
		{"2001::/23 IETF", "2001:1::1", false},
		{"documentation v6 2001:db8::/32", "2001:db8::1", false},
		{"6to4 2002::/16", "2002:5db8:d822::1", false},
		{"NAT64 64:ff9b::/96", "64:ff9b::c0a8:0101", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			addr := mustParseAddr(t, tt.addr)
			if got := isGlobal(addr); got != tt.want {
				t.Errorf("isGlobal(%s) = %v, want %v", tt.addr, got, tt.want)
			}
		})
	}
}
