package worker

import (
	"context"
	"errors"
	"log/slog"
	"regexp"
	"strconv"
	"strings"
	"unicode"
	"unicode/utf8"

	"velo/internal/events"
	"velo/internal/smtpc"
)

// This file is the one table that classifies a failed submission (velo-5dw, SPEC
// §12.3, §18). A refused send used to publish a generic event and log nothing, so
// neither the user nor the operator could tell a wrong sending password from an
// unreachable server. Now each failure is classified once, in submit, where the
// credentials are still in scope to redact, and that one classification drives
// both the safe toast text the SPA shows and the structured log line the operator
// reads. The server's own reply text reaches only the log, and only after
// sanitizing (P2).

// Safe failure texts the worker publishes (P2: the server's own text never
// forwards). The SPA's catalogue carries the same wording keyed by code, so the
// text here is what a client with no entry for a code shows.
const (
	sendFailedGeneric     = "The mail server couldn't send this message. It's still in Drafts."
	sendFailedAuth        = "Sending is blocked: the mail server refused your sending login. Check your sending username and password. It's still in Drafts."
	sendFailedTooLarge    = "This message is too large for the mail server. It's still in Drafts."
	sendFailedUnreachable = "Couldn't reach the sending server. Check your connection and the server settings. It's still in Drafts."
	sendFailedTLS         = "Couldn't make a secure connection to the sending server. Check its port and security settings. It's still in Drafts."
	sendFailedTimeout     = "The sending server took too long to respond. Try again in a moment. It's still in Drafts."
	sendFailedRecipient   = "The mail server rejected a recipient. Check the addresses and try again. It's still in Drafts."
	sendFailedSender      = "The mail server won't send from this address. It's still in Drafts."
	sendFailedRejected    = "The mail server rejected this message. It's still in Drafts."
	sendFailedIdentity    = "Sending is blocked: the mail server refused your sending identity. Check your sending address in Settings. It's still in Drafts."
)

// The fine-grained reasons a send failed. They are logged, never published: the
// published vocabulary is the smaller events.SendFailure* code set.
const (
	reasonAuthRejected           = "auth_rejected"
	reasonAuthUnavailable        = "auth_unavailable"
	reasonCredentialsUnavailable = "credentials_unavailable"
	reasonTooLarge               = "too_large"
	reasonNoSTARTTLS             = "no_starttls"
	reasonCertificate            = "certificate"
	reasonTLSHandshake           = "tls_handshake"
	reasonBlocked                = "blocked_by_policy"
	reasonUnreachable            = "unreachable"
	reasonTimeout                = "timeout"
	reasonRecipientRejected      = "recipient_rejected"
	reasonSenderRejected         = "sender_rejected"
	reasonPolicyDenied           = "policy_denied"
	reasonMessageRejected        = "message_rejected"
	reasonIdentityRejected       = "identity_rejected"
	reasonProtocol               = "protocol"
	reasonServerError            = "server_error"
	reasonCanceled               = "canceled"
	reasonNotConfigured          = "not_configured"
	reasonUnknown                = "unknown"
)

// stageCredentials and stageSubmit are the stages the worker itself reports: the
// lookup of the sending credentials (before any dial) and a failure that carries
// no smtpc stage.
const (
	stageCredentials = "credentials"
	stageSubmit      = "submit"
)

// maxSendDetail bounds the sanitized server text one log line carries.
const maxSendDetail = 200

// Sentinels submit returns for failures that never reached the server.
var (
	// errCredentialsUnavailable reports that the sending password could not be
	// read (the vault would not open it, or the session carries no reader).
	errCredentialsUnavailable = errors.New("worker: sending credentials unavailable")
	// errNoSMTPDialer reports a worker built without a submission dialer.
	errNoSMTPDialer = errors.New("worker: no smtp dialer configured")
)

// sendFailure is one classified submission failure. It is an error so it can
// travel through sendOutcome.err and still answer errors.Is for the smtpc
// sentinels it wraps.
type sendFailure struct {
	// Code is the closed events.SendFailure* code the SPA selects its wording from.
	Code string
	// Reason is the finer, log-only reason.
	Reason string
	// Message is the safe text the event carries.
	Message string
	// Stage is the step of the dialogue the failure happened in.
	Stage string
	// SMTPCode and Enhanced are the server's reply codes, when it refused a command.
	SMTPCode int
	Enhanced string
	// Detail is the sanitized cause text: no secrets, no addresses, bounded.
	Detail string
	// Level is the slog level the failure logs at: Warn for a failure the user or
	// operator can act on, Error for one that is a bug or a broken deployment.
	Level slog.Level
	// Size and Limit are the wire size and the server's SIZE limit for a too-large
	// refusal, or 0.
	Size, Limit int64

	err error
}

// Error renders the structural error, with no server text.
func (f *sendFailure) Error() string {
	if f.err == nil {
		return "worker: send failed: " + f.Reason
	}

	return f.err.Error()
}

// Unwrap exposes the underlying error so errors.Is reaches the smtpc sentinels.
func (f *sendFailure) Unwrap() error { return f.err }

// classifySendFailure classifies err into the code, reason and safe text, and
// sanitizes its cause text with secrets redacted. It is total: any error,
// including one that is not an *smtpc.Error, yields a failure.
func classifySendFailure(err error, secrets []string) *sendFailure {
	var already *sendFailure
	if errors.As(err, &already) {
		return already
	}

	f := &sendFailure{err: err, Stage: stageSubmit, Level: slog.LevelWarn}

	var serr *smtpc.Error
	if errors.As(err, &serr) {
		f.Stage = string(serr.Stage)
		f.SMTPCode = serr.Code
		f.Enhanced = serr.Enhanced
		f.Detail = sanitizeSendDetail(serr, secrets)
	}

	switch {
	case errors.Is(err, errCredentialsUnavailable):
		f.Stage = stageCredentials
		f.set(events.SendFailureAuth, reasonCredentialsUnavailable, sendFailedAuth)
		f.Level = slog.LevelError
	case errors.Is(err, errNoSMTPDialer):
		f.set(events.SendFailureGeneric, reasonNotConfigured, sendFailedGeneric)
		f.Level = slog.LevelError
	case errors.Is(err, smtpc.ErrAuthFailed):
		f.set(events.SendFailureAuth, reasonAuthRejected, sendFailedAuth)
	case errors.Is(err, smtpc.ErrNoAuth):
		f.set(events.SendFailureGeneric, reasonAuthUnavailable, sendFailedGeneric)
	case errors.Is(err, smtpc.ErrTooLarge):
		f.set(events.SendFailureTooLarge, reasonTooLarge, sendFailedTooLarge)
	case errors.Is(err, smtpc.ErrNoSTARTTLS):
		f.set(events.SendFailureTLS, reasonNoSTARTTLS, sendFailedTLS)
	case errors.Is(err, smtpc.ErrCertificate):
		f.set(events.SendFailureTLS, reasonCertificate, sendFailedTLS)
	case errors.Is(err, smtpc.ErrTLS):
		f.set(events.SendFailureTLS, reasonTLSHandshake, sendFailedTLS)
	case errors.Is(err, smtpc.ErrBlocked):
		f.set(events.SendFailureUnreachable, reasonBlocked, sendFailedUnreachable)
	case errors.Is(err, smtpc.ErrUnreachable):
		f.set(events.SendFailureUnreachable, reasonUnreachable, sendFailedUnreachable)
	case errors.Is(err, smtpc.ErrTimeout), errors.Is(err, context.DeadlineExceeded):
		f.set(events.SendFailureTimeout, reasonTimeout, sendFailedTimeout)
	case errors.Is(err, smtpc.ErrRecipientRefused):
		f.set(events.SendFailureRecipient, refusalReason(f, reasonRecipientRejected), sendFailedRecipient)
	case errors.Is(err, smtpc.ErrSenderRefused):
		f.set(events.SendFailureSender, refusalReason(f, reasonSenderRejected), sendFailedSender)
	case errors.Is(err, smtpc.ErrMessageRefused) && isIdentityRefusal(serr):
		f.set(events.SendFailureIdentity, reasonIdentityRejected, sendFailedIdentity)
	case errors.Is(err, smtpc.ErrMessageRefused):
		f.set(events.SendFailureRejected, reasonMessageRejected, sendFailedRejected)
	case errors.Is(err, smtpc.ErrProtocol):
		f.set(events.SendFailureGeneric, reasonProtocol, sendFailedGeneric)
	case errors.Is(err, context.Canceled):
		f.set(events.SendFailureGeneric, reasonCanceled, sendFailedGeneric)
	case errors.Is(err, smtpc.ErrTransport):
		f.set(events.SendFailureGeneric, reasonServerError, sendFailedGeneric)
	default:
		// Not a submission error at all: a bug, so it logs loudly.
		f.set(events.SendFailureGeneric, reasonUnknown, sendFailedGeneric)
		f.Level = slog.LevelError
		f.Detail = sanitizeLogText(err.Error(), secrets)
	}

	return f
}

// classifySendFailureIn is classifySendFailure for a submission that ran under
// ctx: a cancel whose cause is a spent time budget (the shutdown flush's) is a
// timeout, not a user or shutdown cancel, so it reads as the sending server being
// too slow rather than as an anonymous cancellation.
func classifySendFailureIn(ctx context.Context, err error, secrets []string) *sendFailure {
	f := classifySendFailure(err, secrets)

	if f.Reason == reasonCanceled && errors.Is(context.Cause(ctx), errBudgetSpent) {
		f.set(events.SendFailureTimeout, reasonTimeout, sendFailedTimeout)
	}

	return f
}

// set records the published code, the logged reason and the safe text.
func (f *sendFailure) set(code, reason, message string) {
	f.Code, f.Reason, f.Message = code, reason, message
}

// refusalReason returns reason, or reasonPolicyDenied when the server refused with
// a 5.7.x enhanced status: a relay or policy denial, which the recipient or sender
// wording would misdescribe, so the log says what it was.
func refusalReason(f *sendFailure, reason string) string {
	if strings.HasPrefix(f.Enhanced, "5.7.") {
		return reasonPolicyDenied
	}

	return reason
}

// identityRefusalPattern is Amazon SES refusing the From identity at DATA. It is
// deliberately narrow: "not authorized" or "not verified" alone also appear in
// spam, DMARC, relay and unverified-recipient refusals, which the sending address
// cannot fix.
var identityRefusalPattern = regexp.MustCompile(
	`(?i)not authorized to perform\W+ses:Send(?:Raw)?Email\W+on resource\W+(?:arn:\S*:)?identity/`)

// isIdentityRefusal matches the raw reply, which never leaves this check.
func isIdentityRefusal(e *smtpc.Error) bool {
	return e != nil && identityRefusalPattern.MatchString(e.Detail())
}

// sanitizeSendDetail returns the cause text of an smtpc failure, safe to log. A
// refusal of MAIL FROM or RCPT TO carries only its reply codes: the server's text
// there names the address it refused, and the codes (5.1.1 no such user, 5.7.1
// policy) say what the operator needs.
func sanitizeSendDetail(e *smtpc.Error, secrets []string) string {
	if e.Stage == smtpc.StageMailFrom || e.Stage == smtpc.StageRcptTo {
		if e.Code != 0 {
			return ""
		}
	}

	return sanitizeLogText(e.Detail(), secrets)
}

// addrPattern matches an address-shaped token, so a server's echo of a recipient
// is replaced rather than logged (SPEC §16). Whitespace around the @ is tolerated
// (a server may wrap or space an address), and so is the full-width @.
var addrPattern = regexp.MustCompile(`<?[^\s<>"'(),;:@＠]*\s?[@＠]\s?[^\s<>"'(),;]+>?`)

// blobPattern matches a run of base64-looking characters, which is what an AUTH
// exchange echoes (the SASL initial response carries the login and password).
var blobPattern = regexp.MustCompile(`[A-Za-z0-9+/_-]{16,}={0,2}`)

// maxDecodePasses bounds repeated percent-decoding, so a doubly or triply encoded
// address (%2540) is still seen without unbounded work.
const maxDecodePasses = 3

// decodePercent decodes valid %XX escapes and leaves a malformed one as it is. It
// is best effort and never fails: the text is only ever redacted, not parsed.
func decodePercent(s string) string {
	for range maxDecodePasses {
		var b strings.Builder

		changed := false

		for i := 0; i < len(s); i++ {
			if s[i] == '%' && i+2 < len(s) && isHex(s[i+1]) && isHex(s[i+2]) {
				v, _ := strconv.ParseUint(s[i+1:i+3], 16, 8)
				b.WriteByte(byte(v))

				i += 2
				changed = true

				continue
			}

			b.WriteByte(s[i])
		}

		s = b.String()

		if !changed {
			break
		}
	}

	return strings.ToValidUTF8(s, "")
}

// isHex reports an ASCII hex digit.
func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// sanitizeLogText makes server or network text safe for a log line. Percent
// escapes are decoded first (so alice%40example.test is seen as an address), then
// control characters and runs of whitespace collapse to one space, every secret
// (the sending and IMAP usernames and the passwords) is replaced in both the raw
// and the decoded text, address-shaped tokens (split or not) and base64-looking
// blobs are replaced, and the result is bounded.
func sanitizeLogText(text string, secrets []string) string {
	text = redactSecrets(text, secrets)
	text = redactSecrets(decodePercent(text), secrets)

	text = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) || unicode.IsSpace(r) {
			return ' '
		}

		return r
	}, text)

	text = strings.Join(strings.Fields(text), " ")

	text = addrPattern.ReplaceAllString(text, "<addr>")
	text = blobPattern.ReplaceAllString(text, "<blob>")

	if utf8.RuneCountInString(text) > maxSendDetail {
		runes := []rune(text)
		text = string(runes[:maxSendDetail]) + "…"
	}

	return text
}

// redactSecrets replaces every non-empty secret in text.
func redactSecrets(text string, secrets []string) string {
	for _, secret := range secrets {
		if secret != "" {
			text = strings.ReplaceAll(text, secret, "<redacted>")
		}
	}

	return text
}
