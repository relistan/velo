package smtpc_test

import (
	"bytes"
	"context"
	"errors"
	"net"
	"net/netip"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
	"velo/internal/smtpc"
	"velo/internal/smtpc/smtpctest"
	"velo/internal/testsupport"
)

// The submission boundary's unit tests (TESTING §5.1, §5.3). The fake replaces
// the whole boundary; the same contract runs against the in-process go-smtp
// server in test/integration/, which keeps the fake honest.

func addr(local string) string { return local + "@" + "example.test" }

// newFake returns a fake with credentials and a SIZE limit.
func newFake() *smtpctest.FakeSMTP {
	return smtpctest.NewFakeSMTP().
		SetCredentials(addr("ann"), "canary-password").
		SetMaxSize(1 << 20)
}

// open dials the fake.
func open(t *testing.T, f smtpc.Dialer, cfg smtpc.Config) smtpc.Session {
	t.Helper()

	sess, err := f.Open(context.Background(), cfg)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	return sess
}

// TestFakeSMTPContract runs the shared submission contract against the fake.
func TestFakeSMTPContract(t *testing.T) {
	t.Parallel()

	smtpctest.RunContract(t, func(*testing.T) smtpctest.ContractServer { return newFake() })
}

// TestEnvelopeWithoutBcc proves the wire body carries no Bcc header while the
// envelope still includes the Bcc recipient (SPEC §12.3 step 5): the sender builds
// the no-Bcc body and passes every recipient to the envelope.
func TestEnvelopeWithoutBcc(t *testing.T) {
	t.Parallel()

	f := newFake()
	sess := open(t, f, f.Config())

	defer func() { _ = sess.Close() }()

	const body = "From: " + "ann@example.test\r\n" +
		"To: " + "bob@example.test\r\n" +
		"Subject: hi\r\n\r\nbody\r\n"

	bcc := addr("hidden")

	if err := sess.Submit(context.Background(), smtpc.Submission{
		Auth: true, Username: addr("ann"), Password: "canary-password",
		From: addr("ann"), To: []string{addr("bob"), bcc}, Raw: []byte(body),
	}); err != nil {
		t.Fatalf("Submit = %v", err)
	}

	sent := f.Sent()
	if len(sent) != 1 {
		t.Fatalf("sent %d, want 1", len(sent))
	}

	if bytes.Contains(bytes.ToLower(sent[0].Raw), []byte("\r\nbcc:")) {
		t.Fatalf("wire body carried a Bcc header: %q", sent[0].Raw)
	}

	if len(sent[0].Envelope.To) != 2 || sent[0].Envelope.To[1] != bcc {
		t.Fatalf("envelope recipients = %v, want bob and the hidden bcc", sent[0].Envelope.To)
	}
}

// TestWrongPasswordNoData proves a wrong password fails at AUTH and no message is
// transmitted (SPEC §5.6, §18).
func TestWrongPasswordNoData(t *testing.T) {
	t.Parallel()

	f := newFake()
	sess := open(t, f, f.Config())

	defer func() { _ = sess.Close() }()

	err := sess.Submit(context.Background(), smtpc.Submission{
		Auth: true, Username: addr("ann"), Password: "wrong",
		From: addr("ann"), To: []string{addr("bob")}, Raw: []byte("Subject: x\r\n\r\nb\r\n"),
	})

	if !errors.Is(err, smtpc.ErrAuthFailed) {
		t.Fatalf("Submit(wrong password) = %v, want ErrAuthFailed", err)
	}

	if len(f.Sent()) != 0 {
		t.Fatalf("a message was transmitted after an auth refusal")
	}
}

// TestSizeRefusal proves an over-SIZE body is refused before DATA and nothing is
// transmitted (SPEC §12.2, §12.3).
func TestSizeRefusal(t *testing.T) {
	t.Parallel()

	f := newFake()
	sess := open(t, f, f.Config())

	defer func() { _ = sess.Close() }()

	raw := make([]byte, f.MaxSizeLimit()+1)

	err := sess.Submit(context.Background(), smtpc.Submission{
		Auth: true, Username: addr("ann"), Password: "canary-password",
		From: addr("ann"), To: []string{addr("bob")}, Raw: raw,
	})

	if !errors.Is(err, smtpc.ErrTooLarge) {
		t.Fatalf("Submit(over SIZE) = %v, want ErrTooLarge", err)
	}

	if len(f.Sent()) != 0 {
		t.Fatalf("an oversized message was transmitted")
	}
}

// TestRecipientRefused proves a single refused recipient refuses the whole send
// and transmits nothing (SPEC §12.3: "some recipients are refused → nothing is
// sent").
func TestRecipientRefused(t *testing.T) {
	t.Parallel()

	f := newFake().RefuseRecipient(addr("bob"))
	sess := open(t, f, f.Config())

	defer func() { _ = sess.Close() }()

	err := sess.Submit(context.Background(), smtpc.Submission{
		Auth: true, Username: addr("ann"), Password: "canary-password",
		From: addr("ann"), To: []string{addr("cy"), addr("bob")}, Raw: []byte("Subject: x\r\n\r\nb\r\n"),
	})

	if !errors.Is(err, smtpc.ErrRecipientRefused) {
		t.Fatalf("Submit(refused recipient) = %v, want ErrRecipientRefused", err)
	}

	if len(f.Sent()) != 0 {
		t.Fatalf("a message was transmitted despite a refused recipient")
	}
}

// TestNoAuthRequired proves a trusted relay that takes no credentials sends with
// Auth false and never authenticates.
func TestNoAuthRequired(t *testing.T) {
	t.Parallel()

	f := smtpctest.NewFakeSMTP()
	sess := open(t, f, f.Config())

	defer func() { _ = sess.Close() }()

	if err := sess.Submit(context.Background(), smtpc.Submission{
		From: addr("ann"), To: []string{addr("bob")}, Raw: []byte("Subject: x\r\n\r\nb\r\n"),
	}); err != nil {
		t.Fatalf("Submit(no auth) = %v", err)
	}

	if f.Auths() != 0 {
		t.Fatalf("Auths = %d, want 0 (no AUTH when the relay takes none)", f.Auths())
	}
}

// TestSTARTTLSRefused proves a server that does not advertise STARTTLS fails with
// ErrNoSTARTTLS and nothing authenticates (SPEC §6.1, P2).
func TestSTARTTLSRefused(t *testing.T) {
	t.Parallel()

	f := newFake()
	cfg := f.Config()
	cfg.Security = smtpc.SecurityStartTLS

	_, err := f.Open(context.Background(), cfg)
	if !errors.Is(err, smtpc.ErrNoSTARTTLS) {
		t.Fatalf("Open(STARTTLS, not advertised) = %v, want ErrNoSTARTTLS", err)
	}

	if f.Auths() != 0 {
		t.Fatalf("authenticated on a plaintext connection")
	}
}

// silentServer returns a netguard connector whose dials hand back one end of a
// net.Pipe whose peer never speaks, plus the channel that reports each dial. It
// models an SMTP endpoint that accepts TCP and never greets, the exact case a
// shutdown flush must not hang on (review B2).
func silentServer(t *testing.T) (*netguard.Connector, <-chan struct{}) {
	t.Helper()

	const host = "smtp.example.test"

	dialed := make(chan struct{}, 1)
	fake := netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		client, _ := net.Pipe() // the peer is kept alive but never writes
		select {
		case dialed <- struct{}{}:
		default:
		}

		return client, nil
	})

	connector := netguard.New(netguard.Config{
		Resolver: netguardtest.NewFakeResolver().Set(host, netip.MustParseAddr("203.0.113.10")),
		Dialer:   fake,
	})

	return connector, dialed
}

// TestOpenHonoursContextDuringGreeting proves Open returns as soon as the
// caller's budget ends even when the server never greets, in both plaintext and
// STARTTLS modes: the ctx watcher is installed before the greeting rather than
// after it (review B2). The catalogue of a 5-minute library default is exactly
// what this rules out. The unit tier forbids real time, so the deadline comes
// from a fake clock the test advances.
func TestOpenHonoursContextDuringGreeting(t *testing.T) {
	t.Parallel()

	modes := map[string]smtpc.Security{
		"none":     smtpc.SecurityNone,
		"starttls": smtpc.SecurityStartTLS,
	}

	for name, mode := range modes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			clock := testsupport.NewClock(t)
			connector, dialed := silentServer(t)

			ctx, cancel := clockwork.WithTimeout(context.Background(), clock, 5*time.Second)
			defer cancel()

			errCh := make(chan error, 1)

			go func() {
				_, err := smtpc.NewDialer(connector).Open(ctx, smtpc.Config{
					Host: "smtp.example.test", Port: 587, Security: mode, Trusted: true,
				})
				errCh <- err
			}()

			// Wait for the dial, then spend the budget while the greeting is stuck.
			// The deadline error is checked by identity: the fake-clock context
			// reports clockwork.ErrFakeClockDeadlineExceeded, which wraps
			// context.DeadlineExceeded (errors.Is still sees the standard one).
			testsupport.Await(t, dialed, testsupport.DefaultTimeout)
			clock.Advance(6 * time.Second)

			err := testsupport.Await(t, errCh, testsupport.DefaultTimeout)
			if !errors.Is(err, context.DeadlineExceeded) {
				t.Fatalf("Open against a silent server = %v, want the caller's deadline error", err)
			}
		})
	}
}
