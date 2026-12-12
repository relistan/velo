//go:build integration

// Package integration holds the tests that exercise a real boundary: here, a
// real TLS handshake over a loopback socket against a per-test certificate
// authority (TESTING.md §2.2). Nothing here is faked except DNS, so the trust
// path is proven where it can only be proven: with crypto/x509 reading the real
// clock.
package integration

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
	"velo/internal/testsupport"
	"velo/internal/testsupport/testca"
)

// testDeadline is a fixed absolute instant, not a real-time read: integration
// lint forbids time.Now, and SetDeadline only needs an instant far enough out
// that a passing test never reaches it.
func testDeadline() time.Time {
	return time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC)
}

// tlsServer accepts loopback connections, completes a TLS handshake with cfg,
// and signals on canarySeen when a handler reads the canary string. Close stops
// the accept loop and waits for every handler, so goleak stays quiet.
type tlsServer struct {
	ln         net.Listener
	cfg        *tls.Config
	canary     string
	canarySeen chan struct{}
	accepted   atomic.Int32
	gotCanary  atomic.Bool
	acceptWG   sync.WaitGroup
	connWG     sync.WaitGroup
	closeOnce  sync.Once
	mu         sync.Mutex
	conns      []net.Conn
}

func startTLSServer(t *testing.T, cfg *tls.Config, canary string) (*tlsServer, string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	s := &tlsServer{ln: ln, cfg: cfg, canary: canary, canarySeen: make(chan struct{}, 1)}
	s.acceptWG.Add(1)

	go s.accept()

	t.Cleanup(s.Close)

	return s, ln.Addr().String()
}

func (s *tlsServer) accept() {
	defer s.acceptWG.Done()

	for {
		conn, err := s.ln.Accept()
		if err != nil {
			return
		}

		s.accepted.Add(1)

		s.mu.Lock()
		s.conns = append(s.conns, conn)
		s.mu.Unlock()

		s.connWG.Add(1)

		go s.handle(conn)
	}
}

func (s *tlsServer) handle(conn net.Conn) {
	defer s.connWG.Done()
	defer func() { _ = conn.Close() }()

	_ = conn.SetDeadline(testDeadline())

	srv := tls.Server(conn, s.cfg)
	if err := srv.Handshake(); err != nil {
		return
	}

	buf := make([]byte, 256)
	n, _ := srv.Read(buf)
	if s.canary != "" && n > 0 && contains(buf[:n], []byte(s.canary)) {
		s.gotCanary.Store(true)

		select {
		case s.canarySeen <- struct{}{}:
		default:
		}
	}
}

func (s *tlsServer) Close() {
	s.closeOnce.Do(func() {
		_ = s.ln.Close()
		s.acceptWG.Wait()

		s.mu.Lock()
		for _, conn := range s.conns {
			_ = conn.Close()
		}
		s.mu.Unlock()

		s.connWG.Wait()
	})
}

// plainServer is the STARTTLS line server: it runs handler with each accepted
// plaintext connection and, when handler asks, upgrades to TLS afterwards.
type plainServer struct {
	ln        net.Listener
	accepted  atomic.Int32
	acceptWG  sync.WaitGroup
	connWG    sync.WaitGroup
	closeOnce sync.Once
	mu        sync.Mutex
	conns     []net.Conn
}

func startPlainServer(t *testing.T, handler func(net.Conn)) (*plainServer, string) {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	s := &plainServer{ln: ln}
	s.acceptWG.Add(1)

	go func() {
		defer s.acceptWG.Done()

		for {
			conn, err := ln.Accept()
			if err != nil {
				return
			}

			s.accepted.Add(1)

			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()

			s.connWG.Add(1)

			go func() {
				defer s.connWG.Done()
				defer func() { _ = conn.Close() }()

				handler(conn)
			}()
		}
	}()

	// Close the server and wait for its handlers, so a leaked goroutine cannot
	// outlive the test.
	t.Cleanup(s.Close)

	return s, ln.Addr().String()
}

func (s *plainServer) Close() {
	s.closeOnce.Do(func() {
		_ = s.ln.Close()
		s.acceptWG.Wait()

		s.mu.Lock()
		for _, conn := range s.conns {
			_ = conn.Close()
		}
		s.mu.Unlock()

		s.connWG.Wait()
	})
}

// splitHostPort turns a loopback listener address into host and port the
// connector's signature wants. In integration tests, net.SplitHostPort is
// fine (it is only the config package that reimplements it).
func splitHostPort(t *testing.T, addr string) (string, int) {
	t.Helper()

	hostStr, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		t.Fatalf("split %q: %v", addr, err)
	}

	port, err := net.LookupPort("tcp", portStr)
	if err != nil {
		t.Fatalf("port %q: %v", portStr, err)
	}

	return hostStr, port
}

func contains(haystack, needle []byte) bool {
	if len(needle) == 0 {
		return true
	}

	for i := 0; i+len(needle) <= len(haystack); i++ {
		match := true

		for j := range needle {
			if haystack[i+j] != needle[j] {
				match = false

				break
			}
		}

		if match {
			return true
		}
	}

	return false
}

// resolverFor maps a real host name to the loopback listener, so ServerName
// stays a real name and nothing depends on DNS.
func resolverFor(t *testing.T, host, addr string) *netguardtest.FakeResolver {
	t.Helper()

	listenHost, _ := splitHostPort(t, addr)
	ip, err := netip.ParseAddr(listenHost)
	if err != nil {
		t.Fatalf("listener address %q is not a netip.Addr: %v", listenHost, err)
	}

	return netguardtest.NewFakeResolver().Set(host, ip)
}

// TestImplicitTLS proves a verified implicit-TLS handshake against a CA leaf
// succeeds, then carries a canary to the server (the plumbing works).
func TestImplicitTLS(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"
	const canary = "P2-CANARY-implicit"

	ca := testca.New(t)
	srv, addr := startTLSServer(t, ca.ServerConfig(t, host), canary)

	_, port := splitHostPort(t, addr)
	c := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, addr),
		RootCAs:  ca.Pool(),
	})

	conn, err := c.DialTLS(context.Background(), host, port, true)
	if err != nil {
		t.Fatalf("DialTLS: %v", err)
	}
	defer func() { _ = conn.Close() }()

	if _, err := conn.Write([]byte(canary)); err != nil {
		t.Fatalf("write canary: %v", err)
	}

	// Wait for the server to read the canary (testsupport.Await is the
	// sanctioned watchdog), then close. Closing first would race the server's
	// read against the client shutdown.
	testsupport.Await(t, srv.canarySeen, testsupport.DefaultTimeout)

	_ = conn.Close()
	srv.Close()

	if !srv.gotCanary.Load() {
		t.Error("server never received the canary over the verified connection")
	}
}

// TestStartTLS proves the plaintext connection is upgraded through the caller's
// STARTTLS exchange and then verified.
func TestStartTLS(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"
	const canary = "P2-CANARY-starttls"

	ca := testca.New(t)
	serverCfg := ca.ServerConfig(t, host)
	gotCanary := make(chan struct{}, 1)

	_, addr := startPlainServer(t, func(conn net.Conn) {
		_ = conn.SetDeadline(testDeadline())

		buf := make([]byte, 64)
		n, err := conn.Read(buf)
		if err != nil || !contains(buf[:n], []byte("STARTTLS")) {
			_, _ = conn.Write([]byte("NO\r\n"))

			return
		}

		_, _ = conn.Write([]byte("OK\r\n"))

		// Upgrade our side of the same connection to TLS.
		srv := tls.Server(conn, serverCfg)
		if err := srv.Handshake(); err != nil {
			return
		}

		read := make([]byte, 256)
		n, _ = srv.Read(read)
		if n > 0 && contains(read[:n], []byte(canary)) {
			select {
			case gotCanary <- struct{}{}:
			default:
			}
		}
	})

	_, port := splitHostPort(t, addr)
	c := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, addr),
		RootCAs:  ca.Pool(),
	})

	conn, err := c.DialStartTLS(context.Background(), host, port, true,
		func(_ context.Context, plain net.Conn) error {
			if _, err := plain.Write([]byte("STARTTLS\r\n")); err != nil {
				return err
			}

			buf := make([]byte, 64)
			n, err := plain.Read(buf)
			if err != nil {
				return err
			}
			if !contains(buf[:n], []byte("OK")) {
				return errors.New("server did not accept STARTTLS")
			}

			return nil
		})
	if err != nil {
		t.Fatalf("DialStartTLS: %v", err)
	}

	if _, ok := conn.(*tls.Conn); !ok {
		_ = conn.Close()
		t.Fatalf("conn type = %T, want *tls.Conn", conn)
	}

	if _, err := conn.Write([]byte(canary)); err != nil {
		_ = conn.Close()
		t.Fatalf("write canary over upgraded conn: %v", err)
	}
	_ = conn.Close()

	// Await is the sanctioned watchdog (TESTING.md §11.4); it returns as soon as
	// the server has read the canary over TLS.
	testsupport.Await(t, gotCanary, testsupport.DefaultTimeout)
}

// TestUnknownCA proves a certificate from an unrelated CA is ErrCertificate.
func TestUnknownCA(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"

	serverCA := testca.New(t)
	_, addr := startTLSServer(t, serverCA.ServerConfig(t, host), "")
	_, port := splitHostPort(t, addr)

	c := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, addr),
		RootCAs:  testca.UnrelatedPool(t),
	})

	_, err := c.DialTLS(context.Background(), host, port, true)
	if !errors.Is(err, netguard.ErrCertificate) {
		t.Fatalf("error = %v, want ErrCertificate", err)
	}
	if errors.Is(err, netguard.ErrHandshake) && !errors.Is(err, netguard.ErrCertificate) {
		t.Error("a certificate failure was reported only as a handshake failure")
	}
}

// TestWrongHostName proves a certificate for another name is ErrCertificate.
func TestWrongHostName(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"

	ca := testca.New(t)
	_, addr := startTLSServer(t, ca.ServerConfig(t, "other.example.test"), "")
	_, port := splitHostPort(t, addr)

	c := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, addr),
		RootCAs:  ca.Pool(),
	})

	_, err := c.DialTLS(context.Background(), host, port, true)
	if !errors.Is(err, netguard.ErrCertificate) {
		t.Fatalf("error = %v, want ErrCertificate", err)
	}
}

// TestStartTLSUnsupported proves a callback that reports "no STARTTLS" surfaces
// its own sentinel unchanged, and the server sees no TLS record afterwards.
func TestStartTLSUnsupported(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"

	srv, addr := startPlainServer(t, func(conn net.Conn) {
		_ = conn.SetDeadline(testDeadline())

		buf := make([]byte, 64)
		_, _ = conn.Read(buf)
		_, _ = conn.Write([]byte("NO\r\n"))
	})

	_, port := splitHostPort(t, addr)
	c := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, addr),
		RootCAs:  testca.New(t).Pool(),
	})

	errNoSTARTTLS := errors.New("server does not advertise STARTTLS")

	_, err := c.DialStartTLS(context.Background(), host, port, true,
		func(_ context.Context, plain net.Conn) error {
			if _, err := plain.Write([]byte("STARTTLS\r\n")); err != nil {
				return err
			}

			buf := make([]byte, 64)
			if _, err := plain.Read(buf); err != nil {
				return err
			}

			return errNoSTARTTLS
		})
	if err != errNoSTARTTLS {
		t.Fatalf("error = %v, want the caller's sentinel unchanged", err)
	}

	// Close cleanly so the handler goroutine finishes before goleak.
	srv.Close()
	if got := srv.accepted.Load(); got != 1 {
		t.Errorf("server accepted %d connections, want 1", got)
	}
}

// TestRefusedNeverContactsServer proves an untrusted loopback resolution is
// refused before a byte is written (no connection, no credential canary).
func TestRefusedNeverContactsServer(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"
	const canary = "P2-CANARY-refused"

	ca := testca.New(t)
	srv, addr := startTLSServer(t, ca.ServerConfig(t, host), canary)
	_, port := splitHostPort(t, addr)

	// The port is allowed and the host resolves, but the address is loopback
	// and neither AllowPrivateNetworks nor an allowed_hosts glob exempts it.
	c := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, addr),
		RootCAs:  ca.Pool(),
		Policy:   netguard.Policy{AllowedPorts: []int{port}},
	})

	_, err := c.DialTLS(context.Background(), host, port, false)
	if !errors.Is(err, netguard.ErrRefused) {
		t.Fatalf("error = %v, want ErrRefused", err)
	}

	// Give any (incorrect) dial a chance to be noticed, then assert none was.
	srv.Close()

	if got := srv.accepted.Load(); got != 0 {
		t.Errorf("refused host still opened %d connection(s)", got)
	}
	if srv.gotCanary.Load() {
		t.Error("a credential canary reached the server on the refusal path")
	}
}
