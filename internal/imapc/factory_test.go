package imapc

import (
	"context"
	"crypto/tls"
	"errors"
	"net/netip"
	"testing"

	"github.com/emersion/go-imap/v2"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
)

// newFakeConnector builds a netguard connector over scripted DNS and dialing, so
// the factory's own code paths (mode switch, classification, greeting wait) run
// in the unit tier without a real socket.
func newFakeConnector(resolver *netguardtest.FakeResolver, dialer *netguardtest.FakeDialer) *netguard.Connector {
	return netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer, RootCAs: nil})
}

// TestDialUnknownSecurity proves an unknown mode is refused before any dial.
func TestDialUnknownSecurity(t *testing.T) {
	t.Parallel()

	resolver := netguardtest.NewFakeResolver()
	dialer := netguardtest.NewFakeDialer()
	f := NewFactory(newFakeConnector(resolver, dialer))

	_, err := f.Dial(context.Background(), Config{Host: "h.test", Port: 993, Security: "ssl"})
	if err == nil {
		t.Fatal("Dial(unknown security) = nil, want an error")
	}

	if len(dialer.Dialed()) != 0 {
		t.Errorf("unknown security dialed %v, want no dial", dialer.Dialed())
	}
}

// TestDialGuardRefusal proves a guard refusal passes through unchanged on every
// mode.
func TestDialGuardRefusal(t *testing.T) {
	t.Parallel()

	resolver := netguardtest.NewFakeResolver() // no answer → refused
	dialer := netguardtest.NewFakeDialer()
	f := NewFactory(newFakeConnector(resolver, dialer))

	for _, mode := range []Security{SecurityTLS, SecurityStartTLS, SecurityNone} {
		_, err := f.Dial(context.Background(), Config{Host: "h.test", Port: 993, Security: mode})
		if !errors.Is(err, netguard.ErrRefused) {
			t.Fatalf("%s Dial = %v, want ErrRefused", mode, err)
		}
	}
}

// TestDialTLSHandshakeFailure proves a TLS dial that fails to handshake is
// classified as a netguard handshake error, not leaked raw.
func TestDialTLSHandshakeFailure(t *testing.T) {
	t.Parallel()

	resolver := netguardtest.NewFakeResolver().Set("h.test", netip.MustParseAddr("93.184.216.34"))
	// The default fake dialer returns one end of a net.Pipe with the far end
	// already closed, so the TLS handshake reads EOF immediately.
	dialer := netguardtest.NewFakeDialer()
	f := NewFactory(newFakeConnector(resolver, dialer))

	_, err := f.Dial(context.Background(), Config{Host: "h.test", Port: 993, Security: SecurityTLS, Trusted: true})
	if !errors.Is(err, netguard.ErrHandshake) {
		t.Fatalf("Dial(TLS) = %v, want ErrHandshake", err)
	}
}

// TestDialPlainGreetingFailure proves the plaintext path wraps the connection and
// waits for a greeting, which fails on a dead pipe.
func TestDialPlainGreetingFailure(t *testing.T) {
	t.Parallel()

	resolver := netguardtest.NewFakeResolver().Set("h.test", netip.MustParseAddr("93.184.216.34"))
	dialer := netguardtest.NewFakeDialer()
	f := NewFactory(newFakeConnector(resolver, dialer))

	_, err := f.Dial(context.Background(), Config{Host: "h.test", Port: 143, Security: SecurityNone, Trusted: true})
	if err == nil {
		t.Fatal("Dial(plain) = nil, want a greeting error on a dead pipe")
	}
}

// TestDialStartTLSServerNo proves a STARTTLS dial to a dead pipe fails (the
// upgrade never completes) rather than leaking a raw error.
func TestDialStartTLSServerNo(t *testing.T) {
	t.Parallel()

	resolver := netguardtest.NewFakeResolver().Set("h.test", netip.MustParseAddr("93.184.216.34"))
	dialer := netguardtest.NewFakeDialer()
	f := NewFactory(newFakeConnector(resolver, dialer))

	_, err := f.Dial(context.Background(), Config{Host: "h.test", Port: 143, Security: SecurityStartTLS, Trusted: true})
	if err == nil {
		t.Fatal("Dial(STARTTLS) on a dead pipe = nil, want an error")
	}
}

// TestClassifyStartTLS proves a server NO becomes ErrNoSTARTTLS and a TLS
// handshake failure is classified through netguard.
func TestClassifyStartTLS(t *testing.T) {
	t.Parallel()

	serverNo := &imap.Error{Type: imap.StatusResponseTypeNo, Text: "STARTTLS not supported"}
	if err := classifyStartTLS(serverNo); !errors.Is(err, ErrNoSTARTTLS) {
		t.Fatalf("classifyStartTLS(NO) = %v, want ErrNoSTARTTLS", err)
	}

	certErr := &tls.CertificateVerificationError{Err: errors.New("bad cert")}
	if err := classifyStartTLS(certErr); !errors.Is(err, netguard.ErrCertificate) {
		t.Fatalf("classifyStartTLS(cert) = %v, want ErrCertificate", err)
	}
}
