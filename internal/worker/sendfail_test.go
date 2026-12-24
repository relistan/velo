package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"testing"
	"time"

	"velo/internal/events"
	"velo/internal/smtpc"
	"velo/internal/smtpc/smtpctest"
	"velo/internal/testsupport"
)

// The send-failure tests (velo-5dw). A refused send used to publish one generic
// event and log nothing. These prove each failure is classified once, that the
// classification drives both the event the SPA shows and one structured log line
// the operator reads, and that the line never carries a secret, an address or the
// message (SPEC §16, §18).

// sendFailedLog returns the one "send failed" record the harness logged.
func sendFailedLog(t *testing.T, h *harness) testsupport.Entry {
	t.Helper()

	var found []testsupport.Entry

	for _, e := range h.handler.Entries() {
		if e.Message == "worker: send failed" {
			found = append(found, e)
		}
	}

	if len(found) != 1 {
		t.Fatalf("logged %d \"worker: send failed\" records, want 1\n%s", len(found), h.handler.Text())
	}

	return found[0]
}

// assertNoLeak fails if anything the harness logged carries a secret, an address
// or message content.
func assertNoLeak(t *testing.T, h *harness) {
	t.Helper()

	text := h.handler.Text()

	for _, leak := range []string{
		"canary-password", h.key.Username, sendAddr("bob"), sendAddr("ann"),
		"Hello Bob", "Sending soon",
	} {
		if strings.Contains(text, leak) {
			t.Errorf("log carries %q:\n%s", leak, text)
		}
	}
}

// tlsStarter configures the harness for a STARTTLS endpoint, which the fake
// refuses unless it advertises the upgrade.
func submissionEndpoint(h *harness, security smtpc.Security) {
	port := 465
	if security == smtpc.SecurityStartTLS {
		port = 587
	}

	h.smtp = smtpc.Config{Host: "smtp.example.test", Port: port, Security: security}
}

// failureCase is one way a send can fail and what it must become.
type failureCase struct {
	name string
	// setup runs before the worker starts; after runs once it is up.
	setup    func(h *harness, smtp *smtpctest.FakeSMTP)
	after    func(h *harness)
	security smtpc.Security
	code     string
	message  string
	reason   string
	stage    string
	level    slog.Level
	// attrs are further log attributes that must be present.
	attrs map[string]string
}

// reply builds a refusal as smtpc reports it, with server text that holds the
// things a log must never carry.
func reply(stage smtpc.Stage, kind error, code int, enhanced string) error {
	return &smtpc.Error{
		Stage: stage, Kind: kind, Code: code, Enhanced: enhanced,
		Err: fmt.Errorf("SMTP error %d: %s no good for %s canary-password", code, enhanced, sendAddr("bob")),
	}
}

const sesIdentityRefusal = "Access denied: User `arn:aws:iam::123456789012:user/velo' is not authorized " +
	"to perform `ses:SendRawEmail' on resource `arn:aws:ses:us-east-1:123456789012:identity/example.test'"

func dataRefusal(text string) error {
	return &smtpc.Error{Stage: smtpc.StageData, Kind: smtpc.ErrMessageRefused, Code: 554, Err: errors.New(text)}
}

// Only an identity refusal may send the user to their sending address: every
// other 554 keeps the message wording.
func TestIdentityRefusalIsToldApartFromOtherDataRefusals(t *testing.T) {
	t.Parallel()

	for _, tc := range []struct{ name, text, code string }{
		{"ses with arns", sesIdentityRefusal, events.SendFailureIdentity},
		{
			"ses short form",
			"not authorized to perform ses:SendRawEmail on resource identity/example.test",
			events.SendFailureIdentity,
		},
		{
			"ses send email across lines",
			"is not authorized to perform ses:SendEmail\non resource identity/example.test",
			events.SendFailureIdentity,
		},
		{"spam", "Message rejected as spam", events.SendFailureRejected},
		{"dmarc", "Unauthenticated email is not accepted due to the domain's DMARC policy", events.SendFailureRejected},
		{"policy", "You are not authorized to send this content; identity checks failed", events.SendFailureRejected},
		{
			"ses unverified address, possibly a recipient",
			"Message rejected: Email address is not verified. The following identities failed the check: bob@example.test",
			events.SendFailureRejected,
		},
		{
			"ses configuration set",
			"not authorized to perform ses:SendRawEmail on resource arn:aws:ses:us-east-1:1:configuration-set/x",
			events.SendFailureRejected,
		},
	} {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := classifySendFailure(dataRefusal(tc.text), nil).Code; got != tc.code {
				t.Errorf("code = %q, want %q", got, tc.code)
			}
		})
	}
}

// TestSendFailureIsClassifiedLoggedAndPublished drives a failure at every stage of
// the dialogue through the worker with a fake SMTP server and asserts the event
// code and text the SPA gets and the slog record the operator gets.
func TestSendFailureIsClassifiedLoggedAndPublished(t *testing.T) {
	t.Parallel()

	cases := []failureCase{
		{
			name:     "dial refused",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.FailAt(smtpc.StageDial, smtpc.ErrUnreachable) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureUnreachable, message: sendFailedUnreachable,
			reason: reasonUnreachable, stage: "dial", level: slog.LevelWarn,
		},
		{
			name:     "dial blocked by network policy",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.FailAt(smtpc.StageDial, smtpc.ErrBlocked) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureUnreachable, message: sendFailedUnreachable,
			reason: reasonBlocked, stage: "dial", level: slog.LevelWarn,
		},
		{
			name:     "certificate rejected",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.FailAt(smtpc.StageTLS, smtpc.ErrCertificate) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureTLS, message: sendFailedTLS,
			reason: reasonCertificate, stage: "tls", level: slog.LevelWarn,
		},
		{
			name:     "tls handshake failed",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.FailAt(smtpc.StageTLS, smtpc.ErrTLS) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureTLS, message: sendFailedTLS,
			reason: reasonTLSHandshake, stage: "tls", level: slog.LevelWarn,
		},
		{
			name:     "starttls not offered",
			setup:    func(*harness, *smtpctest.FakeSMTP) {},
			security: smtpc.SecurityStartTLS,
			code:     events.SendFailureTLS, message: sendFailedTLS,
			reason: reasonNoSTARTTLS, stage: "starttls", level: slog.LevelWarn,
			attrs: map[string]string{"security": "starttls", "port": "587"},
		},
		{
			name:     "greeting times out",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.FailAt(smtpc.StageGreeting, smtpc.ErrTimeout) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureTimeout, message: sendFailedTimeout,
			reason: reasonTimeout, stage: "greeting", level: slog.LevelWarn,
		},
		{
			name: "deadline during data",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageData, &smtpc.Error{Stage: smtpc.StageData, Err: context.DeadlineExceeded})
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureTimeout, message: sendFailedTimeout,
			reason: reasonTimeout, stage: "data", level: slog.LevelWarn,
		},
		{
			name:     "protocol mismatch",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.FailAt(smtpc.StageGreeting, smtpc.ErrProtocol) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureGeneric, message: sendFailedGeneric,
			reason: reasonProtocol, stage: "greeting", level: slog.LevelWarn,
		},
		{
			name:     "login refused",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.SetRefuseAuth(true) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureAuth, message: sendFailedAuth,
			reason: reasonAuthRejected, stage: "auth", level: slog.LevelWarn,
		},
		{
			name: "login refused with the server's reply",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageAuth, reply(smtpc.StageAuth, smtpc.ErrAuthFailed, 535, "5.7.8"))
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureAuth, message: sendFailedAuth,
			reason: reasonAuthRejected, stage: "auth", level: slog.LevelWarn,
			attrs: map[string]string{"smtp_code": "535", "enhanced_code": "5.7.8"},
		},
		{
			name:     "server offers no AUTH",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.RequireAuth(false) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureGeneric, message: sendFailedGeneric,
			reason: reasonAuthUnavailable, stage: "auth", level: slog.LevelWarn,
		},
		{
			name: "sender refused",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageMailFrom, reply(smtpc.StageMailFrom, smtpc.ErrSenderRefused, 553, "5.1.8"))
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureSender, message: sendFailedSender,
			reason: reasonSenderRejected, stage: "mail_from", level: slog.LevelWarn,
			attrs: map[string]string{"smtp_code": "553", "enhanced_code": "5.1.8"},
		},
		{
			name:     "recipient refused",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.RefuseRecipient(sendAddr("bob")) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureRecipient, message: sendFailedRecipient,
			reason: reasonRecipientRejected, stage: "rcpt_to", level: slog.LevelWarn,
		},
		{
			name: "recipient refused by policy",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageRcptTo, reply(smtpc.StageRcptTo, smtpc.ErrRecipientRefused, 550, "5.7.1"))
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureRecipient, message: sendFailedRecipient,
			reason: reasonPolicyDenied, stage: "rcpt_to", level: slog.LevelWarn,
			attrs: map[string]string{"smtp_code": "550", "enhanced_code": "5.7.1"},
		},
		{
			name: "message refused at data",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageData, reply(smtpc.StageData, smtpc.ErrMessageRefused, 554, "5.7.1"))
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureRejected, message: sendFailedRejected,
			reason: reasonMessageRejected, stage: "data", level: slog.LevelWarn,
		},
		{
			name: "sending identity refused at data",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageData, dataRefusal(sesIdentityRefusal))
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureIdentity, message: sendFailedIdentity,
			reason: reasonIdentityRejected, stage: "data", level: slog.LevelWarn,
			attrs: map[string]string{"smtp_code": "554"},
		},
		{
			name:     "message over the advertised size",
			setup:    func(_ *harness, f *smtpctest.FakeSMTP) { f.SetMaxSize(1) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureTooLarge, message: sendFailedTooLarge,
			reason: reasonTooLarge, stage: "mail_from", level: slog.LevelWarn,
			attrs: map[string]string{"limit_bytes": "1"},
		},
		{
			name: "server error at data",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageData, reply(smtpc.StageData, smtpc.ErrTransport, 451, "4.3.0"))
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureGeneric, message: sendFailedGeneric,
			reason: reasonServerError, stage: "data", level: slog.LevelWarn,
		},
		{
			name: "an error that is not a submission error logs at error level",
			setup: func(_ *harness, f *smtpctest.FakeSMTP) {
				f.FailAt(smtpc.StageData, &smtpc.Error{Stage: smtpc.StageData, Kind: errors.New("surprise")})
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureGeneric, message: sendFailedGeneric,
			reason: reasonUnknown, stage: "data", level: slog.LevelError,
		},
		{
			name: "no submission dialer configured",
			setup: func(h *harness, _ *smtpctest.FakeSMTP) {
				h.mgr.cfg.SMTPDialer = nil
			},
			security: smtpc.SecurityTLS,
			code:     events.SendFailureGeneric, message: sendFailedGeneric,
			reason: reasonNotConfigured, stage: "submit", level: slog.LevelError,
		},
		{
			name:     "sending password unreadable",
			setup:    func(*harness, *smtpctest.FakeSMTP) {},
			after:    func(h *harness) { h.failPassword.Store(true) },
			security: smtpc.SecurityTLS,
			code:     events.SendFailureAuth, message: sendFailedAuth,
			reason: reasonCredentialsUnavailable, stage: "credentials", level: slog.LevelError,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			h, _ := sendHarness(t, sendOptions{configure: func(h *harness, f *smtpctest.FakeSMTP) {
				submissionEndpoint(h, tc.security)
				tc.setup(h, f)
			}})
			_, pub := publishAndWorker(t, h)

			sent := h.submitSend(t, &DraftSave{Key: "k-draft", Message: sendDraftMessage(), Full: true}, time.Second)

			if tc.after != nil {
				tc.after(h)
			}

			h.advance(2 * time.Second)

			failed := awaitSendState(t, pub, "failed")
			if failed.Code != tc.code {
				t.Errorf("event code = %q, want %q", failed.Code, tc.code)
			}

			if failed.Message != tc.message {
				t.Errorf("event message = %q, want %q", failed.Message, tc.message)
			}

			rec := sendFailedLog(t, h)
			if rec.Level != tc.level {
				t.Errorf("log level = %v, want %v", rec.Level, tc.level)
			}

			want := map[string]string{
				"user_hash": string(h.key.Hash())[:12],
				"send_id":   sent.SendID,
				"draft_key": "k-draft",
				"stage":     tc.stage,
				"host":      "smtp.example.test",
				"reason":    tc.reason,
				"code":      tc.code,
			}

			if tc.security != "" {
				want["security"] = string(tc.security)
			}

			for k, v := range tc.attrs {
				want[k] = v
			}

			for k, v := range want {
				if got := rec.Attrs[k]; got != v {
					t.Errorf("log attr %s = %q, want %q (all: %v)", k, got, v, rec.Attrs)
				}
			}

			for _, k := range []string{"draft_uid", "port", "error"} {
				if rec.Attrs[k] == "" {
					t.Errorf("log attr %s is missing (all: %v)", k, rec.Attrs)
				}
			}

			assertNoLeak(t, h)
		})
	}
}

// TestSendFailureLogKeepsReplyCodesNotServerText proves the log line for a refused
// RCPT TO or MAIL FROM carries the reply codes but none of the server's words,
// which name the address, while a refusal elsewhere keeps its sanitized text.
func TestSendFailureLogKeepsReplyCodesNotServerText(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{configure: func(h *harness, f *smtpctest.FakeSMTP) {
		submissionEndpoint(h, smtpc.SecurityTLS)
		f.FailAt(smtpc.StageRcptTo, reply(smtpc.StageRcptTo, smtpc.ErrRecipientRefused, 550, "5.1.1"))
	}})
	_, pub := publishAndWorker(t, h)

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "failed")

	rec := sendFailedLog(t, h)
	if detail, ok := rec.Attrs["detail"]; ok {
		t.Errorf("rcpt_to refusal logged detail %q, want none", detail)
	}

	if rec.Attrs["smtp_code"] != "550" || rec.Attrs["enhanced_code"] != "5.1.1" {
		t.Errorf("reply codes = %q %q, want 550 5.1.1", rec.Attrs["smtp_code"], rec.Attrs["enhanced_code"])
	}
}

// TestSendFailureLogSanitizesDetail proves a refusal at AUTH keeps the server's
// text for the operator with the password and any address replaced.
func TestSendFailureLogSanitizesDetail(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{configure: func(h *harness, f *smtpctest.FakeSMTP) {
		submissionEndpoint(h, smtpc.SecurityTLS)
		f.FailAt(smtpc.StageAuth, reply(smtpc.StageAuth, smtpc.ErrAuthFailed, 535, "5.7.8"))
	}})
	_, pub := publishAndWorker(t, h)

	h.submitSend(t, &DraftSave{Key: "k1", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "failed")

	detail := sendFailedLog(t, h).Attrs["detail"]
	if !strings.Contains(detail, "SMTP error 535") || !strings.Contains(detail, "<addr>") ||
		!strings.Contains(detail, "<redacted>") {
		t.Errorf("detail = %q, want the reply text with the address and password replaced", detail)
	}

	assertNoLeak(t, h)
}

// TestSendSuccessLogsSubmission proves a delivered message leaves one info line
// with the endpoint and the counts, so an operator can see that a send went out.
func TestSendSuccessLogsSubmission(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{configure: func(h *harness, _ *smtpctest.FakeSMTP) {
		submissionEndpoint(h, smtpc.SecurityTLS)
	}})
	_, pub := publishAndWorker(t, h)

	sent := h.submitSend(t, &DraftSave{Key: "k-draft", Message: sendDraftMessage(), Full: true}, time.Second)
	h.advance(2 * time.Second)
	awaitSendState(t, pub, "sent")

	for _, e := range h.handler.Entries() {
		if e.Message != "worker: send submitted" {
			continue
		}

		if e.Level != slog.LevelInfo || e.Attrs["send_id"] != sent.SendID || e.Attrs["host"] != "smtp.example.test" ||
			e.Attrs["port"] != "465" || e.Attrs["recipients"] != "1" || e.Attrs["draft_key"] != "k-draft" {
			t.Errorf("submitted record = %v, want send, host, port, recipients and draft key", e)
		}

		assertNoLeak(t, h)

		return
	}

	t.Fatalf("no \"worker: send submitted\" record\n%s", h.handler.Text())
}

// TestDroppedSendOutcomeIsLogged proves a submission that finishes after its
// worker stopped, whose result nobody can be told, is still logged rather than
// dropped in silence.
func TestDroppedSendOutcomeIsLogged(t *testing.T) {
	t.Parallel()

	h, _ := sendHarness(t, sendOptions{})
	w := mustWorker(t, h)
	entry := &outboxEntry{id: "send-1", draftKey: "k1"}

	w.logSendDropped(entry, nil)
	w.logSendDropped(entry, reply(smtpc.StageAuth, smtpc.ErrAuthFailed, 535, "5.7.8"))

	var submitted, failed *testsupport.Entry

	for _, e := range h.handler.Entries() {
		switch e.Message {
		case "worker: send finished after the worker stopped":
			submitted = &e
		case "worker: send failed":
			failed = &e
		}
	}

	if submitted == nil || submitted.Attrs["outcome"] != "submitted" {
		t.Errorf("dropped success record = %v, want outcome=submitted", submitted)
	}

	// A dropped failure is the same record as any refused send, so an operator's
	// query on it finds both, with every field.
	if failed == nil {
		t.Fatalf("a dropped failure logged no \"worker: send failed\" record\n%s", h.handler.Text())
	}

	for k, v := range map[string]string{
		"outcome": "dropped", "stage": "auth", "reason": reasonAuthRejected, "code": events.SendFailureAuth,
		"smtp_code": "535", "enhanced_code": "5.7.8", "send_id": "send-1", "draft_key": "k1",
	} {
		if failed.Attrs[k] != v {
			t.Errorf("dropped failure attr %s = %q, want %q", k, failed.Attrs[k], v)
		}
	}

	if !strings.Contains(failed.Attrs["detail"], "SMTP error 535") {
		t.Errorf("dropped failure detail = %q, want the sanitized reply", failed.Attrs["detail"])
	}

	assertNoLeak(t, h)
}

// TestClassifySendFailure covers the classification table directly, including
// errors that are not smtpc's own.
func TestClassifySendFailure(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		err    error
		code   string
		reason string
	}{
		{"bare auth sentinel", smtpc.ErrAuthFailed, events.SendFailureAuth, reasonAuthRejected},
		{"bare too large", smtpc.ErrTooLarge, events.SendFailureTooLarge, reasonTooLarge},
		{"bare transport", smtpc.ErrTransport, events.SendFailureGeneric, reasonServerError},
		{"wrapped deadline", fmt.Errorf("x: %w", context.DeadlineExceeded), events.SendFailureTimeout, reasonTimeout},
		{"canceled", context.Canceled, events.SendFailureGeneric, reasonCanceled},
		{"plain error", errors.New("boom"), events.SendFailureGeneric, reasonUnknown},
		{
			"timeout inside smtpc error",
			&smtpc.Error{Stage: smtpc.StageDial, Kind: smtpc.ErrTimeout},
			events.SendFailureTimeout, reasonTimeout,
		},
		{
			"policy sender refusal",
			&smtpc.Error{Stage: smtpc.StageMailFrom, Kind: smtpc.ErrSenderRefused, Code: 550, Enhanced: "5.7.1"},
			events.SendFailureSender, reasonPolicyDenied,
		},
		{"no credentials", errCredentialsUnavailable, events.SendFailureAuth, reasonCredentialsUnavailable},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := classifySendFailure(tt.err, nil)
			if f.Code != tt.code || f.Reason != tt.reason {
				t.Errorf("classify = code %q reason %q, want %q %q", f.Code, f.Reason, tt.code, tt.reason)
			}

			if f.Message == "" {
				t.Error("classify returned no safe message")
			}

			if !errors.Is(f, tt.err) {
				t.Errorf("sendFailure does not unwrap to %v", tt.err)
			}
		})
	}
}

// TestClassifySendFailureInBudget proves a cancel caused by a spent time budget
// (the shutdown flush's) is a timeout, while a bare cancel stays a cancel.
func TestClassifySendFailureInBudget(t *testing.T) {
	t.Parallel()

	err := &smtpc.Error{Stage: smtpc.StageData, Err: context.Canceled}

	spent, cancelSpent := context.WithCancelCause(context.Background())
	cancelSpent(errBudgetSpent)

	if f := classifySendFailureIn(spent, err, nil); f.Reason != reasonTimeout || f.Code != events.SendFailureTimeout {
		t.Errorf("budget cancel = %q/%q, want timeout", f.Reason, f.Code)
	}

	bare, cancelBare := context.WithCancel(context.Background())
	cancelBare()

	if f := classifySendFailureIn(bare, err, nil); f.Reason != reasonCanceled {
		t.Errorf("bare cancel reason = %q, want canceled", f.Reason)
	}
}

// TestSanitizeLogText proves server text is made safe for a log line.
func TestSanitizeLogText(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("word ", 100)

	tests := []struct {
		name    string
		in      string
		secrets []string
		want    string
	}{
		{"percent-encoded address", "login failed for alice%40example.test", nil, "login failed for <addr>"},
		{"double-encoded address", "login failed for alice%2540example.test", nil, "login failed for <addr>"},
		{"triple-encoded address", "for alice%252540example.test", nil, "for <addr>"},
		{"lower-case escape", "for alice%2540EXAMPLE.test", nil, "for <addr>"},
		{"malformed escape is kept", "100% done %zz %4", nil, "100% done %zz %4"},
		{"escaped whitespace", "for%20alice%40example.test%0D%0Anext", nil, "for <addr> next"},
		{"space before the at sign", "for bob @example.test now", nil, "for <addr> now"},
		{"space after the at sign", "for bob@ example.test now", nil, "for <addr> now"},
		{"spaces around the at sign", "for bob @ example.test now", nil, "for <addr> now"},
		{"full-width at sign", "for bob＠example.test now", nil, "for <addr> now"},
		{"encoded secret", "bad login for p%40ss%21word", []string{"p@ss!word"}, "bad login for <redacted>"},
		{"base64 echo", "334 AGFsaWNlQGV4YW1wbGUudGVzdABzZWNyZXQ= next", nil, "334 <blob> next"},
		{"short base64-looking words stay", "Authentication failed", nil, "Authentication failed"},
		{"address", "550 <" + sendAddr("bob") + "> rejected", nil, "550 <addr> rejected"},
		{"bare address", "no such user " + sendAddr("bob") + ".", nil, "no such user <addr>"},
		{"secret", "bad login for hunter2x", []string{"hunter2x"}, "bad login for <redacted>"},
		{"empty secret ignored", "plain text", []string{""}, "plain text"},
		{"control characters and runs", "a\r\nb\t\tc  d\x00e", nil, "a b c d e"},
		{"bounded", long, nil, strings.TrimSpace(long)[:maxSendDetail] + "…"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			if got := sanitizeLogText(tt.in, tt.secrets); got != tt.want {
				t.Errorf("sanitizeLogText(%q) = %q, want %q", tt.in, got, tt.want)
			}
		})
	}
}
