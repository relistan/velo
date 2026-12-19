//go:build integration

package integration

import (
	"bytes"
	"context"
	"crypto/tls"
	"net"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/netguard"
	"velo/internal/testsupport/testca"
)

// memMailboxServer is the go-imap memory server wrapped to satisfy
// imapctest.MailboxServer: it runs the real library over loopback TLS and
// exposes a shared mailbox model (the same one every connection sees) so the
// mailbox contract's rows run against the wire (TESTING.md §5.3).
type memMailboxServer struct {
	client   imapc.Client
	endpoint imapc.Config
	username string
	password string
	caps     imapc.Capabilities
	user     *imapmemserver.User
	// movePath toggles whether the native MOVE extension is offered, so both
	// move paths run off one harness.
	movePath bool
}

// newMemMailboxServer starts a memory IMAP server behind the guard and returns a
// MailboxServer for it. advertised is the server's wire capability set; move is
// whether the native MOVE extension is offered (so the fallback path can be
// exercised by turning it off).
func newMemMailboxServer(t *testing.T, advertised imap.CapSet, move bool) *memMailboxServer {
	t.Helper()

	const host = "imap.example.test"
	const username = "[REDACTED_EMAIL]"
	const password = "canary-password"

	ca := testca.New(t)

	memServer := imapmemserver.New()
	user := imapmemserver.NewUser(username, password)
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

	go func() { _ = server.Serve(tls.NewListener(ln, ca.ServerConfig(t, host))) }()

	t.Cleanup(func() { _ = server.Close() })

	_, port := splitHostPort(t, ln.Addr().String())

	connector := netguard.New(netguard.Config{
		Resolver: resolverFor(t, host, ln.Addr().String()),
		RootCAs:  ca.Pool(),
	})

	return &memMailboxServer{
		client:   imapc.NewFactory(connector),
		endpoint: imapc.Config{Host: host, Port: port, Security: imapc.SecurityTLS, Trusted: true},
		username: username,
		password: password,
		caps:     imapctest.FullCapabilities(),
		user:     user,
		movePath: move,
	}
}

// Endpoint implements imapctest.ContractServer.
func (s *memMailboxServer) Endpoint() imapc.Config { return s.endpoint }

// Credentials implements imapctest.ContractServer.
func (s *memMailboxServer) Credentials() (string, string) { return s.username, s.password }

// Capabilities implements imapctest.ContractServer.
func (s *memMailboxServer) Capabilities() imapc.Capabilities { return s.caps }

// StartTLSAdvertised implements imapctest.ContractServer.
func (s *memMailboxServer) StartTLSAdvertised() bool { return true }

// Factory implements imapctest.ContractServer.
func (s *memMailboxServer) Factory() imapc.Factory { return s.client }

// Opener implements imapctest.MailboxServer.
func (s *memMailboxServer) Opener() imapc.Opener { return s.client }

// SeedFolder implements imapctest.MailboxServer: it creates a mailbox and
// returns its UIDVALIDITY. The memory server ignores CreateOptions.SpecialUse,
// so special-use attributes are not modelled here (a 036 interop row).
func (s *memMailboxServer) SeedFolder(name string, attrs ...string) uint32 {
	if err := s.user.Create(name, nil); err != nil {
		// Re-seeding an existing folder is fine; read its UIDVALIDITY instead.
		_ = attrs
	}

	validity, err := s.selectValidity(name)
	if err != nil {
		return 0
	}

	return validity
}

// DeleteFolder removes a mailbox so a re-seed gets a new UIDVALIDITY.
func (s *memMailboxServer) DeleteFolder(name string) {
	_ = s.user.Delete(name)
}

// Append implements imapctest.MailboxServer: it appends raw to folder and
// returns the new UID via the memory server's own user API, so the message lands
// in the shared model every connection sees.
func (s *memMailboxServer) Append(folder string, raw []byte, flags ...string) imapc.UID {
	var imapFlags []imap.Flag

	for _, f := range flags {
		imapFlags = append(imapFlags, imap.Flag(f))
	}

	data, err := s.user.Append(folder, bytes.NewReader(raw), &imap.AppendOptions{
		Flags: imapFlags,
		Time:  time.Time{},
	})
	if err != nil {
		return 0
	}

	return imapc.UID(data.UID)
}

// SecondClient implements imapctest.MailboxServer: an independent, logged-in
// connection to the same mailbox.
func (s *memMailboxServer) SecondClient() (imapc.Session, error) {
	sess, err := s.client.Open(context.Background(), s.endpoint)
	if err != nil {
		return nil, err
	}

	if err := sess.Login(context.Background(), s.username, s.password); err != nil {
		_ = sess.Close()

		return nil, err
	}

	return sess, nil
}

// ContractCaps implements imapctest.capabilityReporter: the memory server
// proves the plain path and both move paths, but not MODSEQ or special-use
// (plan §3).
func (s *memMailboxServer) ContractCaps() imapctest.ContractCaps {
	return imapctest.ContractCaps{MODSEQ: false, SpecialUse: false, Move: s.movePath}
}

// selectValidity returns a mailbox's UIDVALIDITY via STATUS.
func (s *memMailboxServer) selectValidity(name string) (uint32, error) {
	data, err := s.user.Status(name, &imap.StatusOptions{UIDValidity: true})
	if err != nil {
		return 0, err
	}

	return data.UIDValidity, nil
}

// TestImapMailboxContract runs the mailbox contract against the memory server
// with the native MOVE path (TESTING.md §5.3).
func TestImapMailboxContract(t *testing.T) {
	t.Parallel()

	imapctest.RunMailboxContract(t, func(*testing.T) imapctest.MailboxServer {
		return newMemMailboxServer(t, imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapUIDPlus:   {},
			imap.CapMove:      {},
			imap.CapIdle:      {},
		}, true)
	})
}

// TestImapMailboxContractUIDPLUSFallback runs the mailbox contract against the
// memory server with MOVE off, exercising the COPY+STORE+EXPUNGE fallback
// (plan §3).
func TestImapMailboxContractUIDPLUSFallback(t *testing.T) {
	t.Parallel()

	imapctest.RunMailboxContract(t, func(*testing.T) imapctest.MailboxServer {
		return newMemMailboxServer(t, imap.CapSet{
			imap.CapIMAP4rev1: {},
			imap.CapUIDPlus:   {},
			imap.CapIdle:      {},
		}, false)
	})
}
