//go:build integration

package integration

// This test holds smtpc's fake to the real go-smtp server over a socket
// (TESTING §2.2, §5.3): the same submission contract that drives FakeSMTP runs
// against an in-process go-smtp server behind the network guard, both over
// implicit TLS and over STARTTLS with a per-test certificate authority. It also
// proves a STARTTLS server that does not advertise the upgrade is refused before
// any credential is written (P2).

import (
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net"
	"sync"
	"testing"

	"github.com/emersion/go-sasl"
	gosmtp "github.com/emersion/go-smtp"

	"velo/internal/netguard"
	"velo/internal/smtpc"
	"velo/internal/smtpc/smtpctest"
	"velo/internal/testsupport"
	"velo/internal/testsupport/testca"
)

// sinkBackend is a go-smtp backend that records accepted messages and enforces
// the credentials and SIZE limit the contract expects.
type sinkBackend struct {
	username string
	password string

	mu      sync.Mutex
	sent    [][]byte
	refAuth bool
}

// NewSession implements gosmtp.Backend.
func (b *sinkBackend) NewSession(*gosmtp.Conn) (gosmtp.Session, error) {
	return &sinkSession{backend: b}, nil
}

// setPassword replaces the password the sink accepts, so a test can prove a
// distinct sending secret is the one used (review B1).
func (b *sinkBackend) setPassword(password string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.password = password
}

// setUsername replaces the login the sink accepts, so a test can prove a split
// account's distinct sending login is the one used.
func (b *sinkBackend) setUsername(username string) {
	b.mu.Lock()
	defer b.mu.Unlock()

	b.username = username
}

// Accepted returns the recorded message bodies.
func (b *sinkBackend) Accepted() [][]byte {
	b.mu.Lock()
	defer b.mu.Unlock()

	return append([][]byte(nil), b.sent...)
}

// sinkSession is one go-smtp connection.
type sinkSession struct {
	backend *sinkBackend
	authed  bool
}

// AuthMechanisms implements gosmtp.AuthSession.
func (s *sinkSession) AuthMechanisms() []string { return []string{"PLAIN", "LOGIN"} }

// Auth implements gosmtp.AuthSession.
func (s *sinkSession) Auth(string) (sasl.Server, error) {
	return sasl.NewPlainServer(func(_, username, password string) error {
		s.backend.mu.Lock()
		wantUser, wantPass := s.backend.username, s.backend.password
		s.backend.mu.Unlock()

		if username != wantUser || password != wantPass {
			return errors.New("invalid credentials")
		}

		s.authed = true

		return nil
	}), nil
}

// Mail implements gosmtp.Session.
func (s *sinkSession) Mail(string, *gosmtp.MailOptions) error {
	if !s.authed && s.backend.refAuth {
		return gosmtp.ErrAuthRequired
	}

	return nil
}

// Rcpt implements gosmtp.Session.
func (s *sinkSession) Rcpt(string, *gosmtp.RcptOptions) error { return nil }

// Data implements gosmtp.Session.
func (s *sinkSession) Data(r io.Reader) error {
	raw, err := io.ReadAll(r)
	if err != nil {
		return err
	}

	s.backend.mu.Lock()
	s.backend.sent = append(s.backend.sent, raw)
	s.backend.mu.Unlock()

	return nil
}

// Reset implements gosmtp.Session.
func (s *sinkSession) Reset() {}

// Logout implements gosmtp.Session.
func (s *sinkSession) Logout() error { return nil }

// wireSMTP is a go-smtp server on a loopback listener, wrapped to satisfy
// smtpctest.ContractServer.
type wireSMTP struct {
	dialer   smtpc.Dialer
	cfg      smtpc.Config
	username string
	password string
	backend  *sinkBackend
}

// Config implements smtpctest.ContractServer.
func (s *wireSMTP) Config() smtpc.Config { return s.cfg }

// Credentials implements smtpctest.ContractServer.
func (s *wireSMTP) Credentials() (string, string) { return s.username, s.password }

// MaxSizeLimit implements smtpctest.ContractServer.
// MaxSizeLimit implements smtpctest.ContractServer. The in-process go-smtp sink
// advertises no SIZE limit, so the contract's SIZE row is skipped; it is proved by
// the fake's own test and the smtpc unit tests.
func (s *wireSMTP) MaxSizeLimit() int64 { return 0 }

// Dialer implements smtpctest.ContractServer.
func (s *wireSMTP) Dialer() smtpc.Dialer { return s.dialer }

// Accepted implements smtpctest.ContractServer.
func (s *wireSMTP) Accepted() [][]byte { return s.backend.Accepted() }

// serveSMTP serves ln until the test ends. go-smtp's Close misses a listener
// that Serve has not registered yet, so cleanup also closes ln itself and waits
// for the accept loop to return.
func serveSMTP(t *testing.T, server *gosmtp.Server, ln net.Listener) {
	t.Helper()

	served := make(chan struct{})

	go func() {
		defer close(served)

		_ = server.Serve(ln)
	}()

	t.Cleanup(func() {
		_ = server.Close()
		_ = ln.Close()
		testsupport.Await(t, served, testsupport.DefaultTimeout)
	})
}

// newWireSMTP starts a go-smtp server behind the guard and returns it.
func newWireSMTP(t *testing.T, security smtpc.Security, advertiseSTARTTLS bool) *wireSMTP {
	t.Helper()

	const (
		host     = "smtp.example.test"
		username = "ann@example.test"
		password = "canary-password"
	)

	ca := testca.New(t)

	backend := &sinkBackend{username: username, password: password}

	server := gosmtp.NewServer(backend)
	server.Domain = host

	if security == smtpc.SecurityTLS {
		server.TLSConfig = ca.ServerConfig(t, host)
	} else if advertiseSTARTTLS {
		server.TLSConfig = ca.ServerConfig(t, host)
	}

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	serveLn := net.Listener(ln)
	if security == smtpc.SecurityTLS {
		serveLn = tls.NewListener(ln, ca.ServerConfig(t, host))
	}

	serveSMTP(t, server, serveLn)

	_, port := splitHostPort(t, ln.Addr().String())

	connector := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, ln.Addr().String()),
		RootCAs:  ca.Pool(),
	})

	return &wireSMTP{
		dialer:   smtpc.NewDialer(connector),
		cfg:      smtpc.Config{Host: host, Port: port, Security: security, Trusted: true},
		username: username,
		password: password,
		backend:  backend,
	}
}

// TestSMTPContractIntegration runs the shared submission contract against the real
// go-smtp server over loopback TLS (TESTING §5.3).
func TestSMTPContractIntegration(t *testing.T) {
	t.Parallel()

	smtpctest.RunContract(t, func(*testing.T) smtpctest.ContractServer {
		return newWireSMTP(t, smtpc.SecurityTLS, false)
	})
}

// TestSMTPSTARTTLSContract runs the same contract over a STARTTLS upgrade with the
// test CA (TESTING §5.3).
func TestSMTPSTARTTLSContract(t *testing.T) {
	t.Parallel()

	smtpctest.RunContract(t, func(*testing.T) smtpctest.ContractServer {
		return newWireSMTP(t, smtpc.SecurityStartTLS, true)
	})
}

// TestSMTPNoAuthBeforeSTARTTLS proves a STARTTLS-required endpoint whose server
// does not advertise the upgrade fails with ErrNoSTARTTLS and writes no
// authentication command (P2, SPEC §6.1).
func TestSMTPNoAuthBeforeSTARTTLS(t *testing.T) {
	t.Parallel()

	const host = "smtp.example.test"

	ca := testca.New(t)

	backend := &sinkBackend{username: "ann@example.test", password: "canary-password"}

	server := gosmtp.NewServer(backend)
	server.Domain = host
	// No TLSConfig: the server does not advertise STARTTLS.

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	rec := newRecordingListener(ln)

	serveSMTP(t, server, rec)

	_, port := splitHostPort(t, ln.Addr().String())

	connector := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, ln.Addr().String()),
		RootCAs:  ca.Pool(),
	})

	sess, err := smtpc.NewDialer(connector).Open(context.Background(),
		smtpc.Config{Host: host, Port: port, Security: smtpc.SecurityStartTLS, Trusted: true})
	if sess != nil {
		_ = sess.Close()
	}

	if !errors.Is(err, smtpc.ErrNoSTARTTLS) {
		t.Fatalf("Open(STARTTLS, not advertised) = %v, want ErrNoSTARTTLS", err)
	}

	if written := rec.Written(); bytes.Contains(bytes.ToUpper(written), []byte("AUTH")) {
		t.Fatalf("client wrote AUTH on a plaintext connection: %q", written)
	}
}
