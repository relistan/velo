package netguard

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/netip"
)

// DialVetted connects to host:port, applies the network guard, resolves the
// host once, dials the vetted address and returns the plaintext connection. It
// performs no TLS handshake: it is the dialing half of the STARTTLS and
// plaintext paths, where the protocol upgrade (if any) happens on the returned
// net.Conn.
//
// It is for STARTTLS protocols only: never send credentials on this connection
// before the caller has upgraded it. Callers that need implicit TLS use DialTLS.
//
// trusted marks the operator's default server: it skips the guard's host, port
// and address checks (the operator may run an internal server), but the host is
// still resolved here.
func (c *Connector) DialVetted(ctx context.Context, host string, port int, trusted bool) (net.Conn, error) {
	addr, err := c.vet(ctx, host, port, trusted)
	if err != nil {
		return nil, err
	}

	conn, err := c.dialer.DialContext(ctx, "tcp", addr.String())
	if err != nil {
		// Dial failures are not guard refusals: the guard has already passed.
		return nil, fmt.Errorf("%w: %w", ErrDial, err)
	}

	return conn, nil
}

// DialTLS connects to host:port and completes an implicit TLS handshake
// immediately, returning a certificate-verified *tls.Conn or an error. The
// returned value is a net.Conn so callers do not hold a *tls.Config.
//
// trusted marks the operator's default server: it skips the guard's host, port
// and address checks (the operator may run an internal server), but the host is
// still resolved here and verification still applies.
func (c *Connector) DialTLS(ctx context.Context, host string, port int, trusted bool) (net.Conn, error) {
	conn, err := c.DialVetted(ctx, host, port, trusted)
	if err != nil {
		return nil, err
	}

	return c.handshake(ctx, conn, host)
}

// DialStartTLS connects to host:port in the clear, hands the plaintext
// connection to start (the caller's STARTTLS exchange), and then completes a TLS
// handshake over the upgraded connection. If start fails its error is returned
// unchanged (so the caller's "server does not support STARTTLS" sentinel
// survives) and the connection is closed with no handshake attempted. The
// returned value is a certificate-verified net.Conn.
//
// The plaintext connection is reachable only through start; a caller that needs
// it for anything else is a design error.
func (c *Connector) DialStartTLS(
	ctx context.Context,
	host string,
	port int,
	trusted bool,
	start func(ctx context.Context, plain net.Conn) error,
) (net.Conn, error) {
	addr, err := c.vet(ctx, host, port, trusted)
	if err != nil {
		return nil, err
	}

	conn, err := c.dialer.DialContext(ctx, "tcp", addr.String())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDial, err)
	}

	if start != nil {
		if err := start(ctx, conn); err != nil {
			_ = conn.Close()

			return nil, err
		}
	}

	return c.handshake(ctx, conn, host)
}

// handshake wraps conn in TLS, verifies host, and classifies any failure.
func (c *Connector) handshake(ctx context.Context, conn net.Conn, host string) (net.Conn, error) {
	tlsConn := tls.Client(conn, c.TLSConfig(host))

	if err := tlsConn.HandshakeContext(ctx); err != nil {
		_ = tlsConn.Close()

		return nil, ClassifyHandshake(err)
	}

	return tlsConn, nil
}

// ClassifyHandshake maps a TLS handshake error to ErrCertificate or
// ErrHandshake. A certificate problem (unknown authority, wrong host name)
// becomes ErrCertificate with the cause wrapped; everything else becomes
// ErrHandshake. Exported so callers that run the handshake through a library
// (imapc's STARTTLS path) classify it the same way as netguard's own paths.
func ClassifyHandshake(err error) error {
	var (
		unknownAuthority x509.UnknownAuthorityError
		hostname         x509.HostnameError
		certVerify       *tls.CertificateVerificationError
	)

	switch {
	case errors.As(err, &unknownAuthority):
		return fmt.Errorf("%w: %w", ErrCertificate, err)
	case errors.As(err, &hostname):
		return fmt.Errorf("%w: %w", ErrCertificate, err)
	case errors.As(err, &certVerify):
		return fmt.Errorf("%w: %w", ErrCertificate, err)
	default:
		return fmt.Errorf("%w: %w", ErrHandshake, err)
	}
}

// vet resolves host once and applies the guard. It returns the single
// netip.AddrPort to dial, never the name (TOCTOU, SPEC.md §6.3). Every guard
// refusal is the bare ErrRefused.
func (c *Connector) vet(ctx context.Context, host string, port int, trusted bool) (netip.AddrPort, error) {
	matched := hostAllowed(c.policy.AllowedHosts, host)

	if !trusted {
		// Rule 1: when AllowedHosts is non-empty a host must match it. A match
		// also exempts the host from the private-address refusal below.
		if len(c.policy.AllowedHosts) > 0 && !matched {
			return netip.AddrPort{}, ErrRefused
		}

		// Rule 2: the port must be allowed, whatever AllowPrivateNetworks says.
		if !c.policy.portAllowed(port) {
			return netip.AddrPort{}, ErrRefused
		}
	}

	// Both paths resolve once, through the injected Resolver, and dial the
	// vetted AddrPort below; dialing the name would use the system resolver
	// (TESTING.md §4.5).
	addrs, err := c.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil {
		if trusted {
			// A trusted server's resolution failure is not a guard refusal.
			return netip.AddrPort{}, fmt.Errorf("netguard: resolve %s: %w", host, err)
		}

		return netip.AddrPort{}, ErrRefused
	}
	if len(addrs) == 0 {
		// An empty answer is refused on both paths, though a trusted host that
		// does not resolve is a resolvable-name problem, not a guard refusal.
		if trusted {
			return netip.AddrPort{}, fmt.Errorf("netguard: resolve %s: no addresses", host)
		}

		return netip.AddrPort{}, ErrRefused
	}

	// Rule 3: refuse if any answer is non-global, unless the host is exempt
	// (allowed-glob match or AllowPrivateNetworks). Never filter a mixed answer
	// down to its public address.
	if !trusted && !matched && !c.policy.AllowPrivateNetworks {
		for _, addr := range addrs {
			if !isGlobal(addr) {
				return netip.AddrPort{}, ErrRefused
			}
		}
	}

	return netip.AddrPortFrom(addrs[0].Unmap(), uint16(port)), nil
}

// DialFetch connects to host:port for the image proxy (017, SPEC §13.3). It
// applies the guard's **address** rules only: it ignores AllowedHosts,
// AllowedPorts and AllowPrivateNetworks, because those are mail-server policy
// (§6.3), not image-proxy policy. It resolves the host once, refuses any
// non-global answer unconditionally, dials the vetted address and completes a
// certificate-verified TLS handshake against the operator's trust pool. The
// caller supplies the scheme's default port (80/443).
func (c *Connector) DialFetch(ctx context.Context, host string, port int) (net.Conn, error) {
	addrs, err := c.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, ErrRefused
	}

	for _, addr := range addrs {
		if !isGlobal(addr) {
			return nil, ErrRefused
		}
	}

	addrport := netip.AddrPortFrom(addrs[0].Unmap(), uint16(port))

	conn, err := c.dialer.DialContext(ctx, "tcp", addrport.String())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDial, err)
	}

	return c.handshake(ctx, conn, host)
}

// DialFetchPlain connects to host:port for an http (not https) image-proxy
// fetch. Like DialFetch it applies only the guard's address rules, resolves
// once, refuses any non-global answer and dials the vetted address; it performs
// no TLS handshake because the scheme is plain http.
func (c *Connector) DialFetchPlain(ctx context.Context, host string, port int) (net.Conn, error) {
	addrs, err := c.resolver.LookupNetIP(ctx, "ip", host)
	if err != nil || len(addrs) == 0 {
		return nil, ErrRefused
	}

	for _, addr := range addrs {
		if !isGlobal(addr) {
			return nil, ErrRefused
		}
	}

	addrport := netip.AddrPortFrom(addrs[0].Unmap(), uint16(port))

	conn, err := c.dialer.DialContext(ctx, "tcp", addrport.String())
	if err != nil {
		return nil, fmt.Errorf("%w: %w", ErrDial, err)
	}

	return conn, nil
}
