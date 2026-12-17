//go:build interop

// Package interop runs Velo's shared contract suites against Dovecot (full and
// minimal profiles) and an SMTP sink (TESTING §2.3, SPEC §19). The containers
// are started by `make test-interop`; this package discovers their endpoints
// from INTEROP_* environment variables and skips cleanly when they are absent,
// so a bare `go test -tags interop` never dials a dead port.
package interop

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"fmt"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"runtime"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2/imapclient"
	"go.uber.org/goleak"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/netguard"
	"velo/internal/smtpc"
)

func TestMain(m *testing.M) {
	goleak.VerifyTestMain(m)
}

// profile is one Dovecot deployment: its DNS name and the loopback ports for
// implicit TLS and STARTTLS.
type profile struct {
	name         string
	host         string
	imapsPort    int
	startTLSPort int
	full         bool // full capabilities vs the minimal UIDPLUS-only profile
}

const (
	password = "canary-password"
	domain   = "interop.test"
)

// repoRoot locates the repository root from this file, so the default CA path
// resolves regardless of the test's working directory.
func repoRoot(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate interop test file")
	}

	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// enabled reports whether the containers are expected to be up. `make
// test-interop` sets INTEROP=1; any other invocation skips.
func enabled() bool { return os.Getenv("INTEROP") == "1" } //nolint:forbidigo // reads the harness endpoint config

// envInt reads an integer setting with a default.
func envInt(key string, def int) int {
	if v := os.Getenv(key); v != "" { //nolint:forbidigo // reads the harness endpoint config
		var n int
		if _, err := fmt.Sscanf(v, "%d", &n); err == nil {
			return n
		}
	}

	return def
}

// fullProfile and minimalProfile read the endpoint settings.
func fullProfile() profile {
	return profile{
		name:         "full",
		host:         "imap.full.test",
		imapsPort:    envInt("INTEROP_FULL_IMAPS", 1993),
		startTLSPort: envInt("INTEROP_FULL_STARTTLS", 1143),
		full:         true,
	}
}

func minimalProfile() profile {
	return profile{
		name:         "minimal",
		host:         "imap.minimal.test",
		imapsPort:    envInt("INTEROP_MIN_IMAPS", 2993),
		startTLSPort: envInt("INTEROP_MIN_STARTTLS", 2143),
		full:         false,
	}
}

// caPool loads the harness CA the containers present.
func caPool(t *testing.T) *x509.CertPool {
	t.Helper()

	path := os.Getenv("INTEROP_CA_FILE") //nolint:forbidigo // reads the harness endpoint config
	if path == "" {
		path = filepath.Join(repoRoot(t), "deploy", ".certs", "ca.pem")
	}

	pemBytes, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("read interop CA %s: %v (run make test-interop)", path, err)
	}

	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(pemBytes) {
		t.Fatalf("interop CA %s holds no certificate", path)
	}

	return pool
}

// loopbackResolver maps every profile host to 127.0.0.1, so the guard vets a
// concrete address and dials it; the certificate still carries the DNS name.
type loopbackResolver struct{}

func (loopbackResolver) LookupNetIP(context.Context, string, string) ([]netip.Addr, error) {
	return []netip.Addr{netip.MustParseAddr("127.0.0.1")}, nil
}

// connector builds a network-guard connector that trusts the harness CA and
// resolves the container names to loopback.
func connector(t *testing.T) *netguard.Connector {
	t.Helper()

	return netguard.New(netguard.Config{
		Resolver: loopbackResolver{},
		Dialer:   &net.Dialer{},
		RootCAs:  caPool(t),
	})
}

// accountSession is the known Dovecot account pool `make test-interop`
// generated (tools/interopaccts). Contract rows allocate from it one account at
// a time, so every row starts against a fresh, empty mailbox (TESTING §2.3,
// §4.2) and a username outside the pool is refused by the passwd-file passdb
// (036 B1/B2).
type accountSession struct {
	once sync.Once
	list []string
	err  error
	next atomic.Int64
}

// accounts is the per-process allocator. It is one package value rather than
// bare globals so the allocation state has a single owner (gochecknoglobals).
var accounts accountSession //nolint:gochecknoglobals // process-wide account allocator

// load reads the pool once and fails the calling test rather than guessing an
// account, so a missing generator run is a clear diagnostic.
func (a *accountSession) load(t *testing.T) []string {
	t.Helper()

	a.once.Do(func() {
		path := os.Getenv("INTEROP_ACCOUNTS_FILE") //nolint:forbidigo // reads the harness endpoint config
		if path == "" {
			path = filepath.Join(repoRoot(t), "deploy", ".accounts", "accounts.txt")
		}

		raw, err := os.ReadFile(path)
		if err != nil {
			a.err = fmt.Errorf("read interop accounts %s: %w (run make test-interop)", path, err)
			return
		}

		for _, line := range strings.Split(string(raw), "\n") {
			if name := strings.TrimSpace(line); name != "" {
				a.list = append(a.list, name)
			}
		}

		if len(a.list) == 0 {
			a.err = fmt.Errorf("interop accounts %s is empty (run make test-interop)", path)
		}
	})

	if a.err != nil {
		t.Fatalf("%v", a.err)
	}

	return a.list
}

// take allocates the next unused account, failing when the pool runs out.
func (a *accountSession) take(t *testing.T) string {
	t.Helper()

	list := a.load(t)
	i := int(a.next.Add(1) - 1)

	if i >= len(list) {
		t.Fatalf("interop account pool exhausted (%d accounts); raise poolSize in tools/interopaccts", len(list))
	}

	return list[i]
}

// uniqueUser returns the next unused known account, so parallel contract rows
// never share a mailbox and each row's maildir starts empty (TESTING §4.2).
// Allocation order is arbitrary under t.Parallel; uniqueness is what matters.
func uniqueUser(t *testing.T) string {
	t.Helper()

	return accounts.take(t)
}

// imapCase is one server over one security mode, wrapped to satisfy
// imapctest.ContractServer and imapctest.MailboxServer.
type imapCase struct {
	t        *testing.T
	host     string
	endpoint imapc.Config
	username string
	password string
	caps     imapc.Capabilities
	factory  imapc.Client
	// admin is a long-lived session used to seed folders and append messages,
	// standing in for the "server-side" model on a real server.
	adminMu sync.Mutex
	admin   imapc.Session
	// capsOverride mirrors the profile's advertised capabilities for
	// capability-gated rows that the server may implement but not advertise.
	full bool
}

// newIMAPCase opens one profile at the given security mode and verifies the
// account can log in, so a broken stack fails here with diagnostics rather than
// mid-contract.
func newIMAPCase(t *testing.T, p profile, security imapc.Security) *imapCase {
	t.Helper()

	port := p.imapsPort
	if security == imapc.SecurityStartTLS {
		port = p.startTLSPort
	}

	factory := imapc.NewFactory(connector(t))

	c := &imapCase{
		t:        t,
		host:     p.host,
		endpoint: imapc.Config{Host: p.host, Port: port, Security: security, Trusted: true},
		username: uniqueUser(t),
		password: password,
		factory:  factory,
		full:     p.full,
	}

	if p.full {
		c.caps = imapctest.FullCapabilities()
	} else {
		c.caps = imapctest.MinimalCapabilities()
	}

	// Prove the account works now; the contract's own rows would otherwise all
	// fail identically.
	sess, err := factory.Open(context.Background(), c.endpoint)
	if err != nil {
		t.Fatalf("interop %s/%s: open: %v", p.name, security, err)
	}

	if err := sess.Login(context.Background(), c.username, c.password); err != nil {
		_ = sess.Close()
		t.Fatalf("interop %s/%s: login: %v", p.name, security, err)
	}

	if _, err := sess.Select(context.Background(), "INBOX", nil); err != nil {
		_ = sess.Close()
		t.Fatalf("interop %s/%s: select INBOX: %v", p.name, security, err)
	}

	_ = sess.Close()

	admin, err := factory.Open(context.Background(), c.endpoint)
	if err != nil {
		t.Fatalf("interop %s: admin open: %v", p.name, err)
	}

	if err := admin.Login(context.Background(), c.username, c.password); err != nil {
		_ = admin.Close()
		t.Fatalf("interop %s: admin login: %v", p.name, err)
	}

	c.admin = admin

	t.Cleanup(func() { _ = admin.Close() })

	return c
}

// Endpoint implements imapctest.ContractServer.
func (c *imapCase) Endpoint() imapc.Config { return c.endpoint }

// Credentials implements imapctest.ContractServer.
func (c *imapCase) Credentials() (string, string) { return c.username, c.password }

// Capabilities implements imapctest.ContractServer.
func (c *imapCase) Capabilities() imapc.Capabilities { return c.caps }

// StartTLSAdvertised implements imapctest.ContractServer.
func (c *imapCase) StartTLSAdvertised() bool { return true }

// Factory implements imapctest.ContractServer.
func (c *imapCase) Factory() imapc.Factory { return c.factory }

// Opener implements imapctest.MailboxServer.
func (c *imapCase) Opener() imapc.Opener { return c.factory }

// SeedFolder implements imapctest.MailboxServer: it creates the folder (ignoring
// an existing one) and returns its UIDVALIDITY.
func (c *imapCase) SeedFolder(name string, attrs ...string) uint32 {
	c.adminMu.Lock()
	defer c.adminMu.Unlock()

	if err := c.admin.Create(context.Background(), name, nil); err != nil {
		// Already exists is fine for a re-seed.
		_ = attrs
	}

	data, err := c.admin.Status(context.Background(), name)
	if err != nil {
		c.t.Fatalf("interop: status %q: %v", name, err)
	}

	return data.UIDValidity
}

// DeleteFolder removes a folder so a re-seed gets a new UIDVALIDITY.
func (c *imapCase) DeleteFolder(name string) {
	c.adminMu.Lock()
	defer c.adminMu.Unlock()

	// A DELETE issued on a connection that has the mailbox selected leaves that
	// connection unusable, so allocate a fresh session for the delete instead
	// of touching the long-lived admin one.
	sess, err := c.factory.Open(context.Background(), c.endpoint)
	if err != nil {
		c.t.Fatalf("interop: delete %q: open: %v", name, err)
	}

	defer func() { _ = sess.Close() }()

	if err := sess.Login(context.Background(), c.username, c.password); err != nil {
		c.t.Fatalf("interop: delete %q: login: %v", name, err)
	}

	if err := sess.Delete(context.Background(), name); err != nil {
		c.t.Fatalf("interop: delete %q: %v", name, err)
	}
}

// Append implements imapctest.MailboxServer.
func (c *imapCase) Append(folder string, raw []byte, flags ...string) imapc.UID {
	c.adminMu.Lock()
	defer c.adminMu.Unlock()

	fs := make([]imapc.Flag, 0, len(flags))
	for _, f := range flags {
		fs = append(fs, imapc.Flag(f))
	}

	res, err := c.admin.Append(context.Background(), folder, raw, fs, timeZero())
	if err != nil {
		c.t.Fatalf("interop: append to %q: %v", folder, err)
	}

	return res.UID
}

// SecondClient implements imapctest.MailboxServer: an independent, separately
// dialed connection to the same mailbox.
func (c *imapCase) SecondClient() (imapc.Session, error) {
	sess, err := c.factory.Open(context.Background(), c.endpoint)
	if err != nil {
		return nil, err
	}

	if err := sess.Login(context.Background(), c.username, c.password); err != nil {
		_ = sess.Close()

		return nil, err
	}

	return sess, nil
}

// ContractCaps implements imapctest.capabilityReporter.
func (c *imapCase) ContractCaps() imapctest.ContractCaps {
	return imapctest.ContractCaps{MODSEQ: c.full, SpecialUse: c.full, Move: c.full}
}

// independent is a raw go-imap client used for P1 source-of-truth checks (not
// Velo's imapc), so a Velo bug cannot hide by agreeing with itself.
func (c *imapCase) independent(t *testing.T, security imapc.Security) *imapclient.Client {
	t.Helper()

	port := c.endpoint.Port
	addr := fmt.Sprintf("127.0.0.1:%d", port)
	tlsConfig := &tls.Config{MinVersion: tls.VersionTLS12, ServerName: c.host, RootCAs: caPool(t)}

	var (
		client *imapclient.Client
		err    error
	)

	if security == imapc.SecurityTLS {
		client, err = imapclient.DialTLS(addr, &imapclient.Options{TLSConfig: tlsConfig})
	} else {
		client, err = imapclient.DialStartTLS(addr, &imapclient.Options{TLSConfig: tlsConfig})
	}

	if err != nil {
		t.Fatalf("independent dial: %v", err)
	}

	if err := client.Login(c.username, c.password).Wait(); err != nil {
		_ = client.Close()
		t.Fatalf("independent login: %v", err)
	}

	t.Cleanup(func() { _ = client.Close() })

	return client
}

// smtpSink is the SMTP sink wrapped to satisfy smtpctest.ContractServer.
type smtpSink struct {
	t        *testing.T
	cfg      smtpc.Config
	username string
	password string
	dir      string
}

// smtpCase builds one sink endpoint. dir is the host bind-mount the container
// writes accepted messages into; Accepted filters it by the unique username.
func smtpCase(t *testing.T, security smtpc.Security) *smtpSink {
	t.Helper()

	username := uniqueUser(t)

	port := envInt("INTEROP_SMTP_TLS", 2465)
	if security == smtpc.SecurityStartTLS {
		port = envInt("INTEROP_SMTP_STARTTLS", 2587)
	}

	dir := os.Getenv("INTEROP_SINK_DIR") //nolint:forbidigo // reads the harness endpoint config
	if dir == "" {
		dir = filepath.Join(repoRoot(t), "deploy", ".sink")
	}

	return &smtpSink{
		t:        t,
		cfg:      smtpc.Config{Host: "smtp.test", Port: port, Security: security, Trusted: true},
		username: username,
		password: password,
		dir:      dir,
	}
}

// Config implements smtpctest.ContractServer.
func (s *smtpSink) Config() smtpc.Config { return s.cfg }

// Credentials implements smtpctest.ContractServer.
func (s *smtpSink) Credentials() (string, string) { return s.username, s.password }

// MaxSizeLimit implements smtpctest.ContractServer: the sink advertises no SIZE
// limit, so that contract row skips.
func (s *smtpSink) MaxSizeLimit() int64 { return 0 }

// Dialer implements smtpctest.ContractServer.
func (s *smtpSink) Dialer() smtpc.Dialer {
	return smtpc.NewDialer(connector(s.t))
}

// Accepted implements smtpctest.ContractServer: it reads this account's files
// from the sink's host directory.
func (s *smtpSink) Accepted() [][]byte {
	entries, err := os.ReadDir(s.dir)
	if err != nil {
		return nil
	}

	prefix := sanitize(s.username) + "."

	var out [][]byte

	for _, e := range entries {
		if !strings.HasPrefix(e.Name(), prefix) {
			continue
		}

		raw, err := os.ReadFile(filepath.Join(s.dir, e.Name()))
		if err != nil {
			continue
		}

		out = append(out, raw)
	}

	return out
}

// sanitize mirrors the sink's file naming.
func sanitize(user string) string {
	return strings.NewReplacer("@", "_at_", "/", "_", " ", "_").Replace(user)
}

// timeZero is the zero time a server-assigned INTERNALDATE uses.
func timeZero() time.Time { return time.Time{} }
