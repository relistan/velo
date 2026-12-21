package smtpc_test

import (
	"bufio"
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
	"velo/internal/smtpc"
	"velo/internal/testsupport"
	"velo/internal/testsupport/testca"
)

// The stage and classification tests (velo-5dw). A scripted SMTP server speaks the
// wire over an in-memory pipe, so the real go-smtp client meets a real refusal at
// each step: the test proves the stage the failure is attributed to, the sentinel
// it wraps, the reply codes it carries, and that Error() never contains the
// server's own text.

const wireHost = "smtp.example.test"

// script is one scripted server. A zero field takes the cooperative default.
type script struct {
	// greeting is the banner, replies the per-verb answers (AUTH, MAIL, RCPT, DATA,
	// BODY for the final reply after the message, STARTTLS), ehlo the EHLO answer.
	greeting string
	ehlo     string
	replies  map[string]string
	// drop closes the connection when the verb arrives instead of answering.
	drop string
	// tlsConfig, when set, upgrades the connection after a STARTTLS 220.
	tlsConfig *tls.Config
	// bodyReceived, when set, is closed once the whole message has arrived, so a
	// test can act while the final reply is outstanding.
	bodyReceived chan struct{}
}

// hang, as the BODY reply, makes the server stay silent after the message, so the
// client is left waiting for the final reply.
const hang = "HANG"

// serve runs the script on conn until the client quits or closes.
func (s script) serve(conn net.Conn) {
	// Close the raw pipe, not a TLS wrapper installed later: a TLS close writes an
	// alert, and on a synchronous pipe that blocks against the client's own.
	raw := conn

	defer func() { _ = raw.Close() }()

	reply := func(c net.Conn, text string) bool {
		_, err := c.Write([]byte(text))

		return err == nil
	}

	greeting := s.greeting
	if greeting == "" {
		greeting = "220 " + wireHost + " ESMTP\r\n"
	}

	if !reply(conn, greeting) {
		return
	}

	ehlo := s.ehlo
	if ehlo == "" {
		ehlo = "250-" + wireHost + "\r\n250-SIZE 1000000\r\n250 AUTH PLAIN\r\n"
	}

	rd := bufio.NewReader(conn)

	for {
		line, err := rd.ReadString('\n')
		if err != nil {
			return
		}

		verb := strings.ToUpper(strings.Fields(line + " ")[0])

		if verb == s.drop {
			return
		}

		answer := func(def string) string {
			if r, ok := s.replies[verb]; ok {
				return r
			}

			return def
		}

		switch verb {
		case "EHLO", "HELO":
			if !reply(conn, ehlo) {
				return
			}
		case "STARTTLS":
			text := answer("220 2.0.0 ready\r\n")
			if !reply(conn, text) {
				return
			}

			if s.tlsConfig != nil && strings.HasPrefix(text, "220") {
				conn = tls.Server(conn, s.tlsConfig)
				rd = bufio.NewReader(conn)
			}
		case "DATA":
			text := answer("354 go ahead\r\n")
			if !reply(conn, text) {
				return
			}

			if !strings.HasPrefix(text, "354") {
				continue
			}

			for {
				l, err := rd.ReadString('\n')
				if err != nil {
					return
				}

				if l == ".\r\n" {
					break
				}
			}

			if s.bodyReceived != nil {
				close(s.bodyReceived)
			}

			if body, ok := s.replies["BODY"]; ok {
				if body == hang {
					continue
				}

				if !reply(conn, body) {
					return
				}
			} else if !reply(conn, "250 2.0.0 queued\r\n") {
				return
			}
		case "QUIT":
			_ = reply(conn, "221 bye\r\n")

			return
		case "AUTH":
			if !reply(conn, answer("235 2.7.0 ok\r\n")) {
				return
			}
		default:
			if !reply(conn, answer("250 2.0.0 ok\r\n")) {
				return
			}
		}
	}
}

// dialerFor returns a smtpc.Dialer whose connections reach srv over a pipe. roots,
// when non-nil, is the trust pool for TLS modes.
func dialerFor(t *testing.T, srv func(net.Conn), roots *testca.CA) smtpc.Dialer {
	t.Helper()

	fake := netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		client, server := net.Pipe()

		go srv(server)

		return client, nil
	})

	cfg := netguard.Config{
		Resolver: netguardtest.NewFakeResolver().Set(wireHost, netip.MustParseAddr("203.0.113.10")),
		Dialer:   fake,
	}

	if roots != nil {
		cfg.RootCAs = roots.Pool()
	}

	return smtpc.NewDialer(netguard.New(cfg))
}

// submission is the transaction every stage test sends.
func submission() smtpc.Submission {
	return smtpc.Submission{
		Auth: true, Username: addr("ann"), Password: "canary-password",
		From: addr("ann"), To: []string{addr("bob")}, Raw: []byte("Subject: hi\r\n\r\nbody\r\n"),
	}
}

// wireCase is one scripted refusal and what it must classify as.
type wireCase struct {
	name     string
	script   script
	security smtpc.Security
	// wantOpen reports that Open itself must fail (otherwise Submit does).
	wantOpen bool
	stage    smtpc.Stage
	kind     error
	code     int
	enhanced string
}

// TestStagesAndKinds proves each failure on the wire carries its stage and kind.
func TestStagesAndKinds(t *testing.T) {
	t.Parallel()

	cases := []wireCase{
		{
			name:     "greeting refused",
			script:   script{greeting: "554 5.3.2 no service here\r\n"},
			security: smtpc.SecurityNone, wantOpen: true,
			stage: smtpc.StageGreeting, kind: smtpc.ErrTransport, code: 554, enhanced: "5.3.2",
		},
		{
			name:     "greeting is not SMTP",
			script:   script{greeting: "HTTP/1.1 400 Bad Request\r\n"},
			security: smtpc.SecurityNone, wantOpen: true,
			stage: smtpc.StageGreeting, kind: smtpc.ErrProtocol,
		},
		{
			name:     "starttls not advertised",
			script:   script{ehlo: "250-" + wireHost + "\r\n250 AUTH PLAIN\r\n"},
			security: smtpc.SecurityStartTLS, wantOpen: true,
			stage: smtpc.StageStartTLS, kind: smtpc.ErrNoSTARTTLS,
		},
		{
			name: "starttls refused",
			script: script{
				ehlo:    "250-" + wireHost + "\r\n250-STARTTLS\r\n250 AUTH PLAIN\r\n",
				replies: map[string]string{"STARTTLS": "454 4.7.0 TLS not available\r\n"},
			},
			security: smtpc.SecurityStartTLS, wantOpen: true,
			stage: smtpc.StageStartTLS, kind: smtpc.ErrNoSTARTTLS, code: 454, enhanced: "4.7.0",
		},
		{
			name:     "server offers no AUTH",
			script:   script{ehlo: "250-" + wireHost + "\r\n250 SIZE 1000000\r\n"},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageAuth, kind: smtpc.ErrNoAuth,
		},
		{
			name:     "auth refused",
			script:   script{replies: map[string]string{"AUTH": "535 5.7.8 credentials rejected\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageAuth, kind: smtpc.ErrAuthFailed, code: 535, enhanced: "5.7.8",
		},
		{
			// go-smtp's own server answers a wrong password this way, so a 4xx at AUTH
			// is still a refusal of the login.
			name:     "auth refused with a 4xx",
			script:   script{replies: map[string]string{"AUTH": "454 4.7.0 try later\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageAuth, kind: smtpc.ErrAuthFailed, code: 454, enhanced: "4.7.0",
		},
		{
			name:     "sender refused",
			script:   script{replies: map[string]string{"MAIL": "553 5.7.1 sender not allowed\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageMailFrom, kind: smtpc.ErrSenderRefused, code: 553, enhanced: "5.7.1",
		},
		{
			name:     "size refused at MAIL FROM",
			script:   script{replies: map[string]string{"MAIL": "552 5.3.4 too big\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageMailFrom, kind: smtpc.ErrTooLarge, code: 552, enhanced: "5.3.4",
		},
		{
			name:     "sender deferred",
			script:   script{replies: map[string]string{"MAIL": "451 4.3.0 local error\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageMailFrom, kind: smtpc.ErrTransport, code: 451, enhanced: "4.3.0",
		},
		{
			name:     "recipient refused",
			script:   script{replies: map[string]string{"RCPT": "550 5.1.1 no such user\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageRcptTo, kind: smtpc.ErrRecipientRefused, code: 550, enhanced: "5.1.1",
		},
		{
			name:     "recipient deferred",
			script:   script{replies: map[string]string{"RCPT": "450 4.2.0 greylisted\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageRcptTo, kind: smtpc.ErrTransport, code: 450, enhanced: "4.2.0",
		},
		{
			name:     "data refused",
			script:   script{replies: map[string]string{"DATA": "554 5.5.1 no\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageData, kind: smtpc.ErrMessageRefused, code: 554, enhanced: "5.5.1",
		},
		{
			name:     "body rejected as spam",
			script:   script{replies: map[string]string{"BODY": "554 5.7.1 message looks like spam\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageData, kind: smtpc.ErrMessageRefused, code: 554, enhanced: "5.7.1",
		},
		{
			name:     "body too large",
			script:   script{replies: map[string]string{"BODY": "552 5.3.4 message too big\r\n"}},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageData, kind: smtpc.ErrTooLarge, code: 552, enhanced: "5.3.4",
		},
		{
			name:     "connection dropped at DATA",
			script:   script{drop: "DATA"},
			security: smtpc.SecurityNone,
			stage:    smtpc.StageData, kind: smtpc.ErrTransport,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			d := dialerFor(t, tc.script.serve, nil)
			cfg := smtpc.Config{Host: wireHost, Port: 587, Security: tc.security, Trusted: true}

			sess, err := d.Open(context.Background(), cfg)
			if tc.wantOpen {
				assertFailure(t, err, tc)

				return
			}

			if err != nil {
				t.Fatalf("Open: %v", err)
			}

			defer func() { _ = sess.Close() }()

			assertFailure(t, sess.Submit(context.Background(), submission()), tc)
		})
	}
}

// assertFailure checks err is an *smtpc.Error with the case's stage, kind and
// codes, and that its rendering carries none of the server's words.
func assertFailure(t *testing.T, err error, tc wireCase) {
	t.Helper()

	var serr *smtpc.Error
	if !errors.As(err, &serr) {
		t.Fatalf("err = %v (%T), want *smtpc.Error", err, err)
	}

	if serr.Stage != tc.stage {
		t.Errorf("stage = %q, want %q", serr.Stage, tc.stage)
	}

	if !errors.Is(err, tc.kind) {
		t.Errorf("err = %v, want it to wrap %v", err, tc.kind)
	}

	if serr.Code != tc.code || serr.Enhanced != tc.enhanced {
		t.Errorf("reply = %d %q, want %d %q", serr.Code, serr.Enhanced, tc.code, tc.enhanced)
	}

	for _, leak := range []string{"credentials rejected", "no such user", "sender not allowed", "spam", "greylisted"} {
		if strings.Contains(err.Error(), leak) {
			t.Errorf("Error() = %q leaks server text %q", err.Error(), leak)
		}
	}

	if tc.code != 0 && !strings.Contains(serr.Detail(), "SMTP error") {
		t.Errorf("Detail() = %q, want the reply text for the log", serr.Detail())
	}
}

// TestTLSFailuresAreAttributed proves a certificate the pool rejects and a
// plaintext peer on a TLS port are the tls stage, in implicit-TLS mode (caught at
// dial) and in STARTTLS mode (caught where go-smtp runs the deferred handshake).
func TestTLSFailuresAreAttributed(t *testing.T) {
	t.Parallel()

	ca := testca.New(t)
	other := testca.New(t)

	wrongName := ca.ServerConfig(t, "other.example.test")
	untrusted := other.ServerConfig(t, wireHost)

	starttlsEHLO := "250-" + wireHost + "\r\n250-STARTTLS\r\n250 AUTH PLAIN\r\n"

	cases := []struct {
		name     string
		security smtpc.Security
		srv      func(net.Conn)
		kind     error
	}{
		{
			name: "implicit tls, wrong name", security: smtpc.SecurityTLS, kind: smtpc.ErrCertificate,
			srv: func(c net.Conn) { script{}.serve(tls.Server(c, wrongName)) },
		},
		{
			name: "implicit tls, untrusted authority", security: smtpc.SecurityTLS, kind: smtpc.ErrCertificate,
			srv: func(c net.Conn) { script{}.serve(tls.Server(c, untrusted)) },
		},
		{
			name: "implicit tls, plaintext peer", security: smtpc.SecurityTLS, kind: smtpc.ErrTLS,
			// A pipe is synchronous, so the plaintext peer must consume the client's
			// hello before it answers, as a real socket's buffer would let it.
			srv: func(c net.Conn) {
				defer func() { _ = c.Close() }()

				_, _ = c.Read(make([]byte, 4096))
				_, _ = c.Write([]byte("220 " + wireHost + " ESMTP\r\n"))
			},
		},
		{
			name: "starttls, wrong name", security: smtpc.SecurityStartTLS, kind: smtpc.ErrCertificate,
			srv: script{ehlo: starttlsEHLO, tlsConfig: wrongName}.serve,
		},
		{
			name: "starttls, untrusted authority", security: smtpc.SecurityStartTLS, kind: smtpc.ErrCertificate,
			srv: script{ehlo: starttlsEHLO, tlsConfig: untrusted}.serve,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			d := dialerFor(t, tc.srv, ca)

			_, err := d.Open(context.Background(), smtpc.Config{
				Host: wireHost, Port: 465, Security: tc.security, Trusted: true,
			})

			var serr *smtpc.Error
			if !errors.As(err, &serr) {
				t.Fatalf("Open = %v (%T), want *smtpc.Error", err, err)
			}

			if serr.Stage != smtpc.StageTLS {
				t.Errorf("stage = %q, want tls (err %v)", serr.Stage, err)
			}

			if !errors.Is(err, tc.kind) {
				t.Errorf("err = %v, want it to wrap %v", err, tc.kind)
			}
		})
	}
}

// TestDialFailuresAreAttributed proves a refused connection, a connect timeout
// and a guard refusal are the dial stage with their own kinds.
func TestDialFailuresAreAttributed(t *testing.T) {
	t.Parallel()

	refused := errors.New("connect: connection refused")
	timeout := &net.OpError{Op: "dial", Err: timeoutError{}}

	cases := []struct {
		name string
		dial error
		cfg  smtpc.Config
		kind error
	}{
		{"connection refused", refused, smtpc.Config{Host: wireHost, Port: 587, Security: smtpc.SecurityStartTLS, Trusted: true}, smtpc.ErrUnreachable},
		{"connect timeout", timeout, smtpc.Config{Host: wireHost, Port: 587, Security: smtpc.SecurityStartTLS, Trusted: true}, smtpc.ErrTimeout},
		// An untrusted host that resolves to a private address never dials.
		{"guard refusal", nil, smtpc.Config{Host: wireHost, Port: 587, Security: smtpc.SecurityStartTLS}, smtpc.ErrBlocked},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			fake := netguardtest.NewFakeDialer()
			if tc.dial != nil {
				fake.SetError(tc.dial)
			}

			conn := netguard.New(netguard.Config{
				Resolver: netguardtest.NewFakeResolver().Set(wireHost, netip.MustParseAddr("10.0.0.5")),
				Dialer:   fake,
			})

			_, err := smtpc.NewDialer(conn).Open(context.Background(), tc.cfg)

			var serr *smtpc.Error
			if !errors.As(err, &serr) {
				t.Fatalf("Open = %v (%T), want *smtpc.Error", err, err)
			}

			if serr.Stage != smtpc.StageDial {
				t.Errorf("stage = %q, want dial", serr.Stage)
			}

			if !errors.Is(err, tc.kind) {
				t.Errorf("err = %v, want it to wrap %v", err, tc.kind)
			}

			if !errors.Is(err, smtpc.ErrTransport) {
				t.Errorf("err = %v, want every dial failure to stay an ErrTransport", err)
			}
		})
	}
}

// timeoutError is a net.Error that reports a timeout.
type timeoutError struct{}

func (timeoutError) Error() string   { return "i/o timeout" }
func (timeoutError) Timeout() bool   { return true }
func (timeoutError) Temporary() bool { return true }

// TestErrorRendersNoCause proves Error() holds the stage and the kind only: a
// cause that carries server text or an address never appears in it, with or
// without a kind or a reply code, and stays reachable through Detail.
func TestErrorRendersNoCause(t *testing.T) {
	t.Parallel()

	cause := errors.New("550 " + addr("bob") + " is not welcome here")

	for name, e := range map[string]*smtpc.Error{
		"no kind, no code": {Stage: smtpc.StageDial, Err: cause},
		"kind":             {Stage: smtpc.StageData, Kind: smtpc.ErrTransport, Err: cause},
		"code":             {Stage: smtpc.StageRcptTo, Kind: smtpc.ErrRecipientRefused, Code: 550, Enhanced: "5.1.1", Err: cause},
	} {
		if got := e.Error(); strings.Contains(got, addr("bob")) || strings.Contains(got, "welcome") {
			t.Errorf("%s: Error() = %q carries the cause", name, got)
		}

		if !strings.Contains(e.Detail(), "welcome") {
			t.Errorf("%s: Detail() = %q, want the cause", name, e.Detail())
		}
	}
}

// TestCancelMidSubmissionIsTheCallersCancel proves a send whose context ends
// while the server has not answered the message is reported as that cancel at the
// data stage, not as an anonymous transport failure: the context watcher closes
// the socket under go-smtp, and the resulting read error must not hide why.
func TestCancelMidSubmissionIsTheCallersCancel(t *testing.T) {
	t.Parallel()

	received := make(chan struct{})
	srv := script{replies: map[string]string{"BODY": hang}, bodyReceived: received}

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	sess, err := dialerFor(t, srv.serve, nil).Open(ctx, smtpc.Config{
		Host: wireHost, Port: 587, Security: smtpc.SecurityNone, Trusted: true,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	defer func() { _ = sess.Close() }()

	errCh := make(chan error, 1)

	go func() { errCh <- sess.Submit(ctx, submission()) }()

	testsupport.Await(t, received, testsupport.DefaultTimeout)
	cancel()

	err = testsupport.Await(t, errCh, testsupport.DefaultTimeout)

	var serr *smtpc.Error
	if !errors.As(err, &serr) || serr.Stage != smtpc.StageData {
		t.Fatalf("Submit = %v, want an *smtpc.Error at the data stage", err)
	}

	if !errors.Is(err, context.Canceled) || errors.Is(err, smtpc.ErrTransport) {
		t.Errorf("Submit = %v, want context.Canceled and not a transport failure", err)
	}
}

// TestStartTLSSubmissionSucceeds is the control for the failure tests above: the
// same scripted server, with a certificate the pool trusts, completes an
// authenticated submission over a STARTTLS upgrade, so a failure test failing is
// the failure under test and not the harness.
func TestStartTLSSubmissionSucceeds(t *testing.T) {
	t.Parallel()

	ca := testca.New(t)
	srv := script{
		ehlo:      "250-" + wireHost + "\r\n250-STARTTLS\r\n250-SIZE 1000000\r\n250 AUTH PLAIN\r\n",
		tlsConfig: ca.ServerConfig(t, wireHost),
	}

	sess, err := dialerFor(t, srv.serve, ca).Open(context.Background(), smtpc.Config{
		Host: wireHost, Port: 587, Security: smtpc.SecurityStartTLS, Trusted: true,
	})
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if err := sess.Submit(context.Background(), submission()); err != nil {
		t.Fatalf("Submit = %v, want nil", err)
	}
}
