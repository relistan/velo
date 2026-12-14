package netguard

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"sync"
	"testing"
	"time"

	"velo/internal/netguard/netguardtest"
	"velo/internal/testsupport/testca"
)

// stubConn is a net.Conn that counts reads, writes and closes. A TLS handshake
// would read and write, so an ordering test can prove none happened.
type stubConn struct {
	mu     sync.Mutex
	reads  int
	writes int
	closes int
}

func (c *stubConn) Read([]byte) (int, error) {
	c.mu.Lock()
	c.reads++
	c.mu.Unlock()

	return 0, errors.New("stub: read")
}

func (c *stubConn) Write(b []byte) (int, error) {
	c.mu.Lock()
	c.writes++
	c.mu.Unlock()

	return len(b), nil
}

func (c *stubConn) Close() error {
	c.mu.Lock()
	c.closes++
	c.mu.Unlock()

	return nil
}

func (c *stubConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *stubConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *stubConn) SetDeadline(time.Time) error      { return nil }
func (c *stubConn) SetReadDeadline(time.Time) error  { return nil }
func (c *stubConn) SetWriteDeadline(time.Time) error { return nil }

// scriptedConn answers every read with the same canned bytes (once, then EOF)
// and discards writes, so a handshake against it never blocks on a synchronous
// pipe peer. It is how a plaintext-peer (TLS at the wrong port) failure is
// driven deterministically.
type scriptedConn struct {
	read []byte
	sent bool
}

func (c *scriptedConn) Read(p []byte) (int, error) {
	if c.sent || len(c.read) == 0 {
		return 0, errors.New("scripted: eof")
	}

	c.sent = true

	n := copy(p, c.read)

	return n, nil
}

func (c *scriptedConn) Write(p []byte) (int, error) { return len(p), nil }

func (c *scriptedConn) Close() error                     { return nil }
func (c *scriptedConn) LocalAddr() net.Addr              { return &net.TCPAddr{} }
func (c *scriptedConn) RemoteAddr() net.Addr             { return &net.TCPAddr{} }
func (c *scriptedConn) SetDeadline(time.Time) error      { return nil }
func (c *scriptedConn) SetReadDeadline(time.Time) error  { return nil }
func (c *scriptedConn) SetWriteDeadline(time.Time) error { return nil }

// tlsServerDialer builds a FakeDialer that services each dial with an in-memory
// net.Pipe and a real TLS server using srvCfg. Nothing touches the network; the
// pipe is a pair of in-process buffers.
func tlsServerDialer(t *testing.T, srvCfg *tls.Config) *netguardtest.FakeDialer {
	t.Helper()

	var wg sync.WaitGroup
	t.Cleanup(wg.Wait)

	return netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		client, server := net.Pipe()

		wg.Add(1)

		go func() {
			defer wg.Done()

			srv := tls.Server(server, srvCfg)
			if err := srv.Handshake(); err != nil {
				_ = srv.Close()

				return
			}
			// Drain until the client closes, then release the goroutine.
			buf := make([]byte, 256)
			for {
				if _, err := srv.Read(buf); err != nil {
					break
				}
			}
			_ = srv.Close()
		}()

		return client, nil
	})
}

// TestDialStartTLSOrdering proves the STARTTLS callback sees the plaintext
// connection, that its error is returned unchanged with the connection closed
// and no handshake attempted, and that a nil start yields a *tls.Conn.
func TestDialStartTLSOrdering(t *testing.T) {
	t.Parallel()

	t.Run("start error closes the conn with no handshake", func(t *testing.T) {
		t.Parallel()

		conn := &stubConn{}
		dialer := netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
			return conn, nil
		})
		resolver := netguardtest.NewFakeResolver().Set("imap.example.test", netip.MustParseAddr("93.184.216.34"))
		c := New(Config{Resolver: resolver, Dialer: dialer, Policy: Policy{AllowedPorts: []int{143}}})

		wantErr := errors.New("server does not support STARTTLS")
		startCalled := false

		_, err := c.DialStartTLS(context.Background(), "imap.example.test", 143, false,
			func(_ context.Context, plain net.Conn) error {
				startCalled = true
				if plain != conn {
					t.Error("start did not receive the dialed connection")
				}

				return wantErr
			})
		if !startCalled {
			t.Fatal("start callback was not called")
		}
		// The callback's error must survive unchanged, not be re-classified.
		if err != wantErr {
			t.Errorf("error = %v, want the callback's error unchanged", err)
		}

		conn.mu.Lock()
		reads, writes, closes := conn.reads, conn.writes, conn.closes
		conn.mu.Unlock()

		if writes != 0 {
			t.Errorf("wrote %d times after start failed; no handshake may follow", writes)
		}
		if reads != 0 {
			t.Errorf("read %d times after start failed; no handshake may follow", reads)
		}
		if closes != 1 {
			t.Errorf("conn closed %d times, want 1", closes)
		}
	})

	t.Run("nil start yields a *tls.Conn", func(t *testing.T) {
		t.Parallel()

		ca := testca.New(t)
		dialer := tlsServerDialer(t, ca.ServerConfig(t, "imap.example.test"))
		resolver := netguardtest.NewFakeResolver().Set("imap.example.test", netip.MustParseAddr("127.0.0.1"))
		c := New(Config{Resolver: resolver, Dialer: dialer, RootCAs: ca.Pool()})

		// trusted: the loopback test address must not trip the guard.
		conn, err := c.DialStartTLS(context.Background(), "imap.example.test", 143, true, nil)
		if err != nil {
			t.Fatalf("DialStartTLS: %v", err)
		}
		defer func() { _ = conn.Close() }()

		if _, ok := conn.(*tls.Conn); !ok {
			t.Errorf("conn type = %T, want *tls.Conn", conn)
		}
	})
}

// TestDialTLSClassification proves a verified handshake succeeds, an unknown CA
// and a wrong host name are ErrCertificate, and a plaintext peer (TLS at the
// wrong port) is ErrHandshake, never a certificate problem.
func TestDialTLSClassification(t *testing.T) {
	t.Parallel()

	const host = "imap.example.test"

	t.Run("verified handshake succeeds", func(t *testing.T) {
		t.Parallel()

		ca := testca.New(t)
		dialer := tlsServerDialer(t, ca.ServerConfig(t, host))
		resolver := netguardtest.NewFakeResolver().Set(host, netip.MustParseAddr("127.0.0.1"))
		c := New(Config{Resolver: resolver, Dialer: dialer, RootCAs: ca.Pool()})

		conn, err := c.DialTLS(context.Background(), host, 993, true)
		if err != nil {
			t.Fatalf("DialTLS: %v", err)
		}
		defer func() { _ = conn.Close() }()

		state := conn.(*tls.Conn).ConnectionState()
		if len(state.PeerCertificates) == 0 {
			t.Error("handshake produced no peer certificate")
		}
	})

	t.Run("unknown CA is ErrCertificate", func(t *testing.T) {
		t.Parallel()

		ca := testca.New(t)
		dialer := tlsServerDialer(t, ca.ServerConfig(t, host))
		resolver := netguardtest.NewFakeResolver().Set(host, netip.MustParseAddr("127.0.0.1"))
		c := New(Config{Resolver: resolver, Dialer: dialer, RootCAs: testca.UnrelatedPool(t)})

		_, err := c.DialTLS(context.Background(), host, 993, true)
		if !errors.Is(err, ErrCertificate) {
			t.Fatalf("error = %v, want ErrCertificate", err)
		}
	})

	t.Run("wrong host name is ErrCertificate", func(t *testing.T) {
		t.Parallel()

		ca := testca.New(t)
		dialer := tlsServerDialer(t, ca.ServerConfig(t, "other.example.test"))
		resolver := netguardtest.NewFakeResolver().Set(host, netip.MustParseAddr("127.0.0.1"))
		c := New(Config{Resolver: resolver, Dialer: dialer, RootCAs: ca.Pool()})

		_, err := c.DialTLS(context.Background(), host, 993, true)
		if !errors.Is(err, ErrCertificate) {
			t.Fatalf("error = %v, want ErrCertificate", err)
		}
	})

	t.Run("plaintext peer is ErrHandshake not ErrCertificate", func(t *testing.T) {
		t.Parallel()

		// A scripted conn answers the TLS ClientHello with plaintext HTTP, the
		// classic TLS-at-a-plaintext-port mistake. Writes are discarded, so the
		// handshake never blocks on a synchronous peer.
		dialer := netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
			return &scriptedConn{read: []byte("HTTP/1.1 400 Bad Request\r\n\r\n")}, nil
		})
		resolver := netguardtest.NewFakeResolver().Set(host, netip.MustParseAddr("127.0.0.1"))
		c := New(Config{Resolver: resolver, Dialer: dialer, RootCAs: testca.New(t).Pool()})

		_, err := c.DialTLS(context.Background(), host, 993, true)
		if !errors.Is(err, ErrHandshake) {
			t.Fatalf("error = %v, want ErrHandshake", err)
		}
		if errors.Is(err, ErrCertificate) {
			t.Error("a plaintext peer was reported as a certificate problem")
		}
	})
}

// TestDialFetchAddressRules proves the image-proxy dial applies only the guard's
// address rules: a private or mixed answer is refused even with
// AllowPrivateNetworks and AllowedHosts set, and a global answer is dialed by
// address (017, plan §2.3, §5).
func TestDialFetchAddressRules(t *testing.T) {
	t.Parallel()

	policy := Policy{
		AllowedHosts:         []string{"*"},
		AllowedPorts:         []int{80, 443},
		AllowPrivateNetworks: true,
	}

	t.Run("private answer refused", func(t *testing.T) {
		t.Parallel()

		resolver := netguardtest.NewFakeResolver().Set("img.example.test", netip.MustParseAddr("10.0.0.1"))
		dialer := netguardtest.NewFakeDialer()
		c := New(Config{Resolver: resolver, Dialer: dialer, Policy: policy})

		if _, err := c.DialFetchPlain(context.Background(), "img.example.test", 80); !errors.Is(err, ErrRefused) {
			t.Fatalf("DialFetchPlain(private) = %v, want ErrRefused", err)
		}

		if len(dialer.Dialed()) != 0 {
			t.Errorf("dialed %v, want no dial", dialer.Dialed())
		}
	})

	t.Run("mixed answer refused", func(t *testing.T) {
		t.Parallel()

		resolver := netguardtest.NewFakeResolver().Set("img.example.test",
			netip.MustParseAddr("93.184.216.34"), netip.MustParseAddr("192.168.1.1"))
		dialer := netguardtest.NewFakeDialer()
		c := New(Config{Resolver: resolver, Dialer: dialer, Policy: policy})

		if _, err := c.DialFetchPlain(context.Background(), "img.example.test", 80); !errors.Is(err, ErrRefused) {
			t.Fatalf("DialFetchPlain(mixed) = %v, want ErrRefused", err)
		}
	})

	t.Run("global answer dialed by address", func(t *testing.T) {
		t.Parallel()

		resolver := netguardtest.NewFakeResolver().Set("img.example.test", netip.MustParseAddr("93.184.216.34"))
		dialer := netguardtest.NewFakeDialer()
		c := New(Config{Resolver: resolver, Dialer: dialer, Policy: policy})

		if _, err := c.DialFetchPlain(context.Background(), "img.example.test", 80); err != nil {
			t.Fatalf("DialFetchPlain(global) = %v", err)
		}

		if got := dialer.Dialed(); len(got) != 1 || got[0] != "93.184.216.34:80" {
			t.Errorf("dialed %v, want 93.184.216.34:80", got)
		}
	})
}
