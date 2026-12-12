package api

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"sort"
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/imapc"
	"velo/internal/signin"
)

// The golden files under testdata/api/ are the contract 006's FakeApi replays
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
				autogold.Dir("testdata/api"), autogold.Name("signin_"+sc.name))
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
