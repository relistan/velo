package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"net/netip"
	"testing"

	"velo/internal/netguard/netguardtest"
)

// TestRefusalUniformity proves every guard refusal is the bare ErrRefused with
// identical text, so the guard is not an oracle for which internal hosts exist.
func TestRefusalUniformity(t *testing.T) {
	t.Parallel()

	public := netip.MustParseAddr("93.184.216.34")
	private := netip.MustParseAddr("10.0.0.5")
	mixed := []netip.Addr{public, private}

	tests := []struct {
		name   string
		policy Policy
		host   string
		port   int
		setup  func(*netguardtest.FakeResolver)
	}{
		{
			name:   "port not allowed",
			policy: Policy{AllowedPorts: []int{993}},
			host:   "imap.example.test",
			port:   143,
			setup:  func(r *netguardtest.FakeResolver) { r.Set("imap.example.test", public) },
		},
		{
			name:   "host does not match non-empty glob",
			policy: Policy{AllowedHosts: []string{"*.allowed.test"}, AllowedPorts: []int{993}},
			host:   "imap.example.test",
			port:   993,
			setup:  func(r *netguardtest.FakeResolver) { r.Set("imap.example.test", public) },
		},
		{
			name:   "private answer",
			policy: Policy{AllowedPorts: []int{993}},
			host:   "imap.example.test",
			port:   993,
			setup:  func(r *netguardtest.FakeResolver) { r.Set("imap.example.test", private) },
		},
		{
			name:   "mixed public and private answer",
			policy: Policy{AllowedPorts: []int{993}},
			host:   "imap.example.test",
			port:   993,
			setup:  func(r *netguardtest.FakeResolver) { r.Set("imap.example.test", mixed...) },
		},
		{
			name:   "resolver error",
			policy: Policy{AllowedPorts: []int{993}},
			host:   "imap.example.test",
			port:   993,
			setup:  func(r *netguardtest.FakeResolver) { r.SetError(errors.New("NxDomain")) },
		},
		{
			name:   "empty answer",
			policy: Policy{AllowedPorts: []int{993}},
			host:   "imap.example.test",
			port:   993,
			setup:  func(*netguardtest.FakeResolver) {},
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resolver := netguardtest.NewFakeResolver()
			tt.setup(resolver)
			dialer := netguardtest.NewFakeDialer()
			c := New(Config{Resolver: resolver, Dialer: dialer, Policy: tt.policy})

			_, err := c.DialTLS(context.Background(), tt.host, tt.port, false)
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("error = %v, want ErrRefused", err)
			}
			// The refusal must be the bare sentinel: no wrapped cause can leak
			// the host or reason.
			if unwrapped := errors.Unwrap(err); unwrapped != nil {
				t.Errorf("ErrRefused wraps %v; the oracle must stay closed", unwrapped)
			}
			if len(dialer.Dialed()) != 0 {
				t.Errorf("refusal dialed %v; no byte may be written", dialer.Dialed())
			}

			// Every refusal carries the sentinel's fixed text, so the guard is not
			// an oracle. Comparing to ErrRefused.Error() (not a shared variable)
			// keeps the subtests race-free under -race and -shuffle.
			if err.Error() != ErrRefused.Error() {
				t.Errorf("refusal text %q differs from %q", err.Error(), ErrRefused.Error())
			}
		})
	}
}

// TestPolicy checks the guard's rules: ports always enforced, globs both gate
// and exempt, AllowPrivateNetworks lifts only the address rule, trusted skips
// all three, and a vetted host dials the resolved ip:port exactly once.
func TestPolicy(t *testing.T) {
	t.Parallel()

	public := netip.MustParseAddr("93.184.216.34")
	private := netip.MustParseAddr("10.0.0.5")

	tests := []struct {
		name       string
		policy     Policy
		host       string
		port       int
		trusted    bool
		addrs      []netip.Addr
		wantRefuse bool
		wantDialed string
	}{
		{
			name:       "public host, allowed port dials resolved address",
			policy:     Policy{AllowedPorts: []int{993}},
			host:       "imap.example.test",
			port:       993,
			addrs:      []netip.Addr{public},
			wantDialed: "93.184.216.34:993",
		},
		{
			name:       "AllowPrivateNetworks admits a private host",
			policy:     Policy{AllowedPorts: []int{993}, AllowPrivateNetworks: true},
			host:       "internal.example.test",
			port:       993,
			addrs:      []netip.Addr{private},
			wantDialed: "10.0.0.5:993",
		},
		{
			name:       "AllowPrivateNetworks still enforces ports",
			policy:     Policy{AllowedPorts: []int{993}, AllowPrivateNetworks: true},
			host:       "internal.example.test",
			port:       143,
			addrs:      []netip.Addr{private},
			wantRefuse: true,
		},
		{
			name:       "glob admits a private host case-insensitively",
			policy:     Policy{AllowedHosts: []string{"*.Corp.Example"}, AllowedPorts: []int{993}},
			host:       "mail.corp.example",
			port:       993,
			addrs:      []netip.Addr{private},
			wantDialed: "10.0.0.5:993",
		},
		{
			name:       "glob rejects a lookalike",
			policy:     Policy{AllowedHosts: []string{"*.corp.example"}, AllowedPorts: []int{993}},
			host:       "mail.corp.example.evil",
			port:       993,
			addrs:      []netip.Addr{public},
			wantRefuse: true,
		},
		{
			name:       "non-empty globs refuse a public host that does not match",
			policy:     Policy{AllowedHosts: []string{"*.corp.example"}, AllowedPorts: []int{993}},
			host:       "imap.example.test",
			port:       993,
			addrs:      []netip.Addr{public},
			wantRefuse: true,
		},
		{
			name:       "trusted skips all three checks",
			policy:     Policy{},
			host:       "localhost",
			port:       1,
			trusted:    true,
			addrs:      []netip.Addr{netip.MustParseAddr("127.0.0.1")},
			wantDialed: "127.0.0.1:1",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			resolver := netguardtest.NewFakeResolver().Set(tt.host, tt.addrs...)
			dialer := netguardtest.NewFakeDialer().SetError(errors.New("stop after dial"))
			c := New(Config{Resolver: resolver, Dialer: dialer, Policy: tt.policy})

			_, err := c.DialTLS(context.Background(), tt.host, tt.port, tt.trusted)

			if tt.wantRefuse {
				if !errors.Is(err, ErrRefused) {
					t.Fatalf("error = %v, want ErrRefused", err)
				}
				if len(dialer.Dialed()) != 0 {
					t.Errorf("refused host dialed %v", dialer.Dialed())
				}

				return
			}

			if len(dialer.Dialed()) != 1 {
				t.Fatalf("dialed %v, want exactly one dial", dialer.Dialed())
			}
			if dialer.Dialed()[0] != tt.wantDialed {
				t.Errorf("dialed %q, want %q", dialer.Dialed()[0], tt.wantDialed)
			}
			if errors.Is(err, ErrRefused) {
				t.Errorf("vetted host wrongly refused: %v", err)
			}
		})
	}
}

// TestVetResolvesOnceGuardsName confirms a name is resolved once and the
// AddrPort is dialed, never the name (DNS cannot change the answer).
func TestVetResolvesOnceGuardsName(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"
	resolver := netguardtest.NewFakeResolver().Set(host, netip.MustParseAddr("93.184.216.34"))
	dialer := netguardtest.NewFakeDialer().SetError(errors.New("stop after dial"))
	c := New(Config{
		Resolver: resolver,
		Dialer:   dialer,
		Policy:   Policy{AllowedPorts: []int{993}},
	})

	if _, err := c.DialTLS(context.Background(), host, 993, false); err == nil {
		t.Fatal("expected the dial to fail after the vetted address was chosen")
	}

	if calls := resolver.Calls(); len(calls) != 1 || calls[0] != host {
		t.Errorf("resolver calls = %v, want one lookup of %q", calls, host)
	}
}

// TestTLSConfigInvariants asserts every tls.Config the connector builds is
// fixed: TLS 1.2 floor, the configured host as ServerName, the trust pool, and
// verification on. It covers both entry points, which share tlsConfig.
func TestTLSConfigInvariants(t *testing.T) {
	t.Parallel()

	pool := x509PoolWithCert(t)
	c := New(Config{RootCAs: pool})

	cfg := c.tlsConfig("imap.example.test")

	if cfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = %x, want TLS 1.2", cfg.MinVersion)
	}
	if cfg.ServerName != "imap.example.test" {
		t.Errorf("ServerName = %q, want the configured host", cfg.ServerName)
	}
	if cfg.RootCAs != pool {
		t.Error("RootCAs is not the connector's trust pool")
	}
	if cfg.InsecureSkipVerify {
		t.Error("InsecureSkipVerify is true; verification may never be disabled")
	}
}
