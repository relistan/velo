package imapc

import (
	"context"
	"errors"
	"io"
	"net"
	"net/netip"
	"sync"
	"testing"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
)

// This file drives the real factory and conn against the go-imap memory server
// over an in-memory net.Pipe, so Login/Capabilities/Close execute for real in the
// unit tier without any socket (net.Pipe touches no network). The integration
// tier repeats the same behaviour over loopback TLS (TESTING.md §5.3); here the
// point is unit coverage of the wire wrapper.

// pipeListener hands the server exactly one pre-dialed connection, then reports
// EOF so Serve returns. Its other end is what the fake dialer returns.
type pipeListener struct {
	conn net.Conn
	once sync.Once
	done chan struct{}
}

func newPipeListener(conn net.Conn) *pipeListener {
	return &pipeListener{conn: conn, done: make(chan struct{})}
}

func (l *pipeListener) Accept() (net.Conn, error) {
	var out net.Conn

	served := false

	l.once.Do(func() {
		out = l.conn
		served = true
	})

	if served {
		return out, nil
	}

	<-l.done

	return nil, io.EOF
}

func (l *pipeListener) Close() error {
	select {
	case <-l.done:
	default:
		close(l.done)
	}

	return nil
}

func (l *pipeListener) Addr() net.Addr { return pipeAddr{} }

type pipeAddr struct{}

func (pipeAddr) Network() string { return "pipe" }
func (pipeAddr) String() string  { return "pipe" }

// startMemoryServer runs a go-imap memory server over a net.Pipe and returns a
// factory whose dialer connects to it, plus the module's close.
func startMemoryServer(t *testing.T, username, password string) Factory {
	t.Helper()

	memServer := imapmemserver.New()
	memServer.AddUser(imapmemserver.NewUser(username, password))

	server := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memServer.NewSession(), nil, nil
		},
		Caps: imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapUIDPlus:   {},
		},
		// Plaintext auth only over the pipe; the production path proves TLS in
		// the integration tier.
		InsecureAuth: true,
	})

	clientConn, serverConn := net.Pipe()
	ln := newPipeListener(serverConn)

	go func() { _ = server.Serve(ln) }()

	t.Cleanup(func() {
		_ = ln.Close()
		_ = clientConn.Close()
		_ = server.Close()
	})

	resolver := netguardtest.NewFakeResolver().Set("h.test", netip.MustParseAddr("93.184.216.34"))
	dialer := netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		return clientConn, nil
	})

	return NewFactory(netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer}))
}

// TestFactoryRoundTripPlain drives the real conn: greeting, LOGIN, capabilities
// and Close over the in-memory pipe.
func TestFactoryRoundTripPlain(t *testing.T) {
	t.Parallel()

	const user = "ann"
	const pass = "canary-password"

	f := startMemoryServer(t, user, pass)

	conn, err := f.Dial(context.Background(), Config{
		Host: "h.test", Port: 143, Security: SecurityNone, Trusted: true,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	if err := conn.Login(context.Background(), user, pass); err != nil {
		t.Fatalf("Login(right credentials) = %v", err)
	}

	caps := conn.Capabilities()
	if err := CheckRequired(caps); err != nil {
		t.Fatalf("CheckRequired = %v, want nil for UIDPLUS server", err)
	}

	if !caps.Rev1 || !caps.UIDPlus {
		t.Fatalf("capabilities = %+v, want IMAP4rev1 + UIDPLUS", caps)
	}

	if err := conn.Close(); err != nil {
		t.Fatalf("Close = %v", err)
	}

	// Close is idempotent.
	if err := conn.Close(); err != nil {
		t.Fatalf("second Close = %v, want nil", err)
	}
}

// TestFactoryLoginRefused proves a real server refusal becomes ErrAuthFailed.
func TestFactoryLoginRefused(t *testing.T) {
	t.Parallel()

	f := startMemoryServer(t, "ann", "canary-password")

	conn, err := f.Dial(context.Background(), Config{
		Host: "h.test", Port: 143, Security: SecurityNone, Trusted: true,
	})
	if err != nil {
		t.Fatalf("Dial: %v", err)
	}

	err = conn.Login(context.Background(), "ann", "wrong")
	if !errors.Is(err, ErrAuthFailed) {
		t.Fatalf("Login(wrong) = %v, want ErrAuthFailed", err)
	}

	_ = conn.Close()
}

// TestLoginContextCancelled proves a cancelled context short-circuits Login.
func TestLoginContextCancelled(t *testing.T) {
	t.Parallel()

	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	c := &conn{}
	if err := c.Login(ctx, "u", "p"); !errors.Is(err, context.Canceled) {
		t.Fatalf("Login(cancelled) = %v, want context.Canceled", err)
	}
}
