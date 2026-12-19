// Package netguard owns every outbound connection Velo makes to a mail
// server. It bundles two things that always travel together: transport security
// (implicit TLS, or a plaintext connection upgraded with the protocol's own
// STARTTLS handshake) and the network guard of SPEC.md §6.3, which stops a
// user-chosen host from being used to probe the operator's network.
//
// # Trust
//
// A connection only ever becomes a certificate-verified *tls.Conn. There is no
// way to turn verification off: every tls.Config sets MinVersion to TLS 1.2,
// the configured host name as ServerName, and a non-nil RootCAs pool. A caller
// never receives the raw socket; the plaintext connection is exposed only to
// the caller-supplied STARTTLS callback, and only until the upgrade.
//
// # The guard
//
// For an untrusted (user-entered) server the connector refuses, before a byte
// is written, a host that fails the allowed_hosts glob, a port outside
// allowed_ports, or a host that resolves to an address that is not global
// (loopback, private, CGNAT, link-local, multicast, unspecified, documentation
// or otherwise non-global). The host is resolved once and the vetted address is
// dialed, never the name, so DNS cannot change the answer between the check and
// the connect (TOCTOU). Every refusal is the same ErrRefused value with the
// same text, so the guard cannot be used to map which internal hosts exist.
//
// A trusted server — the operator's configured default — skips the three
// checks but is still resolved and dialed by address, and still verified.
//
// # Test builds
//
// The default dialer (DefaultDialer) refuses to dial in a unit-test binary, so
// an unfaked connection attempt fails loudly instead of reaching the network
// (TESTING.md §11.5). Inject a Dialer in tests.
package netguard

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"path"
	"strings"

	"crypto/x509"
)

// Resolver resolves a host name once to the addresses the connector dials. A
// *net.Resolver satisfies it; tests inject a fake (TESTING.md §5.1).
type Resolver interface {
	LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error)
}

// Dialer opens a TCP connection to a vetted netip.AddrPort. A *net.Dialer
// satisfies it; tests inject a fake.
type Dialer interface {
	DialContext(ctx context.Context, network, address string) (net.Conn, error)
}

// Policy is the network guard's rules, mapped from config's custom_servers
// section (SPEC.md §4, §6.3) by the caller. The zero value is the strictest:
// no host allowed, no port allowed, no private addresses.
type Policy struct {
	// AllowedHosts is a list of case-insensitive path.Match globs. When it is
	// non-empty a host must match one to be dialed, and a matching host is
	// exempt from the private-address refusal (SPEC.md §6.3). Both jobs are
	// done by the same match.
	AllowedHosts []string
	// AllowedPorts lists the ports a user-configured mail server may use. A
	// port not in the list is refused. It is not applied to the operator's
	// trusted default servers.
	AllowedPorts []int
	// AllowPrivateNetworks lifts the private-address refusal for every host.
	AllowPrivateNetworks bool
}

// Config is the connector's dependencies. New fills nil fields with guarded
// defaults, so a half-built Config fails closed rather than reaching the
// network. cmd/velo builds the real values (SPEC.md §4.5).
type Config struct {
	Resolver Resolver
	Dialer   Dialer
	RootCAs  *x509.CertPool
	Policy   Policy
}

// Connector dials a mail server over verified TLS or STARTTLS, applying the
// network guard first. It is safe for concurrent use.
type Connector struct {
	resolver Resolver
	dialer   Dialer
	rootCAs  *x509.CertPool
	policy   Policy
}

// The guard's three refusals share one value and one fixed text, so an error
// can never be used to tell which internal host exists (SPEC.md §6.3). It is
// deliberately bare: it wraps nothing, because a wrapped cause would leak the
// host or reason through errors.Unwrap.
var ErrRefused = errors.New("netguard: server refused")

// ErrCertificate reports a trust or host-name failure: the server's certificate
// did not verify against the configured roots, or was issued for another name
// (SPEC.md §6.2). The cause is wrapped and reachable with errors.As.
var ErrCertificate = errors.New("netguard: certificate verification failed")

// ErrHandshake reports every other TLS failure — a version mismatch, or a
// plaintext peer where TLS was expected. It is never reported as a certificate
// problem.
var ErrHandshake = errors.New("netguard: tls handshake failed")

// ErrDial reports that the guard passed but the TCP connect to the vetted
// address failed (host down, connection refused, no route). It is distinct from
// ErrRefused (a guard refusal) so a caller can tell "we would not connect" from
// "the server would not answer".
var ErrDial = errors.New("netguard: dial failed")

// New builds a Connector. Nil dependencies fall back to guarded defaults:
// a resolver that refuses, DefaultDialer, and an empty trust pool (trusting
// nothing) so a missing RootCAs cannot silently fall back to the system roots.
func New(c Config) *Connector {
	resolver := c.Resolver
	if resolver == nil {
		resolver = refusingResolver{}
	}

	dialer := c.Dialer
	if dialer == nil {
		dialer = DefaultDialer()
	}

	rootCAs := c.RootCAs
	if rootCAs == nil {
		rootCAs = x509.NewCertPool()
	}

	return &Connector{
		resolver: resolver,
		dialer:   dialer,
		rootCAs:  rootCAs,
		policy:   c.Policy,
	}
}

// refusingResolver is the default when no Resolver is injected. It fails
// closed: resolving nothing means nothing can be dialed.
type refusingResolver struct{}

func (refusingResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return nil, errors.New("netguard: no Resolver configured")
}

// hostAllowed reports whether host matches any of the case-insensitive globs.
// path.Match (not filepath.Match) is used because the patterns the config
// validator accepts are separator-free (SPEC.md §4, §6.3).
func hostAllowed(patterns []string, host string) bool {
	h := strings.ToLower(host)

	for _, pattern := range patterns {
		ok, err := path.Match(strings.ToLower(pattern), h)
		if err == nil && ok {
			return true
		}
	}

	return false
}

// portAllowed reports whether port is one of the operator's allowed ports.
func (p Policy) portAllowed(port int) bool {
	for _, allowed := range p.AllowedPorts {
		if allowed == port {
			return true
		}
	}

	return false
}
