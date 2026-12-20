//go:build integration

package integration

// This test exercises the whole process as a real boundary for sending
// (TESTING.md §2.2, SPEC §12.3, §17): the velo binary as a subprocess, a real
// in-process IMAP memory server and SMTP sink over loopback sockets, an OS
// signal and the readiness pipe on fd 3. It proves the two §4 whole-process
// fixtures the plan names:
//
//   - SIGTERM during the Undo Send window submits the pending send before exit
//     (SPEC §17) and files the Sent copy.
//   - kill -9 during the window sends nothing, and the draft survives on the
//     server (SPEC §12.3: a stale draft is acceptable; a double send is not).
//
// The child runs in dev mode with plaintext mail endpoints on loopback, so it
// needs no certificate authority and the operator-default endpoints are trusted
// (the §6.3 guard does not refuse loopback for an operator default).

import (
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"strings"
	"sync"
	"syscall"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapserver"
	"github.com/emersion/go-imap/v2/imapserver/imapmemserver"
	gosmtp "github.com/emersion/go-smtp"

	"velo/internal/testsupport"
)

// sendServer is a loopback IMAP memory server plus its go-smtp sink, sharing one
// account, so a child velo can sign in and send (plan §4).
type sendServer struct {
	imapHost string
	imapPort int
	smtpHost string
	smtpPort int
	username string
	password string
	imapUser *imapmemserver.User
	smtpSink *sinkBackend
}

// newSendServer starts a plaintext IMAP memory server and a plaintext SMTP sink
// on loopback, with a Drafts and a Sent mailbox and a shared account.
func newSendServer(t *testing.T) *sendServer {
	t.Helper()

	const (
		host     = "127.0.0.1"
		username = "ann" + "@" + "example.test"
		password = "canary-password"
	)

	// IMAP: a memory server over a plaintext loopback listener. Advertise the
	// capabilities Velo requires (IMAP4rev1, UIDPLUS) so sign-in passes the §6.4
	// gate.
	memServer := imapmemserver.New()
	user := imapmemserver.NewUser(username, password)

	for _, name := range []string{"INBOX", "Drafts", "Sent"} {
		if err := user.Create(name, nil); err != nil {
			t.Fatalf("create %s: %v", name, err)
		}
	}

	memServer.AddUser(user)

	imapServer := imapserver.New(&imapserver.Options{
		NewSession: func(*imapserver.Conn) (imapserver.Session, *imapserver.GreetingData, error) {
			return memServer.NewSession(), nil, nil
		},
		Caps: imap.CapSet{imap.CapIMAP4rev1: {}, imap.CapUIDPlus: {}},
		// The child signs in over a plaintext loopback connection (dev mode,
		// security="none"); the memory server must allow LOGIN without TLS.
		InsecureAuth: true,
	})

	imapLn, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Fatalf("imap listen: %v", err)
	}

	go func() { _ = imapServer.Serve(imapLn) }()

	t.Cleanup(func() { _ = imapServer.Close() })

	// SMTP: a go-smtp sink that accepts the account's credentials on a plaintext
	// connection (dev mode; AllowInsecureAuth mirrors the config's security=none).
	backend := &sinkBackend{username: username, password: password}

	smtpServer := gosmtp.NewServer(backend)
	smtpServer.Domain = host
	smtpServer.AllowInsecureAuth = true

	smtpLn, err := net.Listen("tcp", host+":0")
	if err != nil {
		t.Fatalf("smtp listen: %v", err)
	}

	go func() { _ = smtpServer.Serve(smtpLn) }()

	t.Cleanup(func() { _ = smtpServer.Close() })

	_, imapPort := splitHostPort(t, imapLn.Addr().String())
	_, smtpPort := splitHostPort(t, smtpLn.Addr().String())

	return &sendServer{
		imapHost: host, imapPort: imapPort,
		smtpHost: host, smtpPort: smtpPort,
		username: username, password: password,
		imapUser: user, smtpSink: backend,
	}
}

// configFor builds the child's TOML: plaintext IMAP and SMTP on loopback, dev
// mode (so security=none is permitted), and saves_sent = true so the Sent copy is
// always filed and its arrival proves submission.
func (s *sendServer) configFor(dataDir string) string {
	return fmt.Sprintf(`listen = "127.0.0.1:0"
public_url = "http://127.0.0.1:0"
data_dir = %q

[imap]
host = %q
port = %d
security = "none"

[smtp]
host = %q
port = %d
security = "none"
saves_sent = true
`, dataDir, s.imapHost, s.imapPort, s.smtpHost, s.smtpPort)
}

// signIn signs the child in as the shared account, returning the session cookie.
func (s *sendServer) signIn(t *testing.T, base string) *http.Cookie {
	t.Helper()

	body := fmt.Sprintf(`{"username":%q,"password":%q}`, s.username, s.password)

	resp := mustPostJSON(t, base+"/api/session", body, nil)
	defer drain(t, resp)

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("sign-in status = %d, want 200: %s", resp.StatusCode, raw)
	}

	for _, c := range resp.Cookies() {
		if c.Name == "velo_session" {
			return c
		}
	}

	t.Fatal("sign-in set no velo_session cookie")

	return nil
}

// mustPostJSON issues a POST with a JSON body and the CSRF headers, failing on a
// transport error. origin is the child's public_url origin.
func mustPostJSON(t *testing.T, url, body string, cookie *http.Cookie) *http.Response {
	t.Helper()

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, url, strings.NewReader(body))
	if err != nil {
		t.Fatalf("new request: %v", err)
	}

	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("X-Velo", "1")
	req.Header.Set("Origin", "http://127.0.0.1:0")

	if cookie != nil {
		req.AddCookie(cookie)
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("POST %s: %v", url, err)
	}

	return resp
}

// folderCount returns the number of messages in folder via the memory server's
// own status API.
func folderCount(t *testing.T, s *sendServer, folder string) int {
	t.Helper()

	data, err := s.imapUser.Status(folder, &imap.StatusOptions{NumMessages: true})
	if err != nil || data.NumMessages == nil {
		return 0
	}

	return int(*data.NumMessages)
}

// TestSendSIGTERMDeliversDuringUndoWindow proves a SIGTERM during the Undo Send
// window submits the pending send before exit and files the Sent copy (SPEC §17,
// §12.3; TESTING §2.2).
func TestSendSIGTERMDeliversDuringUndoWindow(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	mail := newSendServer(t)
	proc := startVeloWith(t, bin, mail.configFor)

	base := "http://" + proc.addr
	cookie := mail.signIn(t, base)

	// Full-save then send through the API with a long Undo Send delay so SIGTERM
	// lands inside the window. The default delay is 5 s, which is enough time for
	// the shutdown flush to be the only thing that submits.
	sendID := sendDraft(t, base, cookie, "k-sigterm")

	// Nothing is sent before we signal: the deadline has not passed.
	if n := len(mail.smtpSink.Accepted()); n != 0 {
		t.Fatalf("SMTP accepted %d messages before the deadline, want 0", n)
	}

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}

	if err := testsupport.Await(t, proc.wait, 30*time.Second); err != nil {
		t.Fatalf("child exited with error after SIGTERM: %v", err)
	}

	// The shutdown flush submitted the pending send and filed it on the loop
	// before exit (SPEC §12.3, §17): exactly one message reached the sink and one
	// copy landed in Sent.
	if n := len(mail.smtpSink.Accepted()); n != 1 {
		t.Fatalf("SMTP accepted %d messages after SIGTERM, want 1 (send %s)", n, sendID)
	}

	if got := folderCount(t, mail, "Sent"); got != 1 {
		t.Fatalf("Sent has %d messages after SIGTERM, want 1", got)
	}
}

// TestSendKill9LeavesDraftNothingSent proves a kill -9 during the Undo Send window
// sends nothing and leaves the draft on the server (SPEC §12.3, TESTING §2.2).
func TestSendKill9LeavesDraftNothingSent(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	mail := newSendServer(t)
	proc := startVeloWith(t, bin, mail.configFor)

	base := "http://" + proc.addr
	cookie := mail.signIn(t, base)

	// Arm a send with the default 5 s window and kill the process before the
	// deadline. The send full-saves first (P1), so the draft is on the server by
	// the time we signal without any separate save.
	sendDraft(t, base, cookie, "k-kill9")

	// The send's save has appended the draft; capture the count so we can prove it
	// is unchanged after the kill. A stale draft is acceptable (SPEC §12.3).
	draftsBefore := folderCount(t, mail, "Drafts")
	if draftsBefore < 1 {
		t.Fatalf("Drafts has %d messages after the send's save, want at least 1", draftsBefore)
	}

	if err := proc.cmd.Process.Kill(); err != nil {
		t.Fatalf("kill -9: %v", err)
	}

	// Wait for the process to be reaped; the exit is non-zero by design.
	_ = testsupport.Await(t, proc.wait, 30*time.Second)

	// Nothing was sent: the outbox died with the process.
	if n := len(mail.smtpSink.Accepted()); n != 0 {
		t.Fatalf("SMTP accepted %d messages after kill -9, want 0", n)
	}

	// The draft survives on the server, unchanged.
	if got := folderCount(t, mail, "Drafts"); got != draftsBefore {
		t.Fatalf("Drafts has %d messages after kill -9, want the saved draft (%d)", got, draftsBefore)
	}

	// Nothing reached Sent either.
	if got := folderCount(t, mail, "Sent"); got != 0 {
		t.Fatalf("Sent has %d messages after kill -9, want 0", got)
	}
}

// signInWithSMTPPassword signs the child in with an optional separate sending
// password, returning the session cookie (SPEC §5.6).
func (s *sendServer) signInWithSMTPPassword(t *testing.T, base, smtpPassword string) *http.Cookie {
	t.Helper()

	return s.signInWithSMTP(t, base, "", smtpPassword)
}

// signInWithSMTP signs the child in with an optional separate sending login and
// password (either may be empty), returning the session cookie (SPEC §5.6).
func (s *sendServer) signInWithSMTP(t *testing.T, base, smtpUsername, smtpPassword string) *http.Cookie {
	t.Helper()

	fields := map[string]string{"username": s.username, "password": s.password}
	if smtpUsername != "" {
		fields["smtp_username"] = smtpUsername
	}

	if smtpPassword != "" {
		fields["smtp_password"] = smtpPassword
	}

	raw, err := json.Marshal(fields)
	if err != nil {
		t.Fatalf("marshal sign-in body: %v", err)
	}

	body := string(raw)

	resp := mustPostJSON(t, base+"/api/session", body, nil)
	defer drain(t, resp)

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("sign-in status = %d, want 200: %s", resp.StatusCode, raw)
	}

	for _, c := range resp.Cookies() {
		if c.Name == "velo_session" {
			return c
		}
	}

	t.Fatal("sign-in set no velo_session cookie")

	return nil
}

// TestSendSignInSeparateSMTPPassword proves the separate sending password a user
// supplies at sign-in reaches the worker the sign-in hook starts, so the first
// send authenticates with it rather than the IMAP password (SPEC §5.6, review B1).
// The sink accepts only the separate password, so a fallback is refused.
func TestSendSignInSeparateSMTPPassword(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	mail := newSendServer(t)

	// The submission relay accepts only the separate password; the IMAP login is
	// still the account's own password.
	const separate = "separate-sending-password"
	mail.smtpSink.setPassword(separate)

	proc := startVeloWith(t, bin, mail.configFor)

	base := "http://" + proc.addr
	cookie := mail.signInWithSMTPPassword(t, base, separate)

	sendDraft(t, base, cookie, "k-separate")

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}

	if err := testsupport.Await(t, proc.wait, 30*time.Second); err != nil {
		t.Fatalf("child exited with error after SIGTERM: %v", err)
	}

	if n := len(mail.smtpSink.Accepted()); n != 1 {
		t.Fatalf("SMTP accepted %d messages after SIGTERM, want 1 (the separate sending password was not used)", n)
	}
}

// TestSendSignInSeparateSMTPUsername proves a split account: the separate sending
// login and password supplied at sign-in are what the first send authenticates
// SMTP with, while the IMAP login is the account's own (SPEC §5.6). The sink
// accepts only the relay login, so a fallback to the IMAP username is refused.
func TestSendSignInSeparateSMTPUsername(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	mail := newSendServer(t)

	const (
		relayUser = "relay-login"
		relayPass = "relay-password"
	)

	mail.smtpSink.setUsername(relayUser)
	mail.smtpSink.setPassword(relayPass)

	proc := startVeloWith(t, bin, mail.configFor)

	base := "http://" + proc.addr
	cookie := mail.signInWithSMTP(t, base, relayUser, relayPass)

	sendDraft(t, base, cookie, "k-split")

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}

	if err := testsupport.Await(t, proc.wait, 30*time.Second); err != nil {
		t.Fatalf("child exited with error after SIGTERM: %v", err)
	}

	if n := len(mail.smtpSink.Accepted()); n != 1 {
		t.Fatalf("SMTP accepted %d messages after SIGTERM, want 1 (the separate sending login was not used)", n)
	}
}

// silentSMTP is a loopback SMTP endpoint that accepts TCP connections and never
// greets. Pointing the child at it reproduces the slow-endpoint case that used to
// blow the §17 shutdown budget (review B2): a pending send must not hold the
// process past 30 s.
type silentSMTP struct {
	host string
	port int

	mu    sync.Mutex
	conns []net.Conn
}

// newSilentSMTP starts the silent endpoint and registers its cleanup.
func newSilentSMTP(t *testing.T) *silentSMTP {
	t.Helper()

	ln, err := net.Listen("tcp", "127.0.0.1:0")
	if err != nil {
		t.Fatalf("listen: %v", err)
	}

	s := &silentSMTP{}

	go func() {
		for {
			conn, aerr := ln.Accept()
			if aerr != nil {
				return
			}

			// Accept and hold the connection open without ever writing a greeting.
			s.mu.Lock()
			s.conns = append(s.conns, conn)
			s.mu.Unlock()
		}
	}()

	t.Cleanup(func() {
		_ = ln.Close()

		s.mu.Lock()
		for _, c := range s.conns {
			_ = c.Close()
		}
		s.mu.Unlock()
	})

	s.host, s.port = splitHostPort(t, ln.Addr().String())

	return s
}

// sendConfigWithSMTP builds the child's TOML pointed at the shared IMAP server but
// an arbitrary SMTP endpoint, so a test can substitute a silent submission relay.
func sendConfigWithSMTP(mail *sendServer, smtpHost string, smtpPort int) func(dataDir string) string {
	return func(dataDir string) string {
		return fmt.Sprintf(`listen = "127.0.0.1:0"
public_url = "http://127.0.0.1:0"
data_dir = %q

[imap]
host = %q
port = %d
security = "none"

[smtp]
host = %q
port = %d
security = "none"
saves_sent = true
`, dataDir, mail.imapHost, mail.imapPort, smtpHost, smtpPort)
	}
}

// TestSendSIGTERMBoundedBySilentSMTP proves a pending send against an SMTP
// endpoint that accepts TCP and never greets still lets SIGTERM exit within the
// §17 budget: the shutdown flush is bounded, so the process does not hang (review
// B2). Nothing is delivered because the relay never accepts anything.
func TestSendSIGTERMBoundedBySilentSMTP(t *testing.T) {
	t.Parallel()

	bin := buildVelo(t)
	mail := newSendServer(t)
	silent := newSilentSMTP(t)

	proc := startVeloWith(t, bin, sendConfigWithSMTP(mail, silent.host, silent.port))

	base := "http://" + proc.addr
	cookie := mail.signIn(t, base)

	sendDraft(t, base, cookie, "k-silent")

	if err := proc.cmd.Process.Signal(syscall.SIGTERM); err != nil {
		t.Fatalf("SIGTERM: %v", err)
	}

	// The §17 budget is 30 s; the flush is bounded well inside it, so the child
	// must exit with 0 long before a wedged greeting could hold it.
	if err := testsupport.Await(t, proc.wait, 30*time.Second); err != nil {
		t.Fatalf("child exited with error after SIGTERM against a silent SMTP endpoint: %v", err)
	}

	// Nothing was delivered: the relay never accepted a message.
	if n := len(mail.smtpSink.Accepted()); n != 0 {
		t.Fatalf("SMTP accepted %d messages against a silent endpoint, want 0", n)
	}
}

// sendDraft full-saves and sends the draft under key, returning the send id. The
// Undo Send delay comes from the account settings (the 5 s default), so the
// window is long enough for SIGTERM to land inside it. It fails the test on a
// non-200.
func sendDraft(t *testing.T, base string, cookie *http.Cookie, key string) string {
	t.Helper()

	body := fmt.Sprintf(`{"to":[{"name":"Bob","addr":%q}],"subject":"Hello",`+
		`"body":{"html":"<p>Hi</p>"},"full":true}`, recip())

	resp := mustPostJSON(t, base+"/api/drafts/"+key+"/send", body, cookie)
	defer drain(t, resp)

	if resp.StatusCode != http.StatusOK {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("send status = %d, want 200: %s", resp.StatusCode, raw)
	}

	var out struct {
		SendID   string `json:"send_id"`
		Deadline string `json:"deadline"`
	}
	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode send response: %v", err)
	}

	if out.SendID == "" || out.Deadline == "" {
		t.Fatalf("send response = %+v, want a send_id and deadline", out)
	}

	return out.SendID
}

// recip returns the recipient address for the whole-process send tests. Building
// it from parts keeps a literal address out of the source (the same convention
// the worker send tests use).
func recip() string { return "bob" + "@" + "example.test" }
