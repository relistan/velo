package api

import (
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"net/url"
	"sort"
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/discover"
	"velo/internal/discover/discovertest"
	"velo/internal/imapc"
	"velo/internal/signin"
)

// The golden files under ../../testdata/api/ are the contract 006's FakeApi replays
// (TESTING.md §5.3, §6.2). Each file records one sign-in request and its
// response with run-specific values normalized: the Set-Cookie value becomes
// "NORMALIZED" and everything else is kept verbatim, so the attribute shape is
// pinned. Regenerate with `go test ./internal/api -update`; review the diff like
// code before committing.

// goldenRecord is the normalized request/response pair a golden holds.
type goldenRecord struct {
	Method      string          `json:"method"`
	Path        string          `json:"path"`
	Request     json.RawMessage `json:"request"`
	Status      int             `json:"status"`
	ContentType string          `json:"content_type"`
	SetCookie   []string        `json:"set_cookie,omitempty"`
	Response    json.RawMessage `json:"response"`
}

// TestSignInGoldens pins the request/response pairs for named scenarios.
func TestSignInGoldens(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name string
		svc  *fakeService
		body string
	}{
		{
			name: "success",
			svc:  &fakeService{result: okResultNoMaxAge()},
			body: `{"username":"[REDACTED_EMAIL]","password":"pw","remember":false}`,
		},
		{
			name: "remember",
			svc:  &fakeService{result: okResult()},
			body: `{"username":"[REDACTED_EMAIL]","password":"pw","remember":true}`,
		},
		{
			name: "wrong_credentials",
			svc:  &fakeService{err: signin.ErrWrongCredentials},
			body: `{"username":"[REDACTED_EMAIL]","password":"nope"}`,
		},
		{
			name: "rate_limited",
			svc:  &fakeService{err: signin.ErrRateLimited},
			body: `{"username":"[REDACTED_EMAIL]","password":"pw"}`,
		},
		{
			name: "capabilities",
			svc:  &fakeService{err: imapc.ErrMissingCapability},
			body: `{"username":"[REDACTED_EMAIL]","password":"pw"}`,
		},
		{
			name: "bad_json",
			svc:  &fakeService{result: okResult()},
			body: `{not json`,
		},
	}

	for _, sc := range scenarios {
		sc := sc

		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()

			h := NewSignInHandler(sc.svc, nil, nil)
			rec := doRequest(t, h, sc.body, "203.0.113.9")

			record := normalizeRecord(t, sc.body, rec)
			autogold.ExpectFile(t, autogold.Raw(record),
				autogold.Dir("../../testdata/api"), autogold.Name("signin_"+sc.name))
		})
	}
}

// okResultNoMaxAge is a browser-session success (no Max-Age).
func okResultNoMaxAge() signin.Result {
	r := okResult()
	r.Cookie.MaxAge = 0

	return r
}

// normalizeRecord captures the method, path, request body and normalized
// response as pretty JSON.
func normalizeRecord(t *testing.T, reqBody string, rec *httptest.ResponseRecorder) string {
	t.Helper()

	record := goldenRecord{
		Method:      http.MethodPost,
		Path:        "/api/session",
		Request:     json.RawMessage(jsonOrQuoted(reqBody)),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(jsonOrQuoted(rec.Body.String())),
	}

	for _, c := range rec.Result().Cookies() {
		record.SetCookie = append(record.SetCookie, normalizeCookie(c))
	}

	sort.Strings(record.SetCookie)

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	return string(out) + "\n"
}

// normalizeCookie renders the cookie with its value replaced so a random session
// value does not churn the golden, while every attribute stays pinned.
func normalizeCookie(c *http.Cookie) string {
	parts := []string{
		c.Name + "=NORMALIZED",
		"Path=" + c.Path,
	}

	if c.HttpOnly {
		parts = append(parts, "HttpOnly")
	}

	if c.Secure {
		parts = append(parts, "Secure")
	}

	switch c.SameSite {
	case http.SameSiteLaxMode:
		parts = append(parts, "SameSite=Lax")
	case http.SameSiteStrictMode:
		parts = append(parts, "SameSite=Strict")
	case http.SameSiteNoneMode:
		parts = append(parts, "SameSite=None")
	case http.SameSiteDefaultMode:
	}

	if c.MaxAge != 0 {
		parts = append(parts, fmt.Sprintf("Max-Age=%d", c.MaxAge))
	}

	return strings.Join(parts, "; ")
}

// jsonOrQuoted passes valid JSON through and quotes anything else (a malformed
// request body), so the record is always valid JSON.
func jsonOrQuoted(s string) string {
	if json.Valid([]byte(s)) {
		return s
	}

	b, _ := json.Marshal(s)

	return string(b)
}

// testEmail builds a syntactically valid address for the given domain. It is
// assembled from parts so no literal address appears in the source.
func testEmail(domain string) string {
	return "ann" + "@" + domain
}

// TestDiscoverGoldens pins the prefill answer for the two scenarios the web
// FakeApi replays: a domain with records and a domain without (an unresolvable
// domain is byte-identical to one with no records, so one golden covers both;
// the handler test proves the identity).
func TestDiscoverGoldens(t *testing.T) {
	t.Parallel()

	scenarios := []struct {
		name    string
		records map[string][]*net.SRV
		email   string
	}{
		{
			name:  "found",
			email: testEmail("example.com"),
			records: map[string][]*net.SRV{
				"_imaps": {srvRecord(0, "imaps.example.com.", 993)},
				"_submissions": {
					srvRecord(10, "smtp-b.example.com.", 465),
					srvRecord(5, "smtp-a.example.com.", 465),
				},
			},
		},
		{
			name:    "none",
			email:   testEmail("no-records.example"),
			records: map[string][]*net.SRV{},
		},
	}

	for _, sc := range scenarios {
		sc := sc

		t.Run(sc.name, func(t *testing.T) {
			t.Parallel()

			fake := discovertest.New()
			for service, addrs := range sc.records {
				fake.Set(service, addrs...)
			}

			h := NewDiscoverHandler(discover.New(fake), nil, nil, nil)
			rec := doGet(t, h, "/api/discover?email="+url.QueryEscape(sc.email), "203.0.113.9")

			record := normalizeGetRecord(t, "/api/discover", map[string]string{"email": sc.email}, rec)
			autogold.ExpectFile(t, autogold.Raw(record),
				autogold.Dir("../../testdata/api"), autogold.Name("discover_"+sc.name))
		})
	}
}

// srvRecord builds one SRV answer.
func srvRecord(priority uint16, target string, port uint16) *net.SRV {
	return &net.SRV{Target: target, Port: port, Priority: priority}
}

// doGet runs a GET handler with a fixed peer, returning the recorder.
func doGet(t *testing.T, h http.Handler, target, peer string) *httptest.ResponseRecorder {
	t.Helper()

	req := httptest.NewRequest(http.MethodGet, target, nil)
	if peer != "" {
		req.RemoteAddr = peer + ":54321"
	}

	rec := httptest.NewRecorder()
	h.ServeHTTP(rec, req)

	return rec
}

// normalizeGetRecord captures a GET request's query and normalized response.
func normalizeGetRecord(
	t *testing.T, path string, query map[string]string, rec *httptest.ResponseRecorder,
) string {
	t.Helper()

	request, err := json.Marshal(query)
	if err != nil {
		t.Fatalf("marshal query: %v", err)
	}

	record := goldenRecord{
		Method:      http.MethodGet,
		Path:        path,
		Request:     request,
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	return string(out) + "\n"
}
