// Package smtpc is Velo's thin wrapper over go-smtp and go-sasl (SPEC §12.3,
// §6.1): the one package that imports the SMTP submission library, as imapc is
// for go-imap. It dials through the network guard in the configured mode (implicit
// TLS, or a plaintext connection upgraded with STARTTLS before a byte of
// authentication is written), reads EHLO for the server's SIZE limit, optionally
// authenticates, and performs exactly one transaction on a fresh connection.
//
// The package never logs, never stores a credential and never forwards a mail
// server's own text to the user: every failure is an *Error that names the stage
// it happened in and wraps one of the sentinels here (and, for a dial, the
// netguard sentinel), so the worker owns both the user-facing message and the
// log line (P2, TESTING.md §8.2, SPEC §18).
package smtpc

import (
	"context"
	"errors"
	"strconv"
)

// Security is a submission connection's transport mode (SPEC §6.1). The values
// match imapc.Security so a stored user row records both with one vocabulary.
type Security string

const (
	// SecurityTLS is implicit TLS on connect (SMTP port 465).
	SecurityTLS Security = "tls"
	// SecurityStartTLS is a plaintext connection upgraded with STARTTLS (port
	// 587); authentication is never attempted before the upgrade.
	SecurityStartTLS Security = "starttls"
	// SecurityNone is plaintext, allowed only in dev on a loopback host (§4).
	SecurityNone Security = "none"
)

// Valid reports whether s is one of the three known modes.
func (s Security) Valid() bool {
	return s == SecurityTLS || s == SecurityStartTLS || s == SecurityNone
}

// Config is one SMTP endpoint to dial. Trusted marks the operator's default
// server: it skips the network guard's host/port/address checks but is still
// certificate-verified (SPEC §6.3). A user-entered server is always untrusted.
type Config struct {
	Host     string
	Port     int
	Security Security
	Trusted  bool
}

// Addr renders the endpoint as host:port for diagnostics that never reach the
// user.
func (c Config) Addr() string {
	return c.Host + ":" + strconv.Itoa(c.Port)
}

// Submission is one SMTP transaction: the envelope, the raw RFC 5322 message
// (without Bcc when it is the wire copy) and, when Auth is set, the credentials
// to authenticate with. Auth is false for a trusted internal relay that takes no
// credentials (SPEC §4, smtp.auth = false).
type Submission struct {
	Auth     bool
	Username string
	Password string
	From     string
	To       []string
	Raw      []byte
}

// Session is one open submission connection. The caller reads the advertised
// SIZE limit after the greeting, decides whether the built message fits, and
// then submits once. Close releases the connection; it is safe to call twice.
type Session interface {
	// MaxSize returns the server's advertised SIZE limit in bytes, or 0 when
	// the server did not advertise one (unlimited).
	MaxSize() int64
	// Submit runs MAIL FROM, RCPT TO for every recipient and DATA, in that
	// order. A refusal at any step sends no message body.
	Submit(ctx context.Context, sub Submission) error
	// Close closes the connection and its underlying socket.
	Close() error
}

// Dialer opens one submission connection. cmd/velo injects the real dialer; the
// unit tier injects smtpctest.FakeSMTP, so the whole boundary is replaceable.
type Dialer interface {
	Open(ctx context.Context, cfg Config) (Session, error)
}

// Sentinels. Every user-facing failure is one of these (or a netguard sentinel
// passed through unchanged), so the worker owns exactly one classification
// table for send failures.
var (
	// ErrAuthFailed reports that the server refused the submission credentials.
	// It blocks sending only and never signs the user out (SPEC §5.6, §18).
	ErrAuthFailed = errors.New("smtpc: authentication failed")
	// ErrRecipientRefused reports that the server refused at least one RCPT TO.
	// Nothing was transmitted (SPEC §12.3).
	ErrRecipientRefused = errors.New("smtpc: recipient refused")
	// ErrTooLarge reports that the server refused the message for its size.
	ErrTooLarge = errors.New("smtpc: message too large")
	// ErrNoSTARTTLS reports that STARTTLS was required but the server did not
	// offer it. Nothing is authenticated on the plaintext connection.
	ErrNoSTARTTLS = errors.New("smtpc: server does not support STARTTLS")
	// ErrNoAuth reports that authentication was required but the server does not
	// advertise AUTH. It blocks sending and keeps the draft.
	ErrNoAuth = errors.New("smtpc: server does not support authentication")
	// ErrTransport reports every other failure: an unreachable server, a
	// protocol error, a refused MAIL FROM.
	ErrTransport = errors.New("smtpc: submission failed")
)
