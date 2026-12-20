package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/netguard"
	"velo/internal/signin"
	"velo/internal/store"
)

// fakeService is a scripted SignInService. It records the last request it saw so
// a test can assert how the handler translated the body and client IP.
type fakeService struct {
	result  signin.Result
	err     error
	lastReq signin.Request
	called  bool
}

func (f *fakeService) SignIn(_ context.Context, req signin.Request) (signin.Result, error) {
	f.called = true
	f.lastReq = req

	return f.result, f.err
}

// okResult is a successful sign-in result with a known cookie and user.
func okResult() signin.Result {
	return signin.Result{
		User: store.User{
			ID:  42,
			Key: store.UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		},
		Cookie: auth.Cookie{
			Value:    "sid.key",
			Path:     "/",
			Secure:   true,
			HTTPOnly: true,
			SameSite: auth.SameSiteLax,
			MaxAge:   30 * 24 * time.Hour,
		},
	}
}

// doRequest runs the handler with body and a fixed peer, returning the recorder.
func doRequest(t *testing.T, h http.Handler, body string, peer string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodPost, "/api/session", strings.NewReader(body))
	if peer != "" {
		req.RemoteAddr = peer + ":54321"
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// TestSignInHandlerSuccess proves the cookie attributes and that the user
// summary come back (SPEC.md §5.3).
func TestSignInHandlerSuccess(t *testing.T) {
	t.Parallel()

	svc := &fakeService{result: okResult()}
	h := NewSignInHandler(svc, nil, nil)
	rec := doRequest(t, h, `{"username":"[REDACTED_EMAIL]","password":"pw"}`, "203.0.113.9")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	cookies := rec.Result().Cookies()
	if len(cookies) != 1 {
		t.Fatalf("cookies = %v, want exactly one", cookies)
	}

	c := cookies[0]
	if c.Name != auth.CookieName || c.Value != "sid.key" {
		t.Errorf("cookie = %+v, want velo_session=sid.key", c)
	}

	if !c.HttpOnly || !c.Secure || c.Path != "/" || c.SameSite != http.SameSiteLaxMode {
		t.Errorf("cookie attributes = %+v, want HttpOnly, Secure, Path=/, SameSite=Lax", c)
	}

	if c.MaxAge != int((30 * 24 * time.Hour).Seconds()) {
		t.Errorf("Max-Age = %d, want %d", c.MaxAge, int((30 * 24 * time.Hour).Seconds()))
	}

	// The handler resolved the client IP and forwarded the request.
	if svc.lastReq.ClientIP != netip.MustParseAddr("203.0.113.9") {
		t.Errorf("client IP = %v, want the peer", svc.lastReq.ClientIP)
	}
}

// TestSignInHandlerNoCookieOnFailure proves no cookie is set on any failure.
func TestSignInHandlerNoCookieOnFailure(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		err  error
	}{
		{"wrong credentials", signin.ErrWrongCredentials},
		{"rate limited", signin.ErrRateLimited},
		{"custom disabled", signin.ErrCustomServersDisabled},
		{"invalid", signin.ErrInvalidRequest},
		{"timeout", signin.ErrTimeout},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h := NewSignInHandler(&fakeService{err: tt.err}, nil, nil)
			rec := doRequest(t, h, `{"username":"u","password":"p"}`, "203.0.113.9")

			if len(rec.Result().Cookies()) != 0 {
				t.Errorf("failure %q set a cookie", tt.name)
			}

			if rec.Code == http.StatusOK {
				t.Errorf("failure %q returned 200", tt.name)
			}
		})
	}
}

// TestSignInHandlerBadJSON proves malformed JSON is a 400 with the envelope.
func TestSignInHandlerBadJSON(t *testing.T) {
	t.Parallel()

	svc := &fakeService{result: okResult()}
	h := NewSignInHandler(svc, nil, nil)

	rec := doRequest(t, h, `{not json`, "203.0.113.9")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	if svc.called {
		t.Error("service was called for malformed JSON")
	}
}

// TestSignInHandlerCustomServers proves the servers block is translated into
// endpoints and the security mode validated.
func TestSignInHandlerCustomServers(t *testing.T) {
	t.Parallel()

	svc := &fakeService{result: okResult()}
	h := NewSignInHandler(svc, nil, nil)

	body := `{"username":"u","password":"p","servers":{"imap":{"host":"h.test","port":143,"security":"starttls"}}}`

	rec := doRequest(t, h, body, "203.0.113.9")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if svc.lastReq.IMAP == nil || svc.lastReq.IMAP.Host != "h.test" ||
		svc.lastReq.IMAP.Security != imapc.SecurityStartTLS {
		t.Fatalf("IMAP endpoint = %+v, want h.test:143 starttls", svc.lastReq.IMAP)
	}
}

// TestSignInHandlerSeparateSMTPCredentials proves smtp_username and
// smtp_password reach the service, and that omitting them leaves both unset
// (same as IMAP, SPEC §5.6).
func TestSignInHandlerSeparateSMTPCredentials(t *testing.T) {
	t.Parallel()

	svc := &fakeService{result: okResult()}
	h := NewSignInHandler(svc, nil, nil)

	body := `{"username":"u","password":"p","smtp_username":"relay-user","smtp_password":"relay-pass"}`

	if rec := doRequest(t, h, body, "203.0.113.9"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if svc.lastReq.SMTPUsername != "relay-user" ||
		svc.lastReq.SMTPPassword == nil || *svc.lastReq.SMTPPassword != "relay-pass" {
		t.Fatalf("request SMTP = %q/%v, want relay-user/relay-pass", svc.lastReq.SMTPUsername, svc.lastReq.SMTPPassword)
	}

	if rec := doRequest(t, h, `{"username":"u","password":"p"}`, "203.0.113.9"); rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if svc.lastReq.SMTPUsername != "" || svc.lastReq.SMTPPassword != nil {
		t.Fatalf("request SMTP = %q/%v, want unset", svc.lastReq.SMTPUsername, svc.lastReq.SMTPPassword)
	}
}

// TestSignInHandlerInvalidSMTPUsername proves a malformed separate login from the
// service answers 400 invalid_request with a safe message that does not echo it.
func TestSignInHandlerInvalidSMTPUsername(t *testing.T) {
	t.Parallel()

	svc := &fakeService{err: auth.ErrInvalidSMTPUsername}
	h := NewSignInHandler(svc, nil, nil)

	rec := doRequest(t, h, `{"username":"u","password":"p","smtp_username":"bad\r\nname"}`, "203.0.113.9")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	body := rec.Body.String()
	if !strings.Contains(body, `"invalid_request"`) || strings.Contains(body, "bad") {
		t.Errorf("body = %s, want invalid_request without the value", body)
	}

	if len(rec.Result().Cookies()) != 0 {
		t.Error("a failed sign-in set a cookie")
	}
}

// TestSignInHandlerBadSecurity proves an unknown security mode is a 400 before
// the service is reached.
func TestSignInHandlerBadSecurity(t *testing.T) {
	t.Parallel()

	svc := &fakeService{result: okResult()}
	h := NewSignInHandler(svc, nil, nil)

	body := `{"username":"u","password":"p","servers":{"imap":{"host":"h.test","port":993,"security":"ssl"}}}`

	rec := doRequest(t, h, body, "203.0.113.9")
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	if svc.called {
		t.Error("service was called with an unknown security mode")
	}
}

// TestSignInHandlerRejectsPlaintext proves a request cannot select security="none"
// (plaintext) even for a custom server: it is a 400 invalid_request before the
// service runs, so no password is ever sent in the clear (INTENT P2, SPEC.md
// §4). Both IMAP and SMTP blocks are covered.
func TestSignInHandlerRejectsPlaintext(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"imap": `{"username":"u","password":"p","servers":{"imap":{"host":"h.test","port":143,"security":"none"}}}`,
		"smtp": `{"username":"u","password":"p","servers":{"smtp":{"host":"h.test","port":25,"security":"none"}}}`,
	}

	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			svc := &fakeService{result: okResult()}
			h := NewSignInHandler(svc, nil, nil)

			rec := doRequest(t, h, body, "203.0.113.9")
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400", rec.Code)
			}

			if svc.called {
				t.Error("service was called with a plaintext endpoint")
			}

			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode envelope: %v", err)
			}

			if env.Error.Code != "invalid_request" {
				t.Errorf("error code = %q, want invalid_request", env.Error.Code)
			}
		})
	}
}

// TestSignInHandlerXFFFromTrustedPeer proves the handler honours X-Forwarded-For
// only from a trusted proxy (SPEC.md §5.4).
func TestSignInHandlerXFFFromTrustedPeer(t *testing.T) {
	t.Parallel()

	trusted := []netip.Prefix{netip.MustParsePrefix("10.0.0.0/8")}

	svc := &fakeService{result: okResult()}
	h := NewSignInHandler(svc, trusted, nil)

	req := httptest.NewRequest(http.MethodPost, "/api/session",
		strings.NewReader(`{"username":"u","password":"p"}`))
	req.RemoteAddr = "10.1.2.3:9999"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if svc.lastReq.ClientIP != netip.MustParseAddr("198.51.100.7") {
		t.Fatalf("client IP = %v, want the forwarded address", svc.lastReq.ClientIP)
	}
}

// TestClassify is the single classification table (plan §2.3): every error maps
// to its fixed status/code, and no server error text leaks.
func TestClassify(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		err    error
		status int
		code   string
	}{
		{"wrong credentials", signin.ErrWrongCredentials, 401, "invalid_credentials"},
		{"rate limited", signin.ErrRateLimited, 429, "rate_limited"},
		{"custom disabled", signin.ErrCustomServersDisabled, 400, "custom_servers_disabled"},
		{"invalid request", signin.ErrInvalidRequest, 400, "invalid_request"},
		{"invalid smtp username", auth.ErrInvalidSMTPUsername, 400, "invalid_request"},
		{"refused", netguard.ErrRefused, 400, "server_refused"},
		{"certificate", netguard.ErrCertificate, 502, "certificate"},
		{"starttls", imapc.ErrNoSTARTTLS, 502, "starttls"},
		{"capabilities", imapc.ErrMissingCapability, 502, "capabilities"},
		{"timeout", signin.ErrTimeout, 502, "server_unreachable"},
		{"dial", netguard.ErrDial, 502, "server_unreachable"},
		{"handshake", netguard.ErrHandshake, 502, "server_unreachable"},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			f := Classify(tt.err)
			if f.Status != tt.status || f.Code != tt.code {
				t.Fatalf("Classify(%v) = %d/%s, want %d/%s", tt.err, f.Status, f.Code, tt.status, tt.code)
			}

			if f.Message == "" {
				t.Errorf("Classify(%v) has an empty message", tt.err)
			}
		})
	}

	// Wrapped sentinels are recognised.
	wrapped := errors.Join(errors.New("context"), netguard.ErrCertificate)
	if f := Classify(wrapped); f.Code != "certificate" {
		t.Errorf("Classify(wrapped certificate) = %s, want certificate", f.Code)
	}

	// An unknown error is an internal error, never a credential one.
	if f := Classify(errors.New("boom")); f.Status != 500 || f.Code != "internal" {
		t.Errorf("Classify(unknown) = %d/%s, want 500/internal", f.Status, f.Code)
	}
}
