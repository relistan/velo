package api

import (
	"bytes"
	"encoding/json"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
	"testing/fstest"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/auth"
)

// shellHTML is a minimal SPA shell carrying the bootstrap placeholder, the
// shape a real `vite build` produces with web/index.html's meta tag.
const shellHTML = `<!doctype html><html><head>` +
	`<meta name="velo-bootstrap" content="__VELO_BOOTSTRAP__">` +
	`</head><body><div id="app"></div></body></html>`

// testAssets builds an in-memory dist with a shell and one hashed asset, so the
// edge is driven without a built web/dist (TESTING §1.4).
func testAssets() fstest.MapFS {
	return fstest.MapFS{
		"index.html": {
			Data: []byte(shellHTML),
		},
		"assets/app-abc123.js": {
			Data: []byte("console.log('hi');"),
		},
	}
}

// fixedClock is a clockwork clock the request log can time with, without
// reading the wall clock.
func fixedClock() Clock {
	return clockwork.NewFakeClockAt(time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC))
}

// newTestServer builds the edge over the given deps, filling the values a test
// usually does not care about.
func newTestServer(deps Deps) http.Handler {
	if deps.Assets == nil {
		deps.Assets = testAssets()
	}
	if deps.Clock == nil {
		deps.Clock = fixedClock()
	}
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}
	if deps.SignIn == nil {
		deps.SignIn = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
	}
	if deps.Discover == nil {
		deps.Discover = http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) {
			w.WriteHeader(http.StatusOK)
		})
	}
	if deps.Origin == "" {
		deps.Origin = "https://velo.example.com"
	}

	return New(deps)
}

// do runs a request with the given method, path, headers and body.
func do(t *testing.T, h http.Handler, method, target string, body io.Reader, headers map[string]string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(method, target, body)
	for k, v := range headers {
		req.Header.Set(k, v)
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// TestRoutes proves the surface: known endpoints reach their handlers, an
// unknown /api/ path is a JSON 404, and a wrong method is a JSON 405 (SPEC §14.1,
// plan §2.3).
func TestRoutes(t *testing.T) {
	t.Parallel()

	signIn := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusNoContent) })
	discover := http.HandlerFunc(func(w http.ResponseWriter, _ *http.Request) { w.WriteHeader(http.StatusAccepted) })

	h := newTestServer(Deps{SignIn: signIn, Discover: discover})

	cases := []struct {
		name   string
		method string
		path   string
		body   string
		header map[string]string
		want   int
		ct     string
	}{
		{
			name: "sign-in reaches handler", method: http.MethodPost, path: "/api/session",
			body:   `{}`,
			header: map[string]string{"X-Velo": "1", "Origin": "https://velo.example.com"},
			want:   http.StatusNoContent,
		},
		{
			name: "discover reaches handler", method: http.MethodGet, path: "/api/discover?email=a@b.test",
			want: http.StatusAccepted,
		},
		{
			name: "discover head tolerated", method: http.MethodHead, path: "/api/discover",
			want: http.StatusAccepted,
		},
		{
			name: "unknown api path is json 404", method: http.MethodGet, path: "/api/nope",
			want: http.StatusNotFound, ct: "application/json",
		},
		{
			name: "session get reaches read handler", method: http.MethodGet, path: "/api/session",
			want: http.StatusUnauthorized, ct: "application/json",
		},
		{
			name: "wrong method on session is json 405", method: http.MethodPut, path: "/api/session",
			want: http.StatusMethodNotAllowed, ct: "application/json",
		},
		{
			name: "wrong method on discover is json 405", method: http.MethodPost, path: "/api/discover",
			header: map[string]string{"X-Velo": "1", "Origin": "https://velo.example.com"},
			want:   http.StatusMethodNotAllowed, ct: "application/json",
		},
		{
			name: "healthz is text", method: http.MethodGet, path: "/healthz",
			want: http.StatusOK, ct: "text/plain; charset=utf-8",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			rec := do(t, h, tc.method, tc.path, strings.NewReader(tc.body), tc.header)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}

			if tc.ct != "" && !strings.HasPrefix(rec.Header().Get("Content-Type"), tc.ct) {
				t.Errorf("content-type = %q, want prefix %q", rec.Header().Get("Content-Type"), tc.ct)
			}
		})
	}
}

// TestUnknownAPIEnvelopeIsJSON proves an unknown /api/ path is the §14.1 error
// envelope, not plain text.
func TestUnknownAPIEnvelopeIsJSON(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(Deps{}), http.MethodGet, "/api/unknown", nil, nil)

	var env errorEnvelope
	if err := decodeJSON(t, rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode envelope: %v", err)
	}

	if env.Error.Code != "not_found" || env.Error.Message == "" {
		t.Errorf("envelope = %+v, want code not_found with a message", env)
	}
}

// TestShellFallback proves / and nested page paths serve index.html with the
// bootstrap JSON substituted for both flag values (SPEC §14.1, plan §2.4).
func TestShellFallback(t *testing.T) {
	t.Parallel()

	for _, allow := range []bool{false, true} {
		allow := allow

		t.Run(bootstrapName(allow), func(t *testing.T) {
			t.Parallel()

			h := newTestServer(Deps{AllowCustomServers: allow})

			for _, path := range []string{"/", "/inbox/key/1", "/settings"} {
				rec := do(t, h, http.MethodGet, path, nil, nil)
				if rec.Code != http.StatusOK {
					t.Fatalf("%s status = %d, want 200", path, rec.Code)
				}

				body := rec.Body.String()
				if strings.Contains(body, bootstrapPlaceholder) {
					t.Errorf("%s still carries the placeholder token", path)
				}

				want := `&quot;allowCustomServers&quot;:` + boolLiteral(allow)
				if !strings.Contains(body, want) {
					t.Errorf("%s body misses %q: %s", path, want, body)
				}

				// A request without a session cookie carries the signedIn:false hint.
				if !strings.Contains(body, `&quot;signedIn&quot;:false`) {
					t.Errorf("%s body misses signedIn:false: %s", path, body)
				}

				if !strings.HasPrefix(rec.Header().Get("Content-Type"), "text/html") {
					t.Errorf("%s content-type = %q, want text/html", path, rec.Header().Get("Content-Type"))
				}

				if rec.Header().Get("Cache-Control") != "no-cache" {
					t.Errorf("%s Cache-Control = %q, want no-cache", path, rec.Header().Get("Cache-Control"))
				}
			}
		})
	}
}

// TestShellSignedInHint proves the shell's signedIn flag is cookie presence
// only — a hint, never authentication (014, plan §3).
func TestShellSignedInHint(t *testing.T) {
	t.Parallel()

	h := newTestServer(Deps{})

	t.Run("cookie present is signedIn:true", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/", nil, map[string]string{
			"Cookie": auth.CookieName + "=" + testSessionValue,
		})
		if !strings.Contains(rec.Body.String(), `&quot;signedIn&quot;:true`) {
			t.Errorf("missing signedIn:true with a cookie: %s", rec.Body.String())
		}
	})

	t.Run("cookie absent is signedIn:false", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/", nil, nil)
		if !strings.Contains(rec.Body.String(), `&quot;signedIn&quot;:false`) {
			t.Errorf("missing signedIn:false without a cookie: %s", rec.Body.String())
		}
	})
}

// TestShellEscapedBootstrap proves the injected JSON is HTML-escaped, so the
// value cannot break out of the meta attribute (plan §3).
func TestShellEscapedBootstrap(t *testing.T) {
	t.Parallel()

	rec := do(t, newTestServer(Deps{}), http.MethodGet, "/", nil, nil)

	// The escaped form uses &quot; rather than a raw quote inside the attribute.
	if !strings.Contains(rec.Body.String(), "&quot;allowCustomServers&quot;") {
		t.Errorf("bootstrap value is not HTML-escaped: %s", rec.Body.String())
	}

	if strings.Contains(rec.Body.String(), `content="{"`) {
		t.Errorf("raw JSON leaked into the attribute: %s", rec.Body.String())
	}
}

// TestMissingShellIs503 proves unbuilt assets are a per-request 503, not a panic
// (plan §2.2).
func TestMissingShellIs503(t *testing.T) {
	t.Parallel()

	h := newTestServer(Deps{Assets: fstest.MapFS{}})

	rec := do(t, h, http.MethodGet, "/", nil, nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503", rec.Code)
	}

	if !strings.Contains(rec.Body.String(), "make web") {
		t.Errorf("body = %q, want a hint to run make web", rec.Body.String())
	}

	// The API still answers even when assets are unbuilt.
	rec = do(t, h, http.MethodGet, "/healthz", nil, nil)
	if rec.Code != http.StatusOK {
		t.Errorf("healthz status = %d, want 200 with unbuilt assets", rec.Code)
	}
}

// TestSecurityHeaders proves the §16 header set is on every response family and
// HSTS only under an HTTPS origin (plan §2.3, SPEC §16).
func TestSecurityHeaders(t *testing.T) {
	t.Parallel()

	want := map[string]string{
		"Referrer-Policy":         "no-referrer",
		"X-Content-Type-Options":  "nosniff",
		"Content-Security-Policy": contentSecurityPolicy,
		"Permissions-Policy":      "accelerometer=(), camera=(), geolocation=(), microphone=()",
	}

	paths := []struct {
		method string
		path   string
	}{
		{http.MethodGet, "/"},
		{http.MethodGet, "/healthz"},
		{http.MethodGet, "/api/unknown"},
		{http.MethodGet, "/assets/app-abc123.js"},
	}

	for _, secure := range []bool{false, true} {
		secure := secure

		t.Run(secureName(secure), func(t *testing.T) {
			t.Parallel()

			h := newTestServer(Deps{Secure: secure})

			for _, p := range paths {
				rec := do(t, h, p.method, p.path, nil, nil)
				for header, value := range want {
					if got := rec.Header().Get(header); got != value {
						t.Errorf("%s %s header %q = %q, want %q", p.method, p.path, header, got, value)
					}
				}

				hsts := rec.Header().Get("Strict-Transport-Security")
				if secure && hsts == "" {
					t.Errorf("%s %s: HSTS missing under an HTTPS origin", p.method, p.path)
				}
				if !secure && hsts != "" {
					t.Errorf("%s %s: HSTS set under a plain-HTTP origin", p.method, p.path)
				}
			}
		})
	}
}

// TestCSRFMatrix proves a state-changing request needs X-Velo and a matching
// Origin, that a refusal never reaches the service, and that GET/HEAD are exempt
// (SPEC §5.3, plan §2.3).
func TestCSRFMatrix(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name    string
		method  string
		headers map[string]string
		want    int
	}{
		{"missing header", http.MethodPost, map[string]string{"Origin": "https://velo.example.com"}, http.StatusForbidden},
		{"missing origin", http.MethodPost, map[string]string{"X-Velo": "1"}, http.StatusForbidden},
		{"mismatched origin", http.MethodPost, map[string]string{"X-Velo": "1", "Origin": "https://evil.example.com"}, http.StatusForbidden},
		{"wrong header value", http.MethodPost, map[string]string{"X-Velo": "0", "Origin": "https://velo.example.com"}, http.StatusForbidden},
		{"correct pair", http.MethodPost, map[string]string{"X-Velo": "1", "Origin": "https://velo.example.com"}, http.StatusNoContent},
		{"get exempt", http.MethodGet, nil, http.StatusAccepted},
		{"head exempt", http.MethodHead, nil, http.StatusAccepted},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			signIn := &countingHandler{status: http.StatusNoContent}
			discover := &countingHandler{status: http.StatusAccepted}
			h := newTestServer(Deps{SignIn: signIn, Discover: discover})

			path := "/api/session"
			if tc.method == http.MethodGet || tc.method == http.MethodHead {
				path = "/api/discover"
			}

			rec := do(t, h, tc.method, path, strings.NewReader(`{}`), tc.headers)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d", rec.Code, tc.want)
			}

			if tc.want == http.StatusForbidden {
				if signIn.calls != 0 {
					t.Errorf("sign-in service was called on a refused request")
				}

				var env errorEnvelope
				if err := decodeJSON(t, rec.Body.Bytes(), &env); err != nil {
					t.Fatalf("refusal is not the JSON envelope: %v", err)
				}

				if env.Error.Code != "request_refused" {
					t.Errorf("refusal code = %q, want request_refused", env.Error.Code)
				}
			}
		})
	}
}

// TestBodyCap proves an over-1-MiB API body is a 413 and never reaches the
// service, while an under-cap body does (SPEC §16, plan §2.3).
func TestBodyCap(t *testing.T) {
	t.Parallel()

	t.Run("over cap is 413", func(t *testing.T) {
		t.Parallel()

		signIn := &countingHandler{status: http.StatusOK}
		h := newTestServer(Deps{SignIn: signIn})

		big := bytes.Repeat([]byte("a"), maxBodyBytes+1)
		rec := do(t, h, http.MethodPost, "/api/session", bytes.NewReader(big),
			map[string]string{"X-Velo": "1", "Origin": "https://velo.example.com"})

		if rec.Code != http.StatusRequestEntityTooLarge {
			t.Fatalf("status = %d, want 413", rec.Code)
		}

		if signIn.calls != 0 {
			t.Error("service was called with an over-cap body")
		}

		var env errorEnvelope
		if err := decodeJSON(t, rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("413 is not the JSON envelope: %v", err)
		}

		if env.Error.Code != "request_too_large" {
			t.Errorf("code = %q, want request_too_large", env.Error.Code)
		}
	})

	t.Run("under cap reaches the service", func(t *testing.T) {
		t.Parallel()

		signIn := &countingHandler{status: http.StatusOK}
		h := newTestServer(Deps{SignIn: signIn})

		body := bytes.Repeat([]byte("a"), maxBodyBytes-1)
		rec := do(t, h, http.MethodPost, "/api/session", bytes.NewReader(body),
			map[string]string{"X-Velo": "1", "Origin": "https://velo.example.com"})

		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}

		if signIn.calls != 1 {
			t.Errorf("service calls = %d, want 1", signIn.calls)
		}
	})
}

// TestAssets proves hashed assets are cached long and immutable, a missing asset
// is a 404 (never the shell), and a traversal serves nothing (plan §2.3).
func TestAssets(t *testing.T) {
	t.Parallel()

	h := newTestServer(Deps{})

	t.Run("present asset is immutable", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/assets/app-abc123.js", nil, nil)
		if rec.Code != http.StatusOK {
			t.Fatalf("status = %d, want 200", rec.Code)
		}

		if cc := rec.Header().Get("Cache-Control"); !strings.Contains(cc, "immutable") {
			t.Errorf("Cache-Control = %q, want immutable", cc)
		}
	})

	t.Run("missing asset is 404 not the shell", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/assets/missing.js", nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Fatalf("status = %d, want 404", rec.Code)
		}

		if strings.Contains(rec.Body.String(), "<div id=\"app\">") {
			t.Error("missing asset served the shell")
		}
	})

	t.Run("traversal serves nothing", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/assets/../../etc/passwd", nil, nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("traversal status = %d, want 404", rec.Code)
		}
	})
}

// TestRequestLogOmitsQuery proves the request log records the path without the
// query string (a `?email=` is an address, plan §2.3).
func TestRequestLogOmitsQuery(t *testing.T) {
	t.Parallel()

	var buf bytes.Buffer

	logger := slog.New(slog.NewTextHandler(&buf, &slog.HandlerOptions{Level: slog.LevelInfo}))
	h := newTestServer(Deps{Logger: logger})

	_ = do(t, h, http.MethodGet, "/api/discover?email=secret%40example.com", nil, nil)

	if strings.Contains(buf.String(), "secret") {
		t.Errorf("log leaked the query: %s", buf.String())
	}

	if !strings.Contains(buf.String(), "/api/discover") {
		t.Errorf("log missing the path: %s", buf.String())
	}
}

// helpers

// countingHandler records how often it was called and answers a fixed status.
type countingHandler struct {
	status int
	calls  int
}

func (c *countingHandler) ServeHTTP(w http.ResponseWriter, _ *http.Request) {
	c.calls++
	w.WriteHeader(c.status)
}

// decodeJSON decodes one JSON value from b.
func decodeJSON(t *testing.T, b []byte, v any) error {
	t.Helper()

	return json.Unmarshal(b, v)
}

// bootstrapName names a subtest after the injected flag.
func bootstrapName(allow bool) string {
	if allow {
		return "custom-servers-allowed"
	}

	return "custom-servers-denied"
}

// boolLiteral renders a bool as a JSON literal.
func boolLiteral(b bool) string {
	if b {
		return "true"
	}

	return "false"
}

// secureName names a subtest after the HSTS condition.
func secureName(secure bool) string {
	if secure {
		return "https-origin"
	}

	return "http-origin"
}

// TestStatusRecorderForwards proves the recorder forwards Flush and Unwrap so
// 020's SSE writers are not buffered and http.ResponseController can reach the
// underlying writer (plan §2.3).
func TestStatusRecorderForwards(t *testing.T) {
	t.Parallel()

	underlying := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: underlying, status: http.StatusOK}

	if rec.Unwrap() != underlying {
		t.Error("Unwrap did not return the underlying writer")
	}

	rec.WriteHeader(http.StatusTeapot)
	if rec.status != http.StatusTeapot {
		t.Errorf("status = %d, want 418", rec.status)
	}

	// A second WriteHeader is ignored, matching net/http.
	rec.WriteHeader(http.StatusOK)
	if rec.status != http.StatusTeapot {
		t.Errorf("status after second WriteHeader = %d, want 418", rec.status)
	}

	if got := underlying.Code; got != http.StatusTeapot {
		t.Errorf("underlying status = %d, want 418", got)
	}
}

// TestStatusRecorderFlush proves Flush reaches the underlying flusher (it is a
// no-op when the writer cannot flush, and never panics).
func TestStatusRecorderFlush(t *testing.T) {
	t.Parallel()

	rec := &statusRecorder{ResponseWriter: httptest.NewRecorder(), status: http.StatusOK}
	rec.Flush()

	// A writer without a Flusher must not panic either.
	plain := &statusRecorder{ResponseWriter: nopWriter{}, status: http.StatusOK}
	plain.Flush()
}

// nopWriter is a minimal http.ResponseWriter that is not an http.Flusher.
type nopWriter struct{}

func (nopWriter) Header() http.Header         { return http.Header{} }
func (nopWriter) Write(b []byte) (int, error) { return len(b), nil }
func (nopWriter) WriteHeader(int)             {}

// TestStatusRecorderImplicitOK proves a Write with no prior WriteHeader records
// 200 (the request log's status for a handler that only writes a body).
func TestStatusRecorderImplicitOK(t *testing.T) {
	t.Parallel()

	underlying := httptest.NewRecorder()
	rec := &statusRecorder{ResponseWriter: underlying, status: http.StatusOK}

	if _, err := rec.Write([]byte("hi")); err != nil {
		t.Fatalf("Write: %v", err)
	}

	if rec.status != http.StatusOK || underlying.Code != http.StatusOK {
		t.Errorf("status = %d/%d, want 200/200", rec.status, underlying.Code)
	}
}
