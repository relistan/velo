package smtpc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"strings"
	"time"

	"github.com/emersion/go-sasl"
	smtp "github.com/emersion/go-smtp"

	"velo/internal/netguard"
)

// closeTimeout bounds the best-effort QUIT sent by Close. Closing a session must
// never hang: the message has already been delivered (or the attempt has already
// failed), so a few seconds for the courtesy QUIT is enough and a quiet server
// costs the caller nothing.
const closeTimeout = 2 * time.Second

// commandTimeout bounds one SMTP command read once the library takes over. It is
// a library-side socket deadline (go-smtp reads the wall clock internally), kept
// short enough that a wedged server cannot stall a send for the library's
// default five minutes.
const commandTimeout = 60 * time.Second

// localName is the EHLO argument Velo introduces itself with. go-smtp's own
// default is the same value; it is named here because Open forces the greeting.
const localName = "localhost"

// dialer is the real Dialer: it wires netguard (trust and the address guard)
// under go-smtp, so smtpc is the one package that imports the submission
// library and never a raw dialer of its own.
type dialer struct {
	conn *netguard.Connector
}

// NewDialer builds the real Dialer over a network-guard connector. cmd/velo
// constructs the connector with the operator's policy and trust pool.
func NewDialer(conn *netguard.Connector) Dialer {
	return &dialer{conn: conn}
}

// Open dials, secures and greets the submission server in cfg.Security mode,
// then reads EHLO for the SIZE limit. Nothing is authenticated here: lazy auth
// is the caller's Submit (SPEC §5.6).
//
// The caller's ctx bounds the whole dialogue, the greeting included: a server
// that accepts TCP and never speaks must not hold Open past the caller's
// deadline, or a shutdown flush would outlive the §17 budget.
func (d *dialer) Open(ctx context.Context, cfg Config) (Session, error) {
	if err := doneError(ctx); err != nil {
		return nil, fail(StageDial, ctxKind(err), err)
	}

	raw, err := d.dial(ctx, cfg)
	if err != nil {
		return nil, classifyDialError(ctx, err)
	}

	// Watch ctx before the first read, not after it: go-smtp's greet() installs
	// its own (long) library deadline, so closing the socket on ctx is what makes
	// a silent server return promptly. This must cover the STARTTLS dialogue too,
	// where NewClientStartTLS greets before we can set CommandTimeout.
	release := watchContext(ctx, raw)

	client, err := d.handshake(cfg, raw)
	if err != nil {
		release()
		_ = raw.Close()

		// A caller deadline that expired mid-dialogue is reported as such, not as
		// a transport failure: the server is fine, we ran out of budget.
		if cerr := doneError(ctx); cerr != nil {
			return nil, fail(StageGreeting, ctxKind(cerr), cerr)
		}

		return nil, err
	}

	// Force the greeting and EHLO here, so a server that refuses to speak is
	// reported before the caller has anything to submit rather than as a
	// surprise on Submit. With a silent server this read is what the ctx watcher
	// above unblocks (go-smtp's own deadline is the five-minute library
	// default), so Open returns as soon as the caller's budget ends.
	if err := client.Hello(localName); err != nil {
		release()
		_ = raw.Close()

		if cerr := doneError(ctx); cerr != nil {
			return nil, fail(helloStage(cfg), ctxKind(cerr), cerr)
		}

		return nil, classifyHelloError(cfg, err)
	}

	// The EHLO exchange above is cached on the client, so this is a local read.
	maxSize := int64(0)
	if size, ok := client.MaxMessageSize(); ok && size > 0 {
		maxSize = int64(size)
	}

	return &session{client: client, conn: raw, maxSize: maxSize, release: release}, nil
}

// dial opens one connection in cfg.Security mode. Implicit TLS is upgraded by
// netguard; plaintext and STARTTLS modes dial a vetted socket and let go-smtp
// own the protocol dialogue (see handshake).
func (d *dialer) dial(ctx context.Context, cfg Config) (net.Conn, error) {
	switch cfg.Security {
	case SecurityTLS:
		return d.conn.DialTLS(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	case SecurityStartTLS, SecurityNone:
		return d.conn.DialVetted(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	default:
		return nil, fail(StageDial, ErrTransport, fmt.Errorf("unknown security mode %q", cfg.Security))
	}
}

// handshake builds the go-smtp client that owns the dialogue, upgrading the
// socket for STARTTLS. Every mode keeps go-smtp as the only party reading the
// server's replies: the greeting is consumed exactly once, by the built client,
// whether or not the connection is upgraded (a second reader would wait for a
// greeting SMTP never re-sends after STARTTLS).
func (d *dialer) handshake(cfg Config, raw net.Conn) (*smtp.Client, error) {
	if cfg.Security == SecurityStartTLS {
		return d.startTLS(cfg, raw)
	}

	client := smtp.NewClient(raw)
	// Set the library deadlines before the greeting is read, so a wedged server
	// is bounded by our timeout rather than go-smtp's five-minute default.
	client.CommandTimeout = commandTimeout
	client.SubmissionTimeout = commandTimeout

	return client, nil
}

// startTLS lets go-smtp greet, EHLO, confirm STARTTLS and upgrade the same socket
// with netguard's verified TLS config (certificate checked, TLS 1.2 floor).
// Because go-smtp reads the greeting and issues the EHLO before the upgrade, its
// post-upgrade EHLO reuses that greeting state instead of waiting for a second
// one. AUTH is written only by Submit, after the upgrade, so no credential
// touches the plaintext connection (SPEC §6.1, P2). A server that does not offer
// STARTTLS fails here with ErrNoSTARTTLS. The ctx watcher installed by Open
// closes the socket if the caller's budget ends during the greeting.
func (d *dialer) startTLS(cfg Config, raw net.Conn) (*smtp.Client, error) {
	client, err := smtp.NewClientStartTLS(raw, d.conn.TLSConfig(cfg.Host))
	if err != nil {
		return nil, classifyStartTLSError(err)
	}

	// The dialogue is complete; bound the commands Submit sends from here on.
	client.CommandTimeout = commandTimeout
	client.SubmissionTimeout = commandTimeout

	return client, nil
}

// startTLSNotsupported is the message go-smtp's initStartTLS returns when the
// server does not advertise the upgrade. The library exports no sentinel for it,
// so the text is the only hook; it is matched exactly rather than by the bare
// word "STARTTLS", which a transport error can also mention.
const startTLSNotsupported = "server doesn't support STARTTLS"

// classifyStartTLSError maps a failed STARTTLS open. A server that does not offer
// the upgrade (no STARTTLS advertised, or a 5xx/454 reply to the command) is
// ErrNoSTARTTLS at the starttls stage; every other failure is classified by what
// it is: a deadline is ErrTimeout, a non-SMTP banner ErrProtocol (a port or mode
// mismatch), a refused greeting or EHLO ErrTransport with the reply code, and a
// dropped socket ErrTransport. All happen before the upgrade, so the stage is the
// greeting.
func classifyStartTLSError(err error) error {
	if strings.Contains(err.Error(), startTLSNotsupported) {
		return fail(StageStartTLS, ErrNoSTARTTLS, err)
	}

	var smtpErr *smtp.SMTPError
	if errors.As(err, &smtpErr) && (smtpErr.Code == 454 || smtpErr.Code == 500 || smtpErr.Code == 502) {
		return fail(StageStartTLS, ErrNoSTARTTLS, err)
	}

	if isReply(err) {
		return fail(StageGreeting, ErrTransport, err)
	}

	return fail(StageGreeting, classifyTransport(err), err)
}

// helloStage is the stage the forced EHLO belongs to: after a STARTTLS upgrade it
// is where go-smtp runs the TLS handshake, so a failure there is the tls stage;
// otherwise it is the greeting.
func helloStage(cfg Config) Stage {
	if cfg.Security == SecurityStartTLS {
		return StageTLS
	}

	return StageGreeting
}

// classifyHelloError maps a failed forced EHLO. A server refusal is a reply at the
// greeting (or ehlo) stage; any other failure after a STARTTLS upgrade is the TLS
// handshake go-smtp deferred to this command, so a certificate the trust pool
// rejects or a name mismatch is ErrTLS rather than an anonymous transport error.
func classifyHelloError(cfg Config, err error) error {
	if isReply(err) {
		stage := StageGreeting
		if cfg.Security == SecurityStartTLS {
			stage = StageEHLO
		}

		return fail(stage, ErrTransport, err)
	}

	kind := classifyTransport(err)

	if cfg.Security == SecurityStartTLS && kind == ErrTransport {
		// The only network exchange after the upgrade is the handshake itself, so a
		// failure that is not a deadline is a TLS failure the server ended abruptly.
		kind = ErrTLS
	}

	return fail(helloStage(cfg), kind, err)
}

// ctxKind classifies a caller-context error: a deadline is ErrTimeout, a cancel
// is the bare cause (a shutdown, not a server fault).
func ctxKind(err error) error {
	if errors.Is(err, context.DeadlineExceeded) {
		return ErrTimeout
	}

	return nil
}

// classifyDialError maps a failed dial. netguard's certificate and handshake
// sentinels are the tls stage; a guard refusal, a failed connect or a name that
// would not resolve is ErrUnreachable (a connect timeout is ErrTimeout); a
// caller deadline is reported as the deadline.
func classifyDialError(ctx context.Context, err error) error {
	if cerr := doneError(ctx); cerr != nil {
		return fail(StageDial, ctxKind(cerr), errors.Join(cerr, err))
	}

	switch {
	case errors.Is(err, netguard.ErrCertificate):
		return fail(StageTLS, ErrCertificate, err)
	case errors.Is(err, netguard.ErrHandshake):
		return fail(StageTLS, ErrTLS, err)
	case errors.Is(err, netguard.ErrRefused):
		return fail(StageDial, ErrBlocked, err)
	case isTimeout(err):
		return fail(StageDial, ErrTimeout, err)
	default:
		return fail(StageDial, ErrUnreachable, err)
	}
}

// doneError reports ctx's error when it is already done, without blocking. It is
// a non-blocking select rather than ctx.Err() because a clockwork fake context's
// Err() blocks until cancellation, which a test driving time would deadlock on.
func doneError(ctx context.Context) error {
	select {
	case <-ctx.Done():
		return ctx.Err()
	default:
		return nil
	}
}

// watchContext closes conn when ctx is done, so an in-flight command read
// unblocks instead of hanging. The returned release stops the watcher and is
// safe to call once, from Close.
func watchContext(ctx context.Context, conn net.Conn) func() {
	if ctx.Done() == nil {
		return func() {}
	}

	stop := make(chan struct{})
	done := make(chan struct{})

	go func() {
		defer close(done)

		select {
		case <-ctx.Done():
			_ = conn.Close()
		case <-stop:
		}
	}()

	return func() {
		close(stop)
		<-done
	}
}

// session is one live go-smtp client plus the connection it owns.
type session struct {
	client  *smtp.Client
	conn    net.Conn
	maxSize int64
	release func()
}

// MaxSize returns the advertised SIZE limit in bytes, or 0 for unlimited.
func (s *session) MaxSize() int64 { return s.maxSize }

// Submit runs one transaction: optional AUTH, MAIL FROM, one RCPT TO per
// recipient, then DATA. A refusal at any step returns an *Error naming the stage
// and wrapping a sentinel, and transmits no message body (SPEC §12.3).
func (s *session) Submit(ctx context.Context, sub Submission) error {
	err := s.submit(ctx, sub)
	if err == nil {
		return nil
	}

	// The context watcher closes the socket when ctx ends, which surfaces from
	// go-smtp as a read on a closed connection. That is the caller's deadline or
	// cancel, not a transport fault, so report it as such at the same stage.
	var serr *Error

	if cerr := doneError(ctx); cerr != nil && errors.As(err, &serr) && serr.Code == 0 && serr.Err != nil {
		return fail(serr.Stage, ctxKind(cerr), errors.Join(cerr, serr.Err))
	}

	return err
}

// submit is Submit's transaction.
func (s *session) submit(ctx context.Context, sub Submission) error {
	if err := doneError(ctx); err != nil {
		return fail(StageAuth, ctxKind(err), err)
	}

	if sub.Auth {
		if err := s.authenticate(sub); err != nil {
			return err
		}
	}

	// Bound the wire message before MAIL FROM when the server advertised SIZE; a
	// local refusal is safer than a body the server would discard.
	if s.maxSize > 0 && int64(len(sub.Raw)) > s.maxSize {
		return fail(StageMailFrom, ErrTooLarge, nil)
	}

	opts := &smtp.MailOptions{Size: int64(len(sub.Raw))}
	if err := s.client.Mail(sub.From, opts); err != nil {
		return classifyMailError(err)
	}

	for _, rcpt := range sub.To {
		if err := s.client.Rcpt(rcpt, nil); err != nil {
			return classifyRecipientError(err)
		}
	}

	if err := doneError(ctx); err != nil {
		return fail(StageData, ctxKind(err), err)
	}

	w, err := s.client.Data()
	if err != nil {
		return classifyDataError(err)
	}

	if _, err := w.Write(sub.Raw); err != nil {
		return fail(StageData, classifyTransport(err), err)
	}

	if err := w.Close(); err != nil {
		return classifyDataError(err)
	}

	// QUIT is best-effort: the message is accepted once DATA's final reply is
	// 250, and a QUIT failure must not turn a delivered message into a failure.
	_ = s.client.Quit()

	return nil
}

// authenticate logs in with PLAIN when the server offers it, else LOGIN. A
// refusal is ErrAuthFailed; a missing AUTH capability is ErrNoAuth. Neither ever
// touches the session (SPEC §5.6, §18). Any reply to AUTH is a refusal, 4xx
// included: go-smtp's own server answers a wrong password with 454 4.7.0, so the
// reply class cannot tell a bad credential from a busy server.
func (s *session) authenticate(sub Submission) error {
	var auth sasl.Client

	switch {
	case s.client.SupportsAuth("PLAIN"):
		auth = sasl.NewPlainClient("", sub.Username, sub.Password)
	case s.client.SupportsAuth("LOGIN"):
		auth = sasl.NewLoginClient(sub.Username, sub.Password)
	default:
		return fail(StageAuth, ErrNoAuth, nil)
	}

	if err := s.client.Auth(auth); err != nil {
		var smtpErr *smtp.SMTPError
		if errors.As(err, &smtpErr) {
			return fail(StageAuth, ErrAuthFailed, err)
		}

		return fail(StageAuth, classifyTransport(err), err)
	}

	return nil
}

// Close quits best-effort, closes the socket and joins the context watcher. It
// is idempotent: go-smtp's Quit already closes the underlying text connection,
// so a second close of the raw socket is reported as nil rather than
// net.ErrClosed, keeping Session's "safe to call twice" promise. The QUIT is
// bounded by closeTimeout, so a server that goes quiet cannot hold Close.
func (s *session) Close() error {
	defer s.release()

	s.client.CommandTimeout = closeTimeout
	s.client.SubmissionTimeout = closeTimeout

	_ = s.client.Quit()

	if err := s.conn.Close(); err != nil && !errors.Is(err, net.ErrClosed) {
		return err
	}

	return nil
}

// classifyMailError maps a MAIL FROM refusal: a size response is ErrTooLarge, a
// permanent refusal is ErrSenderRefused (the account may not send as this
// address), a temporary refusal or a transport failure is classified by what it
// is.
func classifyMailError(err error) error {
	switch {
	case isSizeResponse(err):
		return fail(StageMailFrom, ErrTooLarge, err)
	case isPermanentReply(err):
		return fail(StageMailFrom, ErrSenderRefused, err)
	case isReply(err):
		return fail(StageMailFrom, ErrTransport, err)
	default:
		return fail(StageMailFrom, classifyTransport(err), err)
	}
}

// classifyRecipientError maps a RCPT TO refusal: a permanent refusal is
// ErrRecipientRefused, a temporary one (421, a greylist, a busy mailbox) is a
// transport failure the user can retry, and a transport failure is classified by
// what it is.
func classifyRecipientError(err error) error {
	switch {
	case isPermanentReply(err):
		return fail(StageRcptTo, ErrRecipientRefused, err)
	case isReply(err):
		return fail(StageRcptTo, ErrTransport, err)
	default:
		return fail(StageRcptTo, classifyTransport(err), err)
	}
}

// classifyDataError maps a DATA failure: a size response is ErrTooLarge, a
// permanent refusal of the body is ErrMessageRefused (spam or policy), and a
// temporary refusal or dropped connection is classified by what it is.
func classifyDataError(err error) error {
	switch {
	case isSizeResponse(err):
		return fail(StageData, ErrTooLarge, err)
	case isPermanentReply(err):
		return fail(StageData, ErrMessageRefused, err)
	case isReply(err):
		return fail(StageData, ErrTransport, err)
	default:
		return fail(StageData, classifyTransport(err), err)
	}
}

// isPermanentReply reports a 5xx reply.
func isPermanentReply(err error) bool {
	var smtpErr *smtp.SMTPError

	return errors.As(err, &smtpErr) && smtpErr.Code/100 == 5
}

// isSizeResponse reports whether err is an SMTP 552 (message too large) reply.
func isSizeResponse(err error) bool {
	var smtpErr *smtp.SMTPError
	if errors.As(err, &smtpErr) {
		return smtpErr.Code == 552
	}

	return false
}
