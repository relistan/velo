package smtpc

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"net"
	"net/textproto"
	"os"
	"strconv"

	smtp "github.com/emersion/go-smtp"
)

// Stage names the step of the SMTP dialogue a failure happened in. It is a
// closed vocabulary the worker logs as the `stage` field (SPEC §18, velo-5dw), so
// an operator can tell a refused connection from a refused recipient.
type Stage string

const (
	// StageDial is the TCP connect, including the network guard's refusal and name
	// resolution.
	StageDial Stage = "dial"
	// StageTLS is a TLS handshake: implicit TLS on connect, or the upgrade after
	// STARTTLS (go-smtp runs that handshake lazily, on the first command after).
	StageTLS Stage = "tls"
	// StageGreeting is the server banner and the first EHLO.
	StageGreeting Stage = "greeting"
	// StageStartTLS is the STARTTLS command itself.
	StageStartTLS Stage = "starttls"
	// StageEHLO is the EHLO that follows a completed upgrade.
	StageEHLO Stage = "ehlo"
	// StageAuth is AUTH, or the absence of an AUTH capability.
	StageAuth Stage = "auth"
	// StageMailFrom is MAIL FROM.
	StageMailFrom Stage = "mail_from"
	// StageRcptTo is RCPT TO.
	StageRcptTo Stage = "rcpt_to"
	// StageData is DATA, the message body and its final reply.
	StageData Stage = "data"
)

// Kinds beyond the sentinels in smtpc.go. Each wraps ErrTransport so a caller
// that only distinguishes the older sentinels still sees "a transport failure".
var (
	// ErrUnreachable reports that no connection could be made: the host would not
	// resolve, the TCP connect failed, or the network guard refused the address.
	ErrUnreachable = fmt.Errorf("server unreachable: %w", ErrTransport)
	// ErrTLS reports a TLS failure: a certificate the trust pool rejects, a name
	// mismatch or a handshake the server would not complete.
	ErrTLS = fmt.Errorf("tls failure: %w", ErrTransport)
	// ErrCertificate is the TLS failure whose cause is the server's certificate: an
	// unknown authority, a name mismatch or an invalid chain.
	ErrCertificate = fmt.Errorf("certificate rejected: %w", ErrTLS)
	// ErrBlocked is the unreachable case where the network guard refused the
	// address (a custom server on a private network, a port outside the allowed
	// list, SPEC §6.3), so nothing was dialed.
	ErrBlocked = fmt.Errorf("blocked by network policy: %w", ErrUnreachable)
	// ErrTimeout reports that the server, or the caller's budget, ran out of time.
	ErrTimeout = fmt.Errorf("timed out: %w", ErrTransport)
	// ErrSenderRefused reports that the server refused MAIL FROM.
	ErrSenderRefused = fmt.Errorf("sender refused: %w", ErrTransport)
	// ErrMessageRefused reports that the server refused the message body at DATA
	// for a reason other than its size.
	ErrMessageRefused = fmt.Errorf("message refused: %w", ErrTransport)
	// ErrProtocol reports a reply that is not SMTP at all, typically a port or
	// security-mode mismatch (TLS spoken to a plaintext port or the reverse).
	ErrProtocol = fmt.Errorf("protocol error: %w", ErrTransport)
)

// Error is the one failure type Open and Submit return. It carries the stage the
// failure happened in, the SMTP reply code when the server refused a command, and
// the underlying cause, while errors.Is still reaches the sentinels (Kind) and the
// cause (a netguard sentinel, context.DeadlineExceeded), so the worker keeps a
// single classification table (SPEC §12.3, §18).
//
// Error() never contains the server's own reply text: that text can name an
// address or an internal host, so it is reachable only through Detail, which the
// worker sanitizes before it logs it (P2).
type Error struct {
	Stage Stage
	// Kind is one of the package sentinels, or nil when only the cause classifies
	// the failure (a netguard sentinel).
	Kind error
	// Code is the SMTP reply code of a refused command, or 0.
	Code int
	// Enhanced is the enhanced status code of that reply ("5.7.1"), or "".
	Enhanced string
	// Err is the underlying cause. It may carry server text; see Detail.
	Err error
}

// Error renders the stage and kind with no server text.
func (e *Error) Error() string {
	msg := "smtpc: " + string(e.Stage) + ": "

	// Only the kind is rendered. The cause can carry the server's text or an
	// address, so it stays in Detail, where the worker sanitizes it.
	if e.Kind != nil {
		msg += e.Kind.Error()
	} else {
		msg += "failed"
	}

	if e.Code != 0 {
		msg += " (" + strconv.Itoa(e.Code)
		if e.Enhanced != "" {
			msg += " " + e.Enhanced
		}

		msg += ")"
	}

	return msg
}

// Unwrap exposes the kind and the cause to errors.Is and errors.As.
func (e *Error) Unwrap() []error {
	out := make([]error, 0, 2)

	if e.Kind != nil {
		out = append(out, e.Kind)
	}

	if e.Err != nil {
		out = append(out, e.Err)
	}

	return out
}

// Detail returns the underlying cause's text, which for a refused command is the
// server's own reply. It is for the worker's log line after sanitizing, never
// for a user.
func (e *Error) Detail() string {
	if e.Err == nil {
		return ""
	}

	return e.Err.Error()
}

// fail builds an *Error for stage, lifting the reply code out of cause when the
// server refused a command.
func fail(stage Stage, kind, cause error) *Error {
	e := &Error{Stage: stage, Kind: kind, Err: cause}

	var smtpErr *smtp.SMTPError
	if errors.As(cause, &smtpErr) {
		e.Code = smtpErr.Code
		e.Enhanced = enhancedString(smtpErr.EnhancedCode)
	}

	return e
}

// enhancedString renders an enhanced status code, or "" when the reply had none.
func enhancedString(c smtp.EnhancedCode) string {
	if c[0] <= 0 {
		return ""
	}

	return strconv.Itoa(c[0]) + "." + strconv.Itoa(c[1]) + "." + strconv.Itoa(c[2])
}

// isReply reports whether err is a server reply to a command, as opposed to a
// transport failure.
func isReply(err error) bool {
	var smtpErr *smtp.SMTPError

	return errors.As(err, &smtpErr)
}

// isTimeout reports a deadline, the caller's or the socket's.
func isTimeout(err error) bool {
	if errors.Is(err, context.DeadlineExceeded) || errors.Is(err, os.ErrDeadlineExceeded) {
		return true
	}

	var netErr net.Error

	return errors.As(err, &netErr) && netErr.Timeout()
}

// isCertError reports a failure of the server's certificate: an unknown
// authority, a name mismatch or an invalid chain.
func isCertError(err error) bool {
	var (
		unknownAuthority x509.UnknownAuthorityError
		hostname         x509.HostnameError
		invalid          x509.CertificateInvalidError
		verify           *tls.CertificateVerificationError
	)

	return errors.As(err, &unknownAuthority) || errors.As(err, &hostname) || errors.As(err, &invalid) ||
		errors.As(err, &verify)
}

// isTLSError reports a certificate or TLS-handshake failure.
func isTLSError(err error) bool {
	var (
		record tls.RecordHeaderError
		alert  tls.AlertError
	)

	return isCertError(err) || errors.As(err, &record) || errors.As(err, &alert)
}

// isProtocolError reports a reply that is not SMTP.
func isProtocolError(err error) bool {
	var protoErr textproto.ProtocolError

	return errors.As(err, &protoErr)
}

// classifyTransport maps a failure that is not a server reply: a deadline is
// ErrTimeout, a TLS error ErrTLS, a non-SMTP reply ErrProtocol and anything else
// ErrTransport.
func classifyTransport(err error) error {
	switch {
	case isTimeout(err):
		return ErrTimeout
	case isCertError(err):
		return ErrCertificate
	case isTLSError(err):
		return ErrTLS
	case isProtocolError(err):
		return ErrProtocol
	default:
		return ErrTransport
	}
}
