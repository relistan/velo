// Package imapctest holds the mail-server fake that stands in for the IMAP
// boundary in unit tests (TESTING.md §5.1, §5.2). It implements imapc's Factory,
// Conn, Opener and Session interfaces, not go-imap's, so it replaces the whole
// boundary (dialing, TLS, STARTTLS, greeting, login and mailbox commands) and a
// test never touches a socket.
//
// The same behavioural contract (RunContract for auth, RunMailboxContract for
// mailboxes) that drives this fake in the unit tier also runs against the
// go-imap memory server in test/integration/, which is what keeps the fake
// honest (TESTING.md §5.3).
package imapctest

import (
	"context"
	"crypto/subtle"
	"errors"
	"strings"
	"sync"
	"time"

	"velo/internal/imapc"
)

// scriptedError is a one-shot injected command failure: kind selects whether it
// is a server NO/BAD that maps to ErrServerRefused, or a transport/context
// error passed through unchanged, or a mid-command disconnect.
type scriptedError struct {
	kind error
}

// FakeMailServer is a scripted IMAP server: a user/password table, a capability
// set, an optional STARTTLS story, scripted auth refusal, a blocking login hook,
// a shared in-memory mailbox and a command log. It is safe for concurrent use
// and implements imapc.Factory, imapc.Opener and ContractServer.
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

	// scripted holds injected command failures, consumed in order per command.
	scripted []scriptedError

	// refuseVerbs are command verbs ("CREATE", "APPEND", ...) the server refuses
	// every time, not once: a standing refusal, such as a read-only account that
	// cannot CREATE or APPEND. lastCommand is the most recent command recorded, so
	// takeScripted can tell which verb it is answering; a test that sets a standing
	// refusal drives one connection at a time.
	refuseVerbs map[string]bool
	lastCommand string

	// host and port are the endpoint the fake reports and dials with.
	host string
	port int

	commands []string

	// store is the shared mailbox all connections see.
	store *fakeStore
}

// NewFakeMailServer returns an empty fake: no credentials, empty capabilities,
// no STARTTLS, no scripting, and an empty mailbox store.
func NewFakeMailServer() *FakeMailServer {
	return &FakeMailServer{host: "imap.example.test", port: 993, store: newFakeStore()}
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

// ScriptServerRefused makes the next mailbox command fail with a server NO that
// maps to imapc.ErrServerRefused.
func (f *FakeMailServer) ScriptServerRefused() *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.scripted = append(f.scripted, scriptedError{kind: errServerRefused})

	return f
}

// ScriptDisconnect makes the next mailbox command fail with a transport error
// (a mid-command disconnect), passed through unchanged.
func (f *FakeMailServer) ScriptDisconnect() *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.scripted = append(f.scripted, scriptedError{kind: errors.New("imapctest: scripted disconnect")})

	return f
}

// RefuseCommand makes every later command whose verb is verb (the first word the
// command log records: "CREATE", "APPEND", "SELECT", "LIST", ...) fail with a
// server NO that maps to imapc.ErrServerRefused, until it is called again with
// refuse false. Unlike ScriptServerRefused it targets a command, not the next
// one, so a test can model a read-only account that refuses CREATE and APPEND
// while LIST still works.
func (f *FakeMailServer) RefuseCommand(verb string, refuse bool) *FakeMailServer {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.refuseVerbs == nil {
		f.refuseVerbs = make(map[string]bool)
	}

	f.refuseVerbs[verb] = refuse

	return f
}

// SetDelimiter sets the hierarchy delimiter later-created folders report from
// LIST (the default is '/'), so a test can model a server such as Dovecot with an
// "INBOX." namespace prefix.
func (f *FakeMailServer) SetDelimiter(delim rune) *FakeMailServer {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()

	f.store.delim = delim

	return f
}

// errServerRefused is a sentinel the fake maps to imapc.ErrServerRefused.
var errServerRefused = errors.New("imapctest: scripted NO")

// takeScripted consumes one scripted failure for a command, if any.
func (f *FakeMailServer) takeScripted() error {
	f.mu.Lock()
	defer f.mu.Unlock()

	verb, _, _ := strings.Cut(f.lastCommand, " ")
	if f.refuseVerbs[verb] {
		return imapc.ErrServerRefused
	}

	if len(f.scripted) == 0 {
		return nil
	}

	next := f.scripted[0]
	f.scripted = f.scripted[1:]

	if errors.Is(next.kind, errServerRefused) {
		return imapc.ErrServerRefused
	}

	return next.kind
}

// OmitCopyUID makes MOVE/COPY report no destination UIDs, the server that
// omits COPYUID (021, SPEC §8.5). A test uses it to drive the undo fallback.
func (f *FakeMailServer) OmitCopyUID(omit bool) *FakeMailServer {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()

	f.store.omitCopyUID = omit

	return f
}

// RefuseKeywords drops \* from SELECT PERMANENTFLAGS, so the server rejects
// keyword storage (021, SPEC §8.4).
func (f *FakeMailServer) RefuseKeywords(refuse bool) *FakeMailServer {
	f.store.mu.Lock()
	defer f.store.mu.Unlock()

	f.store.noKeywords = refuse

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

	// The connection is a Session, as the real client's is: a sign-in that dials
	// through the Factory can keep using it for mailbox commands once logged in.
	return newFakeSession(&fakeConn{server: f, closed: make(chan struct{})}), nil
}

// Open implements imapc.Opener: it returns an unauthenticated Session over the
// shared mailbox. Login happens through the embedded Conn.
func (f *FakeMailServer) Open(_ context.Context, cfg imapc.Config) (imapc.Session, error) {
	f.record("DIAL " + string(cfg.Security))

	f.mu.Lock()
	defer f.mu.Unlock()

	if cfg.Security == imapc.SecurityStartTLS && !f.startTLS {
		return nil, imapc.ErrNoSTARTTLS
	}

	c := &fakeConn{server: f, closed: make(chan struct{})}

	return newFakeSession(c), nil
}

// SecondClient implements MailboxServer: an independent, already-logged-in
// connection to the same mailbox, so a test can drive IDLE on one connection
// while a second appends or flags (the P1 second-client view).
func (f *FakeMailServer) SecondClient() (imapc.Session, error) {
	sess, err := f.Open(context.Background(), f.Endpoint())
	if err != nil {
		return nil, err
	}

	user, pass := f.Credentials()
	if err := sess.Login(context.Background(), user, pass); err != nil {
		_ = sess.Close()

		return nil, err
	}

	return sess, nil
}

// SeedFolder implements MailboxServer: it creates a folder with attributes and
// returns its UIDVALIDITY.
func (f *FakeMailServer) SeedFolder(name string, attrs ...string) uint32 {
	return f.store.seedFolder(name, attrs)
}

// DeleteFolder removes a folder so a later SeedFolder gets a new UIDVALIDITY.
func (f *FakeMailServer) DeleteFolder(name string) {
	f.store.deleteFolder(name)
}

// Append implements MailboxServer: it stores raw in folder with flags and
// returns the new UID.
func (f *FakeMailServer) Append(folder string, raw []byte, flags ...string) imapc.UID {
	uid, _, _ := f.store.appendMessage(folder, raw, flags, time.Time{})

	return uid
}

// Opener implements MailboxServer: the fake is its own Opener.
func (f *FakeMailServer) Opener() imapc.Opener { return f }

// Endpoint implements ContractServer: the config the contract dials.
func (f *FakeMailServer) Endpoint() imapc.Config {
	f.mu.Lock()
	defer f.mu.Unlock()

	return imapc.Config{Host: f.host, Port: f.port, Security: imapc.SecurityTLS}
}

// Factory implements ContractServer: the fake is its own factory.
func (f *FakeMailServer) Factory() imapc.Factory { return f }

// ContractCaps implements capabilityReporter: the fake can prove MODSEQ and
// special-use rows, and supports native MOVE when its caps advertise it.
func (f *FakeMailServer) ContractCaps() ContractCaps {
	caps := f.Capabilities()

	return ContractCaps{MODSEQ: true, SpecialUse: true, Move: caps.Move}
}

func (f *FakeMailServer) record(cmd string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.commands = append(f.commands, cmd)
	f.lastCommand = cmd
}

// fakeConn is one connection the fake handed out. It carries the login state the
// auth suite drives; the mailbox operations live on fakeSession, which embeds
// it.
type fakeConn struct {
	server  *FakeMailServer
	closed  chan struct{}
	once    sync.Once
	logged  bool
	account string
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

	c.logged = true
	c.account = username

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
