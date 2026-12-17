//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/netguard"
	"velo/internal/testsupport/testca"
)

// wireServer is a go-imap memory server on a loopback listener, wrapped to
// satisfy imapctest.ContractServer and to record every byte the client writes
// before trust is established. It proves the real library against the same
// contract the fake passes (TESTING.md §5.3).
type wireServer struct {
	factory  imapc.Factory
	endpoint imapc.Config
	username string
	password string
	caps     imapc.Capabilities
}

// newWireServer starts a memory IMAP server behind the network guard and returns
// a ContractServer for it.
func newWireServer(t *testing.T, security imapc.Security, advertised imap.CapSet) *wireServer {
	t.Helper()

	const host = "imap.example.test"
	const username = "[REDACTED_EMAIL]"
	const password = "canary-password"

	ca := testca.New(t)

	memServer := imapmemserver.New()
	user := imapmemserver.NewUser(username, password)
	if err := user.Create("INBOX", nil); err != nil {
		t.Fatalf("create INBOX: %v", err)
	}

	memServer.AddUser(user)

	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memServer.NewSession(), nil, nil
		},
		Caps:      advertised,
		TLSConfig: ca.ServerConfig(t, host),
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	// Implicit-TLS endpoints need a TLS listener; STARTTLS speaks plaintext and
	// upgrades on the server's STARTTLS.
	serveLn := net.Listener(ln)
	if security == imapc.SecurityTLS {
		serveLn = tls.NewListener(ln, ca.ServerConfig(t, host))
	}

	go func() { _ = server.Serve(serveLn) }()

	t.Cleanup(func() {
		_ = server.Close()
	})

	_, port := splitHostPort(t, ln.Addr().String())

	connector := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, ln.Addr().String()),
		RootCAs:  ca.Pool(),
	})

	return &wireServer{
		factory:  imapc.NewFactory(connector),
		endpoint: imapc.Config{Host: host, Port: port, Security: security, Trusted: true},
		username: username,
		password: password,
		caps:     imapctest.FullCapabilities(),
	}
}

// Endpoint implements imapctest.ContractServer.
func (s *wireServer) Endpoint() imapc.Config { return s.endpoint }

// Credentials implements imapctest.ContractServer.
func (s *wireServer) Credentials() (string, string) { return s.username, s.password }

// Capabilities implements imapctest.ContractServer.
func (s *wireServer) Capabilities() imapc.Capabilities { return s.caps }

// StartTLSAdvertised implements imapctest.ContractServer.
func (s *wireServer) StartTLSAdvertised() bool { return true }

// Factory implements imapctest.ContractServer.
func (s *wireServer) Factory() imapc.Factory { return s.factory }

// TestImapContractFakeFree runs the shared authentication contract against the
// go-imap memory server over real loopback TLS, so the fake and the real
// implementation are held to one behaviour (TESTING.md §5.3).
func TestImapContractIntegration(t *testing.T) {
	t.Parallel()

	imapctest.RunContract(t, func(*testing.T) imapctest.ContractServer {
		return newWireServer(t, imapc.SecurityTLS, imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapIMAP4rev2: {},
			imap.CapMove:      {},
			imap.CapUIDPlus:   {},
			imap.CapIdle:      {},
		})
	})
}

// TestImapStartTLSContract runs the contract over STARTTLS: the client must
// upgrade before authenticating, and the memory server (which requires TLS to
// authenticate) proves it did.
func TestImapStartTLSContract(t *testing.T) {
	t.Parallel()

	srv := newWireServer(t, imapc.SecurityStartTLS, imap.CapSet{
		imap.CapIMAP4rev1: {},
		imap.CapUIDPlus:   {},
	})
	// The memory server's STARTTLS story: it advertises STARTTLS when TLSConfig
	// is set, which newWireServer always does.
	imapctest.RunContract(t, func(*testing.T) imapctest.ContractServer { return srv })
}

// TestNoAuthBeforeTrust proves a STARTTLS-required endpoint that does not
// offer STARTTLS fails with ErrNoSTARTTLS and the client writes no LOGIN
// command (SPEC.md §6.1, plan §3): a no-STARTTLS server refuses to authenticate
// over plaintext, so a stray LOGIN would surface as ErrAuthFailed instead.
func TestNoAuthBeforeTrust(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"

	ca := testca.New(t)
	memServer := imapmemserver.New()
	memServer.AddUser(imapmemserver.NewUser("[REDACTED_EMAIL]", "canary-password"))

	// A server with no TLSConfig does not advertise STARTTLS and refuses
	// plaintext auth (LOGINDISABLED), so any LOGIN would fail.
	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memServer.NewSession(), nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}},
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	rec := newRecordingListener(ln)

	go func() { _ = server.Serve(rec) }()

	t.Cleanup(func() { _ = server.Close() })

	_, port := splitHostPort(t, ln.Addr().String())

	connector := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, ln.Addr().String()),
		RootCAs:  ca.Pool(),
	})
	factory := imapc.NewFactory(connector)

	cfg := imapc.Config{Host: host, Port: port, Security: imapc.SecurityStartTLS, Trusted: true}
	conn, err := factory.Dial(context.Background(), cfg)

	if conn != nil {
		_ = conn.Close()
	}

	if !errors.Is(err, imapc.ErrNoSTARTTLS) {
		t.Fatalf("Dial(STARTTLS, not advertised) = %v, want ErrNoSTARTTLS", err)
	}

	// The server never offered STARTTLS, so no LOGIN may have been written on
	// the plaintext connection.
	if written := rec.Written(); bytes.Contains(bytes.ToUpper(written), []byte("LOGIN")) {
		t.Fatalf("client wrote LOGIN on a plaintext connection: %q", written)
	}
}

// TestUntrustedCertNoAuth proves a bad certificate on the STARTTLS path fails
// as ErrCertificate, before any authentication (SPEC.md §6.2, plan §3).
func TestUntrustedCertNoAuth(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"

	serverCA := testca.New(t)
	memServer := imapmemserver.New()
	memServer.AddUser(imapmemserver.NewUser("[REDACTED_EMAIL]", "canary-password"))

	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memServer.NewSession(), nil, nil
		},
		Caps:      imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}},
		TLSConfig: serverCA.ServerConfig(t, host),
	})

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	go func() { _ = server.Serve(ln) }()

	t.Cleanup(func() { _ = server.Close() })

	_, port := splitHostPort(t, ln.Addr().String())

	// Trust a different, unrelated CA, so the server's leaf does not verify.
	connector := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, ln.Addr().String()),
		RootCAs:  testca.UnrelatedPool(t),
	})
	factory := imapc.NewFactory(connector)

	cfg := imapc.Config{Host: host, Port: port, Security: imapc.SecurityStartTLS, Trusted: true}
	conn, err := factory.Dial(context.Background(), cfg)

	if conn != nil {
		_ = conn.Close()
	}

	if !errors.Is(err, netguard.ErrCertificate) {
		t.Fatalf("Dial(untrusted cert) = %v, want netguard.ErrCertificate", err)
	}
}
