package netguard

import (
	"net/netip"
)

// nonGlobalPrefixes lists the address blocks SPEC.md §6.3 calls "otherwise
// non-global" but that netip's IsGlobalUnicast does not exclude. The
// classification is a prefix table checked after the address methods, not a
// reliance on IsGlobalUnicast alone (which is true for 10/8, 100.64/10,
// 192.0.2/24, 198.18/15, 240/4, 2001:db8::/32, 2002::/16 and fec0::/10).
//
// The table is written from the SPEC and the IANA special-purpose registry, not
// from the implementation, so an omission in one fails a test in the other.
type prefixClass struct {
	prefix string
	why    string
}

func nonGlobalPrefixes() []prefixClass {
	return []prefixClass{
		// IPv4
		{"0.0.0.0/8", "this-network"},
		{"100.64.0.0/10", "CGNAT"},
		{"192.0.0.0/24", "IETF protocol assignments"},
		{"192.0.2.0/24", "documentation TEST-NET-1"},
		{"192.88.99.0/24", "6to4 relay anycast"},
		{"198.18.0.0/15", "benchmarking"},
		{"198.51.100.0/24", "documentation TEST-NET-2"},
		{"203.0.113.0/24", "documentation TEST-NET-3"},
		{"240.0.0.0/4", "reserved"},
		// IPv4 broadcast
		{"255.255.255.255/32", "broadcast"},
		// IPv6
		{"fc00::/7", "unique local"},
		{"fec0::/10", "deprecated site-local"},
		{"2001::/23", "IETF protocol assignments"},
		{"2001:db8::/32", "documentation"},
		{"2002::/16", "6to4 (embeds a v4 to vet)"},
		{"64:ff9b::/96", "NAT64 (embeds a v4 to vet)"},
	}
}

// isGlobal reports whether addr is a public, global unicast address safe to
// dial for a user-chosen host. It unmaps IPv4-in-IPv6 first, then refuses the
// address methods and the non-global prefixes above.
func isGlobal(addr netip.Addr) bool {
	if addr.Is4In6() {
		addr = addr.Unmap()
	}

	switch {
	case !addr.IsValid():
		return false
	case addr.IsUnspecified():
		return false
	case addr.IsLoopback():
		return false
	case addr.IsPrivate():
		return false
	case addr.IsLinkLocalUnicast():
		return false
	case addr.IsLinkLocalMulticast():
		return false
	case addr.IsMulticast():
		return false
	case addr.IsInterfaceLocalMulticast():
		return false
	}

	for _, class := range nonGlobalPrefixes() {
		prefix, err := netip.ParsePrefix(class.prefix)
		if err != nil {
			// The table is a compile-time constant; a parse failure is a bug,
			// not an input-dependent outcome.
			continue
		}
		if prefix.Contains(addr) {
			return false
		}
	}

	// Everything left must be a normal global unicast address. The zero Addr and
	// any remaining non-unicast already returned false above.
	return addr.IsGlobalUnicast()
}
