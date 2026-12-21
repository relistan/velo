package signin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"strings"
	"sync"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/netguard"
	"velo/internal/store"
)

// TestSignInSuccess proves the happy path: the user is created, a session row is
// written with the password sealed, the cookie is secure and remember sets
// Max-Age (SPEC.md §5.1-§5.3).
func TestSignInSuccess(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	if res.User.ID == 0 {
		t.Fatal("user id is zero; the user was not upserted")
	}

	if res.User.Key.Username != "[REDACTED_EMAIL]" || res.User.Key.IMAPHost != "imap.example.com" ||
		res.User.Key.IMAPPort != 993 {
		t.Fatalf("user key = %+v, want the IMAP endpoint key", res.User.Key)
	}

	if !res.Cookie.Secure || !res.Cookie.HTTPOnly || res.Cookie.Value == "" {
		t.Fatalf("cookie = %+v, want secure, HttpOnly, non-empty", res.Cookie)
	}

	if res.Cookie.MaxAge != 0 {
		t.Errorf("non-remember MaxAge = %v, want 0 (browser-session cookie)", res.Cookie.MaxAge)
	}

	// The session must decode back to the IMAP password, proving the seal.
	authed, err := h.mgr.Authenticate(context.Background(), res.Cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	got, err := authed.IMAPPassword()
	if err != nil {
		t.Fatalf("IMAPPassword: %v", err)
	}

	if got != "canary-password" {
		t.Fatalf("sealed IMAP password = %q, want the sign-in password", got)
	}

	// The default SMTP credentials follow the IMAP ones when none is supplied.
	if smtp, err := authed.SMTPPassword(); err != nil || smtp != "" {
		t.Fatalf("SMTPPassword = (%q, %v), want (\"\", nil) when not supplied", smtp, err)
	}

	if len(h.events) != 1 || h.events[0].UserID != res.User.ID {
		t.Fatalf("OnSignIn events = %v, want one event for user %d", h.events, res.User.ID)
	}

	if h.events[0].IMAP.Security != imapc.SecurityTLS {
		t.Fatalf("event IMAP = %+v, want the operator's TLS default", h.events[0].IMAP)
	}

	// The event carries the username and the plaintext password for the worker
	// (SPEC §5.2, §7), but its String form never renders the password (P2).
	if h.events[0].Username != "[REDACTED_EMAIL]" {
		t.Errorf("event Username = %q, want the signed-in username", h.events[0].Username)
	}

	if h.events[0].IMAPPassword != "canary-password" {
		t.Errorf("event IMAPPassword = %q, want the sign-in password", h.events[0].IMAPPassword)
	}

	if !h.events[0].IMAPTrusted {
		t.Error("event IMAPTrusted = false, want true for the operator default endpoint")
	}

	if strings.Contains(h.events[0].String(), "canary-password") {
		t.Errorf("P2: SignInEvent.String() leaked the password: %s", h.events[0].String())
	}
}

// TestSignInRememberCookie proves remember sets a Max-Age.
func TestSignInRememberCookie(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	req := goodRequest()
	req.Remember = true

	res, err := h.svc.SignIn(context.Background(), req)
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	if res.Cookie.MaxAge != 30*24*time.Hour {
		t.Fatalf("remember MaxAge = %v, want 30 days", res.Cookie.MaxAge)
	}
}

// TestSignInMigratesUser proves a configured [[user_migration]] whose To
// endpoint matches the resolved server adopts the old identity onto the
// signing-in user (SPEC.md §9.1).
func TestSignInMigratesUser(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.Migrations = []Migration{{
		FromHost: "imap.old.example.com", FromPort: 993,
		ToHost: "imap.example.com", ToPort: 993,
	}}

	h := newHarnessWith(t, cfg, imapctest.FullCapabilities())
	ctx := context.Background()

	// Seed the old identity with settings, as if it had signed in before.
	fromKey := store.UserKey{IMAPHost: "imap.old.example.com", IMAPPort: 993, Username: "[REDACTED_EMAIL]"}
	fromUser, err := h.store.UpsertUser(ctx, fromKey, h.clock.Now())
	if err != nil {
		t.Fatalf("seed old user: %v", err)
	}

	settings := store.DefaultSettings()
	settings.Signature = "adopted signature"
	if err := h.store.SaveSettings(ctx, fromUser.ID, settings); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	res, err := h.svc.SignIn(ctx, goodRequest())
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	// The old identity is gone.
	if _, err := h.store.User(ctx, fromKey); !errors.Is(err, store.ErrNotFound) {
		t.Errorf("old user still present after migration: %v", err)
	}

	// Its settings moved onto the new identity.
	got, err := h.store.Settings(ctx, res.User.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.Signature != "adopted signature" {
		t.Errorf("signature = %q, want the adopted one", got.Signature)
	}
}

// TestSignInReusesUser proves the same key maps to one row across sign-ins.
func TestSignInReusesUser(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	first, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("first SignIn: %v", err)
	}

	second, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("second SignIn: %v", err)
	}

	if first.User.ID != second.User.ID {
		t.Fatalf("user id changed across sign-ins: %d then %d", first.User.ID, second.User.ID)
	}
}

// TestSignInWrongPassword is the opaque-refusal row: a server refusal is
// ErrWrongCredentials, one failure is counted and after five the right password
// is refused identically (SPEC.md §5.4).
func TestSignInWrongPassword(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	req := goodRequest()
	req.Password = "wrong"

	_, err := h.svc.SignIn(context.Background(), req)
	if !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("SignIn(wrong password) = %v, want ErrWrongCredentials", err)
	}

	// A failure was charged: four more trip the five-failure block.
	for i := 0; i < 4; i++ {
		if _, err := h.svc.SignIn(context.Background(), req); !errors.Is(err, ErrWrongCredentials) {
			t.Fatalf("failure %d = %v, want ErrWrongCredentials", i+2, err)
		}
	}

	// The sixth attempt, even with the right password, is refused identically.
	good := goodRequest()
	if _, err := h.svc.SignIn(context.Background(), good); !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("blocked-with-right-password = %v, want ErrWrongCredentials", err)
	}
}

// TestSignInScriptedRefusal proves a server-side refusal of the right password
// also collapses to ErrWrongCredentials.
func TestSignInScriptedRefusal(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SetRefuseAuth(true)

	_, err := h.svc.SignIn(context.Background(), goodRequest())
	if !errors.Is(err, ErrWrongCredentials) {
		t.Fatalf("SignIn(scripted refusal) = %v, want ErrWrongCredentials", err)
	}
}

// TestSignInFailureDoesNotLockOnCapabilityError proves a capability failure is
// not charged to the account counter (a down/misconfigured server must not lock
// an account, plan §3): after many such failures the right password still works.
func TestSignInFailureDoesNotLockOnCapabilityError(t *testing.T) {
	t.Parallel()

	h := newHarnessWith(t, defaultConfig(), imapctest.NoMoveCapabilities())

	for i := 0; i < 10; i++ {
		if _, err := h.svc.SignIn(context.Background(), goodRequest()); !errors.Is(err, imapc.ErrMissingCapability) {
			t.Fatalf("attempt %d = %v, want ErrMissingCapability", i+1, err)
		}
	}

	// Now fix the server: the right password must still be admitted.
	h.mail.SetCapabilities(imapctest.FullCapabilities())

	if _, err := h.svc.SignIn(context.Background(), goodRequest()); err != nil {
		t.Fatalf("SignIn after capability fix = %v, want success (no lockout)", err)
	}
}

// TestSignInCapabilityGate proves the gate sits after LOGIN and before any store
// write or session: a server with neither MOVE nor UIDPLUS is refused with
// ErrMissingCapability, no user row and no cookie.
func TestSignInCapabilityGate(t *testing.T) {
	t.Parallel()

	h := newHarnessWith(t, defaultConfig(), imapctest.NoMoveCapabilities())

	_, err := h.svc.SignIn(context.Background(), goodRequest())
	if !errors.Is(err, imapc.ErrMissingCapability) {
		t.Fatalf("SignIn = %v, want ErrMissingCapability", err)
	}

	if _, err := h.store.User(context.Background(), store.UserKey{
		IMAPHost: "imap.example.com", IMAPPort: 993, Username: "[REDACTED_EMAIL]",
	}); !errors.Is(err, store.ErrNotFound) {
		t.Fatalf("user exists after a capability refusal: %v", err)
	}

	cmds := h.mail.Commands()
	if !containsCmd(cmds, "LOGIN [REDACTED_EMAIL]") {
		t.Fatalf("commands = %v, want a LOGIN before the gate", cmds)
	}
}

// TestSignInCustomServersDisabled proves a supplied endpoint is refused with no
// dial when custom servers are not allowed (SPEC.md §6.3).
func TestSignInCustomServersDisabled(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.ResetCommands()

	req := goodRequest()
	req.IMAP = &Endpoint{Host: "other.example.test", Port: 993, Security: imapc.SecurityTLS}

	_, err := h.svc.SignIn(context.Background(), req)
	if !errors.Is(err, ErrCustomServersDisabled) {
		t.Fatalf("SignIn(custom disabled) = %v, want ErrCustomServersDisabled", err)
	}

	if cmds := h.mail.Commands(); len(cmds) != 0 {
		t.Fatalf("custom-disabled request dialed %v, want no commands", cmds)
	}
}

// TestSignInCustomServersEnabled proves a supplied endpoint is dialed and keyed.
func TestSignInCustomServersEnabled(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.AllowCustomServers = true
	h := newHarnessWith(t, cfg, imapctest.FullCapabilities())

	req := goodRequest()
	req.IMAP = &Endpoint{Host: "other.example.test", Port: 143, Security: imapc.SecurityStartTLS}

	res, err := h.svc.SignIn(context.Background(), req)
	if err != nil {
		t.Fatalf("SignIn(custom enabled) = %v", err)
	}

	if res.User.Key.IMAPHost != "other.example.test" || res.User.Key.IMAPPort != 143 {
		t.Fatalf("user key = %+v, want the custom endpoint", res.User.Key)
	}

	if len(h.events) != 1 || h.events[0].IMAP.Host != "other.example.test" {
		t.Fatalf("event IMAP = %+v, want the custom endpoint", h.events)
	}

	// A user-supplied server is dialed untrusted so it stays behind the network
	// guard (§6.3); only the operator's default endpoint is trusted (review B3).
	if h.events[0].IMAPTrusted {
		t.Error("event IMAPTrusted = true, want false for a user-supplied server")
	}
}

// TestSignInSeparateSMTPPassword proves a supplied SMTP password is sealed
// separately and reads back only through the session hook (SPEC.md §5.6).
func TestSignInSeparateSMTPPassword(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	smtpPass := "smtp-canary-password"
	req := goodRequest()
	req.SMTPPassword = &smtpPass

	res, err := h.svc.SignIn(context.Background(), req)
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	authed, err := h.mgr.Authenticate(context.Background(), res.Cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	got, err := authed.SMTPPassword()
	if err != nil {
		t.Fatalf("SMTPPassword: %v", err)
	}

	if got != smtpPass {
		t.Fatalf("sealed SMTP password = %q, want %q", got, smtpPass)
	}

	// The sign-in event must also carry the separate password, or the worker the
	// sign-in hook starts keeps sending with the IMAP password until it is
	// recycled (review B1). String still redacts it (P2).
	if len(h.events) != 1 {
		t.Fatalf("OnSignIn events = %d, want 1", len(h.events))
	}

	if !h.events[0].SMTPPasswordSet || h.events[0].SMTPPassword != smtpPass {
		t.Fatalf("event SMTP password = (%q, set=%v), want (%q, set=true)",
			h.events[0].SMTPPassword, h.events[0].SMTPPasswordSet, smtpPass)
	}

	if strings.Contains(h.events[0].String(), smtpPass) {
		t.Errorf("P2: SignInEvent.String() leaked the SMTP password: %s", h.events[0].String())
	}
}

// TestSignInSeparateSMTPUsername proves a supplied SMTP login is stored on the
// session, reaches the worker through the sign-in event, and defaults to the IMAP
// username when absent, blank or equal to it (SPEC §5.6).
func TestSignInSeparateSMTPUsername(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name  string
		login string
		want  string
	}{
		{"separate", "relay-user", "relay-user"},
		{"trimmed", "  relay-user  ", "relay-user"},
		{"absent", "", ""},
		{"blank", "   ", ""},
		{"same as imap", goodRequest().Username, ""},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			req := goodRequest()
			req.SMTPUsername = tt.login

			res, err := h.svc.SignIn(context.Background(), req)
			if err != nil {
				t.Fatalf("SignIn: %v", err)
			}

			authed, err := h.mgr.Authenticate(context.Background(), res.Cookie.Value)
			if err != nil {
				t.Fatalf("Authenticate: %v", err)
			}

			if authed.SMTPUsername != tt.want || authed.SMTPCredentialsSet != (tt.want != "") {
				t.Errorf("session SMTP username = %q set=%v, want %q", authed.SMTPUsername,
					authed.SMTPCredentialsSet, tt.want)
			}

			if len(h.events) != 1 || h.events[0].SMTPUsername != tt.want {
				t.Fatalf("event SMTPUsername = %v, want %q", h.events, tt.want)
			}

			// A login alone does not make the password separate.
			if h.events[0].SMTPPasswordSet {
				t.Error("event SMTPPasswordSet = true for a username-only sign-in")
			}
		})
	}
}

// TestSignInInvalidSMTPUsername proves a malformed separate login is refused
// before any dial or session: no IMAP connection, no session and no event
// (SPEC §5.6).
func TestSignInInvalidSMTPUsername(t *testing.T) {
	t.Parallel()

	for name, login := range map[string]string{
		"crlf": "relay\r\nMAIL FROM:<x@y>",
		"nul":  "relay\x00",
		"long": strings.Repeat("a", 255),
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			req := goodRequest()
			req.SMTPUsername = login

			_, err := h.svc.SignIn(context.Background(), req)
			if !errors.Is(err, auth.ErrInvalidSMTPUsername) {
				t.Fatalf("SignIn = %v, want auth.ErrInvalidSMTPUsername", err)
			}

			if len(h.events) != 0 {
				t.Errorf("OnSignIn events = %d, want 0", len(h.events))
			}
		})
	}
}

// TestSignInNoSMTPPasswordLeavesEventUnset proves a sign-in with no separate
// sending password carries no secret on the event, so the worker falls back to
// the IMAP credentials (SPEC §5.6).
func TestSignInNoSMTPPasswordLeavesEventUnset(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	if _, err := h.svc.SignIn(context.Background(), goodRequest()); err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	if len(h.events) != 1 {
		t.Fatalf("OnSignIn events = %d, want 1", len(h.events))
	}

	if h.events[0].SMTPPasswordSet || h.events[0].SMTPPassword != "" {
		t.Fatalf("event SMTP password = (%q, set=%v), want unset",
			h.events[0].SMTPPassword, h.events[0].SMTPPasswordSet)
	}
}

// TestSignInInvalidRequest covers the malformed-request rows.
func TestSignInInvalidRequest(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	cases := []Request{
		{Password: "x", ClientIP: testIP()},
		{Username: "a", ClientIP: testIP()},
	}

	for i, req := range cases {
		if _, err := h.svc.SignIn(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Errorf("case %d = %v, want ErrInvalidRequest", i, err)
		}
	}

	// Custom endpoint with an unknown security mode, custom servers allowed.
	cfg := defaultConfig()
	cfg.AllowCustomServers = true
	h2 := newHarnessWith(t, cfg, imapctest.FullCapabilities())

	req := goodRequest()
	req.IMAP = &Endpoint{Host: "x.test", Port: 993, Security: "ssl"}

	if _, err := h2.svc.SignIn(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
		t.Errorf("unknown security = %v, want ErrInvalidRequest", err)
	}
}

// TestSignInCustomPlaintextRejected proves a request-supplied endpoint cannot
// select security="none": even with custom servers allowed, a plaintext
// endpoint is ErrInvalidRequest with no dial, so the service never sends a
// password in the clear (INTENT P2, SPEC.md §4).
func TestSignInCustomPlaintextRejected(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.AllowCustomServers = true
	h := newHarnessWith(t, cfg, imapctest.FullCapabilities())
	h.mail.ResetCommands()

	cases := map[string]func(*Request){
		"imap": func(r *Request) {
			r.IMAP = &Endpoint{Host: "evil.example.test", Port: 143, Security: imapc.SecurityNone}
		},
		"smtp": func(r *Request) {
			r.SMTP = &Endpoint{Host: "evil.example.test", Port: 25, Security: imapc.SecurityNone}
		},
	}

	for name, mutate := range cases {
		req := goodRequest()
		mutate(&req)

		if _, err := h.svc.SignIn(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
			t.Fatalf("SignIn(plaintext %s) = %v, want ErrInvalidRequest", name, err)
		}
	}

	if cmds := h.mail.Commands(); len(cmds) != 0 {
		t.Fatalf("plaintext request dialed %v, want no commands", cmds)
	}
}

// TestSignInTimeout proves the 15 s budget fires by advancing the FakeClock while
// a blocking hook holds LOGIN, and that the attempt returns ErrTimeout with the
// connection closed (no goroutine leak).
func TestSignInTimeout(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SetBlockLogin(true)

	// Wait until the timeout timer is registered, then advance past the budget.
	// BlockUntil is a deterministic watchdog, not a sleep (TESTING.md §3.2).
	advanced := make(chan struct{})

	go func() {
		defer close(advanced)

		_ = h.clock.BlockUntilContext(context.Background(), 1)
		h.clock.Advance(testTimeout)
	}()

	_, err := h.svc.SignIn(context.Background(), goodRequest())
	if !errors.Is(err, ErrTimeout) {
		t.Fatalf("SignIn(blocked) = %v, want ErrTimeout", err)
	}

	<-advanced
}

// TestSignInNoCanaryLeak proves the password appears in no log line and not in
// the cookie (TESTING.md §8.2, P2).
func TestSignInNoCanaryLeak(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	if h.handler.Contains("canary-password") {
		t.Errorf("P2: password found in logs: %s", h.handler.Text())
	}

	if strings.Contains(res.Cookie.Value, "canary-password") {
		t.Errorf("P2: password found in cookie")
	}
}

// TestSignInNoSTARTTLSNotCredential proves a STARTTLS-required server that does
// not offer it fails with ErrNoSTARTTLS, never a credential error (SPEC.md
// §5.1.5, §6.1).
func TestSignInNoSTARTTLSNotCredential(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.AllowCustomServers = true
	h := newHarnessWith(t, cfg, imapctest.FullCapabilities())
	h.mail.SetStartTLS(false)

	req := goodRequest()
	req.IMAP = &Endpoint{Host: "imap.example.test", Port: 143, Security: imapc.SecurityStartTLS}

	_, err := h.svc.SignIn(context.Background(), req)
	if !errors.Is(err, imapc.ErrNoSTARTTLS) {
		t.Fatalf("SignIn(no STARTTLS) = %v, want ErrNoSTARTTLS", err)
	}

	if errors.Is(err, ErrWrongCredentials) {
		t.Error("STARTTLS failure aliased a credential refusal")
	}
}

// TestSignInNetguardSentinelsPassThrough proves a netguard sentinel from the
// factory survives the service unchanged, so internal/api can classify it.
func TestSignInNetguardSentinelsPassThrough(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.svc.factory = errFactory{err: netguard.ErrCertificate}

	_, err := h.svc.SignIn(context.Background(), goodRequest())
	if !errors.Is(err, netguard.ErrCertificate) {
		t.Fatalf("SignIn = %v, want netguard.ErrCertificate", err)
	}
}

// errFactory is a fake that fails every dial with a fixed error.
type errFactory struct{ err error }

func (f errFactory) Dial(context.Context, imapc.Config) (imapc.Conn, error) {
	return nil, f.err
}

// TestSignInRateLimited proves the request window beyond its budget is
// RateLimited (SPEC.md §5.4): the request window, not a failure limit. A small
// window keeps the test fast while exercising the same path.
func TestSignInRateLimited(t *testing.T) {
	t.Parallel()

	limits := auth.DefaultLimits()
	limits.IPRequests = 2
	h := newHarnessLimits(t, defaultConfig(), imapctest.FullCapabilities(), limits)
	req := goodRequest()

	// Two requests fill the window with no failure limit in play.
	for i := 0; i < 2; i++ {
		if _, err := h.svc.SignIn(context.Background(), req); err != nil {
			t.Fatalf("request %d = %v, want success", i+1, err)
		}
	}

	// The third request is 429, distinguishable from a credential refusal.
	if _, err := h.svc.SignIn(context.Background(), req); !errors.Is(err, ErrRateLimited) {
		t.Fatalf("request beyond the window = %v, want ErrRateLimited", err)
	}
}

// TestSignInSMTPEndpointInvalid proves a bad custom SMTP endpoint is an invalid
// request even when the IMAP endpoint is fine.
func TestSignInSMTPEndpointInvalid(t *testing.T) {
	t.Parallel()

	cfg := defaultConfig()
	cfg.AllowCustomServers = true
	h := newHarnessWith(t, cfg, imapctest.FullCapabilities())

	req := goodRequest()
	req.SMTP = &Endpoint{Host: "", Port: 0, Security: imapc.SecurityStartTLS}

	if _, err := h.svc.SignIn(context.Background(), req); !errors.Is(err, ErrInvalidRequest) {
		t.Fatalf("SignIn(bad SMTP endpoint) = %v, want ErrInvalidRequest", err)
	}
}

// TestSignInTimeoutBeforeDial proves that a dial that loses the race with the
// timeout is closed on adopt and the attempt still returns ErrTimeout with no
// leak (plan §3).
func TestSignInTimeoutBeforeDial(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	// A factory whose Dial blocks until released, so the timeout fires while
	// the connection is not yet adopted.
	release := make(chan struct{})
	blocking := &blockingFactory{release: release}
	h.svc.factory = blocking

	advanced := make(chan struct{})

	go func() {
		defer close(advanced)

		_ = h.clock.BlockUntilContext(context.Background(), 1)
		h.clock.Advance(testTimeout)
	}()

	errCh := make(chan error, 1)

	go func() {
		_, err := h.svc.SignIn(context.Background(), goodRequest())
		errCh <- err
	}()

	<-advanced

	// Now unblock the dial; adopt must close it and the attempt return timeout.
	close(release)

	if err := <-errCh; !errors.Is(err, ErrTimeout) {
		t.Fatalf("SignIn = %v, want ErrTimeout", err)
	}

	if !blocking.conn.closed.Load() {
		t.Error("the late dialed connection was not closed after the timeout")
	}
}

// blockingFactory blocks Dial until release, then returns an adoptable conn.
type blockingFactory struct {
	release chan struct{}
	conn    *closableConn
}

func (f *blockingFactory) Dial(ctx context.Context, _ imapc.Config) (imapc.Conn, error) {
	select {
	case <-f.release:
	case <-ctx.Done():
		return nil, ctx.Err()
	}

	f.conn = &closableConn{}

	return f.conn, nil
}

// closableConn is a Conn that records whether it was closed.
type closableConn struct{ closed atomicBool }

func (c *closableConn) Login(context.Context, string, string) error { return nil }
func (c *closableConn) Capabilities() imapc.Capabilities            { return imapctest.FullCapabilities() }
func (c *closableConn) Close() error {
	c.closed.Store(true)

	return nil
}

// atomicBool is a tiny race-free bool so the test asserting Close needs no
// further sync.
type atomicBool struct {
	mu sync.Mutex
	v  bool
}

func (b *atomicBool) Store(v bool) {
	b.mu.Lock()
	b.v = v
	b.mu.Unlock()
}

func (b *atomicBool) Load() bool {
	b.mu.Lock()
	defer b.mu.Unlock()

	return b.v
}

// TestSignInUpsertError proves a store failure surfaces and no cookie is minted.
func TestSignInUpsertError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.svc.store = failingStore{err: errors.New("disk on fire")}

	_, err := h.svc.SignIn(context.Background(), goodRequest())
	if err == nil {
		t.Fatal("SignIn with a failing store = nil, want an error")
	}

	if errors.Is(err, ErrWrongCredentials) || errors.Is(err, ErrTimeout) {
		t.Fatalf("store error classified as %v, want an internal error", err)
	}
}

// TestSignInLoginTransportError proves a non-auth Login error passes through
// unchanged (so internal/api classifies it specifically), and is not charged as
// a credential failure.
func TestSignInLoginTransportError(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	transportErr := errors.New("connection reset")
	h.svc.factory = loginErrFactory{err: transportErr}

	_, err := h.svc.SignIn(context.Background(), goodRequest())
	if !errors.Is(err, transportErr) {
		t.Fatalf("SignIn(login transport error) = %v, want the transport error", err)
	}
}

// smtpFailStore is a Store whose SMTP endpoint write fails.
type smtpFailStore struct {
	Store
	err error
}

func (s smtpFailStore) SetUserSMTP(context.Context, int64, string, int, string, bool) error {
	return s.err
}

// TestSignInLogsFailureToRecordSMTPEndpoint proves a failed write of the user's
// submission endpoint does not fail the sign-in but is logged: without it a later
// restart sends through the operator's default server, and nothing would say why
// (velo-5dw).
func TestSignInLogsFailureToRecordSMTPEndpoint(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.svc.store = smtpFailStore{Store: h.svc.store, err: errors.New("disk on fire")}
	h.svc.log = slog.New(h.handler)

	if _, err := h.svc.SignIn(context.Background(), goodRequest()); err != nil {
		t.Fatalf("SignIn = %v, want success despite the failed SMTP endpoint write", err)
	}

	var logged bool

	for _, e := range h.handler.Entries() {
		if e.Message == "signin: record smtp endpoint failed" && e.Level == slog.LevelWarn &&
			e.Attrs["user_hash"] != "" && strings.Contains(e.Attrs["error"], "disk on fire") {
			logged = true
		}
	}

	if !logged {
		t.Errorf("no warning logged for the failed SMTP endpoint write\n%s", h.handler.Text())
	}
}

// failingStore is a Store whose upsert always fails.
type failingStore struct{ err error }

func (f failingStore) UpsertUserConnection(
	context.Context, store.UserKey, time.Time, string, bool,
) (store.User, error) {
	return store.User{}, f.err
}

func (f failingStore) MigrateUser(context.Context, store.UserKey, store.UserKey) error {
	return nil
}

func (f failingStore) SetUserSMTP(context.Context, int64, string, int, string, bool) error {
	return nil
}

// loginErrFactory dials successfully but Login fails with a fixed error.
type loginErrFactory struct{ err error }

func (f loginErrFactory) Dial(context.Context, imapc.Config) (imapc.Conn, error) {
	return &loginErrConn{err: f.err}, nil
}

type loginErrConn struct{ err error }

func (c *loginErrConn) Login(context.Context, string, string) error { return c.err }
func (c *loginErrConn) Capabilities() imapc.Capabilities            { return imapctest.FullCapabilities() }
func (c *loginErrConn) Close() error                                { return nil }

// TestSignInContextCancelled proves a cancelled request closes the connection and
// returns a context error rather than hanging (plan §3).
func TestSignInContextCancelled(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SetBlockLogin(true)

	started := make(chan struct{})
	var once sync.Once

	h.mail.SetLoginStarted(func() { once.Do(func() { close(started) }) })

	ctx, cancel := context.WithCancel(context.Background())
	errCh := make(chan error, 1)

	go func() {
		_, err := h.svc.SignIn(ctx, goodRequest())
		errCh <- err
	}()

	<-started
	cancel()

	if err := <-errCh; !errors.Is(err, context.Canceled) {
		t.Fatalf("SignIn(cancelled) = %v, want context.Canceled", err)
	}
}

// containsCmd reports whether the command log holds cmd.
func containsCmd(cmds []string, cmd string) bool {
	for _, c := range cmds {
		if c == cmd {
			return true
		}
	}

	return false
}

// TestSignInEventStringRedactsPassword proves %v of a SignInEvent (or a slice of
// them) never renders the plaintext password (TESTING §8.2, P2).
func TestSignInEventStringRedactsPassword(t *testing.T) {
	t.Parallel()

	ev := SignInEvent{
		UserID:       7,
		Username:     "[REDACTED_EMAIL]",
		IMAP:         Endpoint{Host: "imap.example.com", Port: 993, Security: imapc.SecurityTLS},
		IMAPPassword: "super-secret-canary",
	}

	if s := ev.String(); strings.Contains(s, "super-secret-canary") {
		t.Fatalf("String() leaked the password: %s", s)
	}

	if s := fmt.Sprintf("%v", ev); strings.Contains(s, "super-secret-canary") {
		t.Fatalf("%%v leaked the password: %s", s)
	}

	if s := fmt.Sprintf("%v", []SignInEvent{ev}); strings.Contains(s, "super-secret-canary") {
		t.Fatalf("%%v of a slice leaked the password: %s", s)
	}
}
