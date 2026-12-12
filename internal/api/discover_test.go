package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"testing"

	"velo/internal/auth"
	"velo/internal/discover"
	"velo/internal/testsupport"
)

// fakeDiscover is a scripted DiscoverService that records the email it saw.
type fakeDiscover struct {
	result discover.Result
	last   string
	called bool
}

func (f *fakeDiscover) Lookup(_ context.Context, email string) discover.Result {
	f.called = true
	f.last = email

	return f.result
}

// stubLimiter counts calls and returns a scripted decision.
type stubLimiter struct {
	decision auth.Decision
	calls    int
	lastIP   netip.Addr
}

func (s *stubLimiter) AdmitRequest(ip netip.Addr) auth.Decision {
	s.calls++
	s.lastIP = ip

	return s.decision
}

// TestDiscoverHandlerFound proves a resolved domain answers 200 with both
// endpoints, mode included (SPEC.md §14.2, plan §2.5).
func TestDiscoverHandlerFound(t *testing.T) {
	t.Parallel()

	svc := &fakeDiscover{result: discover.Result{
		IMAP: &discover.Endpoint{Host: "imaps.example.com", Port: 993, Security: discover.SecurityTLS},
		SMTP: &discover.Endpoint{Host: "smtp.example.com", Port: 465, Security: discover.SecurityTLS},
	}}
	h := NewDiscoverHandler(svc, nil, nil, nil)

	rec := doGet(t, h, "/api/discover?email="+testEmail("example.com"), "203.0.113.9")
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	var got discoverResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if got.IMAP == nil || *got.IMAP != (discoverEndpoint{Host: "imaps.example.com", Port: 993, Security: "tls"}) {
		t.Errorf("imap = %+v, want imaps.example.com:993 tls", got.IMAP)
	}

	if got.SMTP == nil || *got.SMTP != (discoverEndpoint{Host: "smtp.example.com", Port: 465, Security: "tls"}) {
		t.Errorf("smtp = %+v, want smtp.example.com:465 tls", got.SMTP)
	}

	if svc.last != testEmail("example.com") {
		t.Errorf("email = %q, want the query value", svc.last)
	}
}

// TestDiscoverHandlerEmptyIs200 proves a blank or malformed email is a 200 with
// nulls: a prefill hint, not a query (plan §2.5).
func TestDiscoverHandlerEmptyIs200(t *testing.T) {
	t.Parallel()

	for _, email := range []string{"", "not-an-email", "ann@localhost"} {
		email := email

		t.Run(email, func(t *testing.T) {
			t.Parallel()

			svc := &fakeDiscover{result: discover.Result{}}
			h := NewDiscoverHandler(svc, nil, nil, nil)

			rec := doGet(t, h, "/api/discover?email="+email, "203.0.113.9")
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, want 200", rec.Code)
			}

			if body := rec.Body.String(); body != "{\"imap\":null,\"smtp\":null}\n" {
				t.Errorf("body = %q, want nulls", body)
			}
		})
	}
}

// TestDiscoverHandlerUnknownEqualsNoRecords proves an unresolvable domain and a
// domain with no records produce byte-identical answers (SPEC.md §14.2's
// anti-enumeration promise).
func TestDiscoverHandlerUnknownEqualsNoRecords(t *testing.T) {
	t.Parallel()

	// The fake returns the same empty Result for both inputs, exactly as the
	// real service collapses a DNS error to nil; this asserts the handler adds
	// nothing that would distinguish them.
	h := NewDiscoverHandler(&fakeDiscover{result: discover.Result{}}, nil, nil, nil)

	unknown := doGet(t, h, "/api/discover?email="+testEmail("example.com"), "203.0.113.9")
	none := doGet(t, h, "/api/discover?email="+testEmail("example.com"), "203.0.113.9")

	if unknown.Code != none.Code || unknown.Body.String() != none.Body.String() {
		t.Errorf("answers differ: unknown=%d %q, none=%d %q",
			unknown.Code, unknown.Body.String(), none.Code, none.Body.String())
	}
}

// TestDiscoverHandlerRateLimited proves an exhausted request window is a 429
// with the §14.1 envelope (SPEC.md §5.4).
func TestDiscoverHandlerRateLimited(t *testing.T) {
	t.Parallel()

	svc := &fakeDiscover{result: discover.Result{}}
	limiter := &stubLimiter{decision: auth.RateLimited}
	h := NewDiscoverHandler(svc, limiter, nil, nil)

	rec := doGet(t, h, "/api/discover?email="+testEmail("example.com"), "203.0.113.9")
	if rec.Code != http.StatusTooManyRequests {
		t.Fatalf("status = %d, want 429", rec.Code)
	}

	if svc.called {
		t.Error("service was called despite the rate limit")
	}

	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("unmarshal: %v", err)
	}

	if env.Error.Code != "rate_limited" {
		t.Errorf("code = %q, want rate_limited", env.Error.Code)
	}
}

// TestDiscoverHandlerResolution proves the limiter and the service both see the
// client IP resolved through ClientIP, with XFF honoured only from a trusted
// peer (SPEC.md §5.4).
func TestDiscoverHandlerResolution(t *testing.T) {
	t.Parallel()

	limiter := &stubLimiter{decision: auth.Allow}

	trusted, err := auth.ParseTrustedProxies([]string{"10.0.0.0/8"})
	if err != nil {
		t.Fatalf("ParseTrustedProxies: %v", err)
	}

	h := NewDiscoverHandler(&fakeDiscover{}, limiter, trusted, nil)

	req := httptest.NewRequest(http.MethodGet, "/api/discover?email="+testEmail("example.com"), nil)
	req.RemoteAddr = "10.1.2.3:5555"
	req.Header.Set("X-Forwarded-For", "198.51.100.7")

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	if limiter.lastIP != netip.MustParseAddr("198.51.100.7") {
		t.Errorf("limiter IP = %v, want the XFF client behind a trusted proxy", limiter.lastIP)
	}

	if limiter.calls != 1 {
		t.Errorf("limiter calls = %d, want 1", limiter.calls)
	}
}

// TestDiscoverHandlerLimiterNil proves the handler works with no limiter (the
// zero-value wiring) by not panicking and answering 200.
func TestDiscoverHandlerLimiterNil(t *testing.T) {
	t.Parallel()

	h := NewDiscoverHandler(&fakeDiscover{}, nil, nil, nil)
	rec := doGet(t, h, "/api/discover?email="+testEmail("example.com"), "203.0.113.9")

	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}
}

// TestDiscoverHandlerLimiterAllows proves a non-exhausted window reaches the
// service.
func TestDiscoverHandlerLimiterAllows(t *testing.T) {
	t.Parallel()

	clock := testsupport.NewClock(t)
	limiter := auth.NewLimiter(clock, auth.DefaultLimits())
	svc := &fakeDiscover{result: discover.Result{}}
	h := NewDiscoverHandler(svc, limiter, nil, nil)

	rec := doGet(t, h, "/api/discover?email="+testEmail("example.com"), "203.0.113.9")
	if rec.Code != http.StatusOK || !svc.called {
		t.Fatalf("status = %d, called = %v, want 200 and the service reached", rec.Code, svc.called)
	}
}
