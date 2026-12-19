package auth

import (
	"fmt"
	"net/netip"
	"strings"
)

// ClientIP resolves the client's address from the connection peer and the
// request's X-Forwarded-For hops, honouring the header only when the peer is in
// trusted (SPEC §5.4). It is pure: no net/http, no sockets.
//
// When the peer is a trusted proxy, the header is walked right to left, skipping
// trusted hops, and the first untrusted address is the client. If every hop is
// trusted the leftmost good address is used. A hop that fails to parse stops the
// walk and falls back to the last good address seen to its right, or the peer
// when there is none — so a malformed header never yields an attacker-chosen
// address.
func ClientIP(peer netip.Addr, xff []string, trusted []netip.Prefix) netip.Addr {
	peer = peer.Unmap()

	if !trustedHas(trusted, peer) {
		return peer
	}

	hops := parseHops(xff)

	var lastGood netip.Addr

	for i := len(hops) - 1; i >= 0; i-- {
		hop := hops[i]
		if !hop.IsValid() {
			return orPeer(lastGood, peer)
		}

		lastGood = hop

		if !trustedHas(trusted, hop) {
			return hop
		}
	}

	return orPeer(lastGood, peer)
}

// parseHops flattens X-Forwarded-For, which may arrive as repeated headers and
// as comma-separated lists, into one slice in wire order. A hop that is not a
// bare IP becomes an invalid netip.Addr so the walk can stop on it.
func parseHops(xff []string) []netip.Addr {
	var hops []netip.Addr

	for _, header := range xff {
		for _, part := range strings.Split(header, ",") {
			part = strings.TrimSpace(part)
			if part == "" {
				continue
			}

			addr, err := netip.ParseAddr(part)
			if err != nil {
				hops = append(hops, netip.Addr{})

				continue
			}

			hops = append(hops, addr.Unmap())
		}
	}

	return hops
}

// ParseTrustedProxies parses http.trusted_proxies entries, each a CIDR prefix
// or a bare IP (SPEC §4). A bare IP becomes a single-address prefix.
func ParseTrustedProxies(entries []string) ([]netip.Prefix, error) {
	out := make([]netip.Prefix, 0, len(entries))

	for _, entry := range entries {
		entry = strings.TrimSpace(entry)
		if entry == "" {
			return nil, fmt.Errorf("auth: trusted proxy: empty entry")
		}

		if strings.Contains(entry, "/") {
			prefix, err := netip.ParsePrefix(entry)
			if err != nil {
				return nil, fmt.Errorf("auth: trusted proxy %q: %w", entry, err)
			}

			out = append(out, prefix.Masked())

			continue
		}

		addr, err := netip.ParseAddr(entry)
		if err != nil {
			return nil, fmt.Errorf("auth: trusted proxy %q: %w", entry, err)
		}

		unmapped := addr.Unmap()
		out = append(out, netip.PrefixFrom(unmapped, unmapped.BitLen()))
	}

	return out, nil
}

// orPeer returns addr when valid, else the peer.
func orPeer(addr, peer netip.Addr) netip.Addr {
	if addr.IsValid() {
		return addr
	}

	return peer
}

// trustedHas reports whether addr falls in any trusted prefix.
func trustedHas(trusted []netip.Prefix, addr netip.Addr) bool {
	for _, prefix := range trusted {
		if prefix.Contains(addr) {
			return true
		}
	}

	return false
}
