// Package imapctest holds the mail-server fake that stands in for the IMAP
// boundary in unit tests (TESTING.md §5.1, §5.2). It implements imapc's Factory
// and Conn interfaces, not go-imap's, so it replaces the whole boundary (dialing,
// TLS, STARTTLS, greeting and login) and a test never touches a socket.
//
// The same behavioural contract (RunContract) that drives this fake in the unit
// tier also runs against the go-imap memory server in test/integration/, which
// is what keeps the fake honest (TESTING.md §5.3). 008 grows this fake with
// folders, UIDs, flags and command scripting as the sync engine needs them.
package imapctest

import (
	"context"
	"crypto/subtle"
	"errors"
	"sync"

	"velo/internal/imapc"
)

// FakeMailServer is a scripted IMAP server: a user/password table, a capability
// set, an optional STARTTLS story, scripted auth refusal, a blocking login hook
// and a command log. It is safe for concurrent use and implements
// imapc.Factory.
type FakeMailServer struct {
	mu sync.Mutex

	username string
	password string

	caps imapc.Capabilities

	// startTLS is whether a STARTTLS dial succeeds; when false a STARTTLS dial
	// returns imapc.ErrNoSTARTTLS without recording an auth command
	// (SPEC.md §6.1, plan §3).
	startTLS bool

	// refuseAuth makes every Login fail with imapc.ErrAuthFailed even for the
	// right password (a scripted server-side refusal).
	refuseAuth bool

	// blockLogin makes Login wait until the connection is closed, the timeout
	// test's deterministic wedge (never a sleep).
	blockLogin bool

	// loginStarted, when non-nil, is called as Login begins, so a test can
	// synchronise on the attempt reaching the server without polling.
	loginStarted func()

	// host and port are the endpoint the fake reports and dials with.
	host string
	port int

	commands []string
}

// NewFakeMailServer returns an empty fake: no credentials, empty capabilities,
// no STARTTLS, no scripting.
func NewFakeMailServer() *FakeMailServer {
	return &FakeMailServer{host: "imap.example.test", port: 993}
}

// SetCredentials scripts the accepted username and password.
func (f *FakeMailServer) SetCredentials(username, password string) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.username = username
	f.password = password

	return f
}

// SetCapabilities sets the capability set the fake reports after login.
func (f *FakeMailServer) SetCapabilities(caps imapc.Capabilities) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.caps = caps

	return f
}

// SetEndpoint sets the host and port the fake dials with.
func (f *FakeMailServer) SetEndpoint(host string, port int) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.host = host
	f.port = port

	return f
}

// SetStartTLS selects whether a STARTTLS dial succeeds.
func (f *FakeMailServer) SetStartTLS(advertised bool) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.startTLS = advertised

	return f
}

// SetRefuseAuth makes every Login fail regardless of credentials.
func (f *FakeMailServer) SetRefuseAuth(refuse bool) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.refuseAuth = refuse

	return f
}

// SetLoginStarted installs a callback fired as each Login begins, so a test can
// synchronise on the attempt reaching the server (never a sleep).
func (f *FakeMailServer) SetLoginStarted(fn func()) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.loginStarted = fn

	return f
}

// SetBlockLogin makes Login block until the connection is closed. It is how the
// sign-in timeout is driven deterministically.
func (f *FakeMailServer) SetBlockLogin(block bool) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.blockLogin = block

	return f
}

// Commands returns a copy of the recorded command log ("DIAL <security>",
// "LOGIN <username>", "CLOSE"), in order.
func (f *FakeMailServer) Commands() []string {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]string(nil), f.commands...)
}

// ResetCommands clears the command log.
func (f *FakeMailServer) ResetCommands() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.commands = nil
}

// Credentials implements ContractServer: the accepted username and password.
func (f *FakeMailServer) Credentials() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.username, f.password
}

// Capabilities implements ContractServer: the advertised capability set.
func (f *FakeMailServer) Capabilities() imapc.Capabilities {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.caps
}

// StartTLSAdvertised implements ContractServer.
func (f *FakeMailServer) StartTLSAdvertised() bool {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.startTLS
}

// Dial implements ContractServer and imapc.Factory.
func (f *FakeMailServer) Dial(_ context.Context, cfg imapc.Config) (imapc.Conn, error) {
	f.record("DIAL " + string(cfg.Security))

	f.mu.Lock()
	defer f.mu.Unlock()

	if cfg.Security == imapc.SecurityStartTLS && !f.startTLS {
		return nil, imapc.ErrNoSTARTTLS
	}

	return &fakeConn{server: f, closed: make(chan struct{})}, nil
}

// Endpoint implements ContractServer: the config the contract dials.
func (f *FakeMailServer) Endpoint() imapc.Config {
	f.mu.Lock()
	defer f.mu.Unlock()

	return imapc.Config{Host: f.host, Port: f.port, Security: imapc.SecurityTLS}
}

// Factory implements ContractServer: the fake is its own factory.
func (f *FakeMailServer) Factory() imapc.Factory { return f }

func (f *FakeMailServer) record(cmd string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.commands = append(f.commands, cmd)
}

// fakeConn is one connection the fake handed out.
type fakeConn struct {
	server *FakeMailServer
	closed chan struct{}
	once   sync.Once
}

// Login checks the scripted credentials. When the blocking hook is set it waits
// for Close, so the caller's timeout path is what releases it (plan §3).
func (c *fakeConn) Login(ctx context.Context, username, password string) error {
	c.server.record("LOGIN " + username)

	c.server.mu.Lock()
	block := c.server.blockLogin
	refuse := c.server.refuseAuth
	started := c.server.loginStarted
	want := c.server.password
	known := username == c.server.username
	c.server.mu.Unlock()

	if started != nil {
		started()
	}

	if block {
		select {
		case <-c.closed:
			return errors.New("imapctest: connection closed during login")
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	if refuse || !known || subtle.ConstantTimeCompare([]byte(want), []byte(password)) != 1 {
		return imapc.ErrAuthFailed
	}

	return nil
}

// Capabilities returns the scripted capability set.
func (c *fakeConn) Capabilities() imapc.Capabilities {
	return c.server.Capabilities()
}

// Close releases a blocked Login and records the close. It is idempotent.
func (c *fakeConn) Close() error {
	c.server.record("CLOSE")
	c.once.Do(func() { close(c.closed) })

	return nil
}
