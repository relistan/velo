package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/imgproxy"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// This file drives the message body iframe (016, SPEC §13.4): the HTML-only
// responses, the frame headers on every status, the server-side image policy,
// the signed proxy URLs, cid: part paths, the on-open fetch and the sender
// allowlist routes.
//
// Addresses are assembled from parts, never written as one literal, so the
// redaction the repo applies to e-mail literals cannot blur an assertion.

// testAddr builds an address from a local part and a domain.
func testAddr(local, domain string) string {
	return local + "@" + domain
}

// annAddress is the message sender the body tests ingest.
func annAddress() string { return testAddr("ann", "example.test") }

// testCookie is the session cookie header value the fakes accept.
func testCookie() string {
	return auth.CookieName + "=" + testSessionValue
}

// seedBodyInCache ingests one message into INBOX with the given sender and
// returns the handler's cache and the message row.
func seedBodyInCache(
	t *testing.T, c *store.Cache, bodyState, sender string, raw []byte,
) store.CachedMessage {
	t.Helper()

	inbox := seedAPIFolder(t, c, "INBOX", store.RoleInbox)
	when := time.Unix(fixedSeedTime+300, 0).UTC()

	id, _, err := c.IngestMessage(context.Background(), store.IngestMessage{
		Message: store.CachedMessage{
			FolderID: inbox.ID, UID: 1, MessageID: "body@test", Subject: "Body",
			FromName: "Ann", FromAddr: sender, Snippet: "snip",
			InternalDate: when, Date: when, BodyState: bodyState,
		},
		Thread: store.Thread{Key: "bodyThread", SubjectNorm: "body"},
		New:    true,
		Now:    when,
	})
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	if raw != nil {
		if err := c.PutRawMessage(context.Background(), id, raw); err != nil {
			t.Fatalf("PutRawMessage: %v", err)
		}
	}

	msg, err := c.Message(context.Background(), id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	return msg
}

// seededBodyMessage ingests one already-cached message into INBOX and returns the
// handler, the cache, the message row and the fake accounts.
func seededBodyMessage(t *testing.T, raw []byte) (http.Handler, *store.Cache, store.CachedMessage, *fakeAccounts) {
	t.Helper()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, nil)

	msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), raw)

	return h, c, msg, accounts
}

// signedAPIServer seeds one message and rebuilds the edge with a signing image
// proxy wired in.
func signedAPIServer(t *testing.T, raw []byte, signer *imgproxy.Signer) (http.Handler, store.CachedMessage, *fakeAccounts, *store.Cache) {
	t.Helper()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	_, c := newAPITestServer(t, accounts, nil)

	msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), raw)

	h := newTestServer(Deps{
		Auth:       &fakeAuth{userID: 42},
		Accounts:   accounts,
		Workers:    &fakeWorkers{},
		ImageProxy: signer,
	})

	return h, msg, accounts, c
}

// rawHTMLMessage wraps HTML in a minimal RFC 5322 message.
func rawHTMLMessage(body string) []byte {
	return []byte("From: Ann <" + annAddress() + ">\r\n" +
		"To: Bob <" + testAddr("bob", "example.test") + ">\r\n" +
		"Subject: Body\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Message-ID: <body@test>\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"\r\n" + body + "\r\n")
}

// htmlMessagePath builds the iframe request path for a message.
func htmlMessagePath(id int64, query string) string {
	p := "/api/messages/" + strconv.FormatInt(id, 10) + "/html"
	if query != "" {
		p += "?" + query
	}

	return p
}

// extractProxyURL scans the frame document for the first /api/img URL and
// returns it with an HTML attribute escaping of & undone.
func extractProxyURL(t *testing.T, body string) string {
	t.Helper()

	idx := strings.Index(body, "/api/img?")
	if idx < 0 {
		t.Fatalf("no /api/img URL in %q", body)
	}

	rest := body[idx:]

	end := strings.IndexAny(rest, "\"'<> ")
	if end < 0 {
		end = len(rest)
	}

	return strings.ReplaceAll(rest[:end], "&amp;", "&")
}

// assertFrameHeaders checks the frame CSP and the companion headers.
func assertFrameHeaders(t *testing.T, rec *httptest.ResponseRecorder) {
	t.Helper()

	hd := rec.Header()

	if got := hd.Get("Content-Security-Policy"); got != frameCSP {
		t.Errorf("CSP = %q, want the frame policy", got)
	}

	if got := hd.Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q, want no-store", got)
	}

	if got := hd.Get("Referrer-Policy"); got != "no-referrer" {
		t.Errorf("Referrer-Policy = %q, want no-referrer", got)
	}

	if got := hd.Get("X-Content-Type-Options"); got != "nosniff" {
		t.Errorf("X-Content-Type-Options = %q, want nosniff", got)
	}

	if !strings.HasPrefix(hd.Get("Content-Type"), "text/html") {
		t.Errorf("Content-Type = %q, want text/html", hd.Get("Content-Type"))
	}

	if strings.Contains(hd.Get("Content-Security-Policy"), "frame-ancestors") {
		t.Error("frame CSP must not carry frame-ancestors")
	}
}

// TestMessageHTMLHeaders pins the frame headers on success and every error
// status (plan §5, §3).
func TestMessageHTMLHeaders(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name   string
		method string
		path   func(id int64) string
		cookie bool
		want   int
	}{
		{name: "success", method: http.MethodGet, path: func(id int64) string { return htmlMessagePath(id, "") }, cookie: true, want: http.StatusOK},
		{name: "head success", method: http.MethodHead, path: func(id int64) string { return htmlMessagePath(id, "") }, cookie: true, want: http.StatusOK},
		{name: "signed out", method: http.MethodGet, path: func(id int64) string { return htmlMessagePath(id, "") }, cookie: false, want: http.StatusUnauthorized},
		{name: "unknown id", method: http.MethodGet, path: func(int64) string { return htmlMessagePath(9999, "") }, cookie: true, want: http.StatusNotFound},
		{name: "wrong method", method: http.MethodPost, path: func(id int64) string { return htmlMessagePath(id, "") }, cookie: true, want: http.StatusMethodNotAllowed},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// One handler (and its own fakeAuth) per subtest, so the parallel
			// subtests never race a shared authenticator's call counter.
			h, _, msg, _ := seededBodyMessage(t, rawHTMLMessage("<p>Hello</p>"))

			var headers map[string]string
			if tc.cookie {
				headers = map[string]string{"Cookie": testCookie()}
			}

			rec := do(t, h, tc.method, tc.path(msg.ID), nil, headers)
			if rec.Code != tc.want {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.want, rec.Body.String())
			}

			assertFrameHeaders(t, rec)
		})
	}
}

// TestMessageHTMLBodyAndMarker proves a success wraps the rendered fragment with
// the body marker and hidden-image count, and a hostile body renders script-free
// with remote images hidden and counted (plan §5).
func TestMessageHTMLBodyAndMarker(t *testing.T) {
	t.Parallel()

	hostile := `<p>Hi</p><script>alert(1)</script>` +
		`<img src="https://tracker.example/pixel.png">` +
		`<img src="https://tracker.example/other.png">`

	h, _, msg, _ := seededBodyMessage(t, rawHTMLMessage(hostile))

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()

	if !strings.Contains(body, `data-velo-message="1"`) {
		t.Errorf("missing body marker: %s", body)
	}

	if !strings.Contains(body, `data-velo-hidden-images="2"`) {
		t.Errorf("missing hidden-image count 2: %s", body)
	}

	if strings.Contains(strings.ToLower(body), "<script") {
		t.Errorf("script survived into the frame: %s", body)
	}

	// With images hidden, no sender resource URL is emitted at all.
	if strings.Contains(body, "tracker.example") {
		t.Errorf("a raw sender host leaked into the frame with images hidden: %s", body)
	}
}

// TestMessageHTMLErrorDocument proves an error response carries the stable error
// marker and escaped text (plan §2.1).
func TestMessageHTMLErrorDocument(t *testing.T) {
	t.Parallel()

	h, _, msg, _ := seededBodyMessage(t, rawHTMLMessage("<p>Hello</p>"))

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID+100, ""), "", nil)
	if rec.Code != http.StatusNotFound {
		t.Fatalf("status = %d, want 404", rec.Code)
	}

	if !strings.Contains(rec.Body.String(), `data-velo-error="not-found"`) {
		t.Errorf("missing error marker: %s", rec.Body.String())
	}
}

// TestMessageHTMLConsentMintsProxyURL proves ?images=1 mints a signed proxy URL
// that never appears as a direct sender resource URL (plan §5).
func TestMessageHTMLConsentMintsProxyURL(t *testing.T) {
	t.Parallel()

	signer := imgproxy.NewSigner([]byte("test-image-proxy-key-test-image-proxy-key"))
	raw := rawHTMLMessage(`<img src="https://tracker.example/pixel.png">`)

	h, msg, _, _ := signedAPIServer(t, raw, signer)

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, "images=1"), "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	body := rec.Body.String()

	if !strings.Contains(body, "/api/img?") {
		t.Errorf("no signed proxy URL: %s", body)
	}

	// The sender URL must never be a resource attribute: every image loads via
	// the proxy. (The u= parameter carries it percent-encoded by design.)
	if strings.Contains(body, `src="https://`) || strings.Contains(body, `src='https://`) {
		t.Errorf("a sender URL survived as a resource attribute: %s", body)
	}

	if !strings.Contains(body, `data-velo-hidden-images="0"`) {
		t.Errorf("hidden count should be 0 once shown: %s", body)
	}

	// The minted signature verifies for this user and the raw URL.
	signedURL := extractProxyURL(t, body)

	u, err := url.Parse(signedURL)
	if err != nil {
		t.Fatalf("parse proxy URL: %v", err)
	}

	if !signer.Verify(42, u.Query().Get("u"), u.Query().Get("s")) {
		t.Error("minted proxy signature did not verify")
	}
}

// TestMessageHTMLAllowlistGrantsImages proves an allowlisted sender gets proxy
// URLs without ?images=1 (plan §2.2).
func TestMessageHTMLAllowlistGrantsImages(t *testing.T) {
	t.Parallel()

	signer := imgproxy.NewSigner([]byte("test-image-proxy-key-test-image-proxy-key"))
	raw := rawHTMLMessage(`<img src="https://tracker.example/pixel.png">`)

	h, msg, accounts, _ := signedAPIServer(t, raw, signer)

	if err := accounts.AddImageSender(context.Background(), 42, annAddress()); err != nil {
		t.Fatalf("AddImageSender: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if !strings.Contains(rec.Body.String(), "/api/img?") {
		t.Errorf("allowlisted sender got no proxy URL: %s", rec.Body.String())
	}
}

// TestMessageHTMLSettingsAlways proves images="always" grants proxy URLs without
// ?images=1 (plan §2.2).
func TestMessageHTMLSettingsAlways(t *testing.T) {
	t.Parallel()

	signer := imgproxy.NewSigner([]byte("test-image-proxy-key-test-image-proxy-key"))
	raw := rawHTMLMessage(`<img src="https://tracker.example/pixel.png">`)

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	accounts.settings.Images = store.ImagesAlways

	_, c := newAPITestServer(t, accounts, nil)

	msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), raw)

	h := newTestServer(Deps{Auth: &fakeAuth{userID: 42}, Accounts: accounts, Workers: &fakeWorkers{}, ImageProxy: signer})

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if !strings.Contains(rec.Body.String(), "/api/img?") {
		t.Errorf("images=always got no proxy URL: %s", rec.Body.String())
	}
}

// TestMessageHTMLInlineCID proves a known cid: becomes a part path and an unknown
// one is counted hidden (plan §2.4).
func TestMessageHTMLInlineCID(t *testing.T) {
	t.Parallel()

	known := testAddr("known", "test")
	unknown := testAddr("unknown", "test")

	raw := []byte("From: Ann <" + annAddress() + ">\r\n" +
		"To: Bob <" + testAddr("bob", "example.test") + ">\r\n" +
		"Subject: Body\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Message-ID: <body@test>\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: multipart/related; boundary=\"b\"\r\n" +
		"\r\n" +
		"--b\r\n" +
		"Content-Type: text/html; charset=utf-8\r\n" +
		"\r\n" +
		`<img src="cid:` + known + `"><img src="cid:` + unknown + `">` + "\r\n" +
		"--b\r\n" +
		"Content-Type: image/png\r\n" +
		"Content-ID: <" + known + ">\r\n" +
		"Content-Transfer-Encoding: base64\r\n" +
		"\r\n" +
		"aGVsbG8=\r\n" +
		"--b--\r\n")

	h, c, msg, _ := seededBodyMessage(t, raw)

	if err := c.PutPart(context.Background(), store.Part{
		MessageRowID: msg.ID, Part: "2", ContentType: "image/png", ContentID: known, Inline: true,
	}); err != nil {
		t.Fatalf("PutPart: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	body := rec.Body.String()

	wantPart := "/api/messages/" + strconv.FormatInt(msg.ID, 10) + "/parts/2"
	if !strings.Contains(body, wantPart) {
		t.Errorf("known cid did not become %q: %s", wantPart, body)
	}

	if strings.Contains(body, unknown) {
		t.Errorf("unknown cid leaked: %s", body)
	}

	if !strings.Contains(body, `data-velo-hidden-images="1"`) {
		t.Errorf("unknown cid not counted hidden: %s", body)
	}
}

// TestMessageHTMLFirstOpenFetchesOnce proves a first open (no cached raw) submits
// exactly one fetch job and the second renders from cache (plan §5).
func TestMessageHTMLFirstOpenFetchesOnce(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	_, c := newAPITestServer(t, accounts, workers)

	msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), nil)

	// The fake worker's exec simulates the real fetch: it stores the body and
	// replies with it.
	fetches := 0

	workers.exec = func(j *worker.Job) worker.JobResult {
		fetches++

		raw := rawHTMLMessage("<p>Fetched</p>")
		if err := c.PutRawMessage(context.Background(), j.MessageID, raw); err != nil {
			return worker.JobResult{Err: err}
		}

		return worker.JobResult{Bytes: raw}
	}

	h := newTestServer(Deps{Auth: &fakeAuth{userID: 42}, Accounts: accounts, Workers: workers})

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("first open status = %d, want 200 (body %q)", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), "Fetched") {
		t.Errorf("first open did not render the fetched body: %s", rec.Body.String())
	}

	if fetches != 1 {
		t.Errorf("first open fetched %d times, want 1", fetches)
	}

	rec = authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("second open status = %d, want 200", rec.Code)
	}

	if fetches != 1 {
		t.Errorf("second open refetched; total fetches = %d, want 1", fetches)
	}
}

// TestMessageHTMLRendersABodyTheCacheDidNotKeep proves an open shows the fetched
// message even when the body cap has already evicted it from the cache.
func TestMessageHTMLRendersABodyTheCacheDidNotKeep(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, c := newAPITestServer(t, accounts, workers)

	msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), nil)

	workers.exec = func(*worker.Job) worker.JobResult {
		return worker.JobResult{Bytes: rawHTMLMessage("<p>Fetched</p>")}
	}

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if !strings.Contains(rec.Body.String(), "Fetched") {
		t.Errorf("open did not render the replied body: %s", rec.Body.String())
	}
}

// TestMessageHTMLFetchSentinels proves a fetch-body sentinel becomes the right
// HTML error document (plan §3).
func TestMessageHTMLFetchSentinels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		jobErr   error
		wantCode string
		wantHTTP int
	}{
		{worker.ErrMessageGone, "not-found", http.StatusNotFound},
		{worker.ErrBodyTooLarge, "too-large", http.StatusRequestEntityTooLarge},
		{worker.ErrNoWorker, "syncing", http.StatusServiceUnavailable},
		{worker.ErrMailServer, "mail-server-error", http.StatusBadGateway},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.wantCode, func(t *testing.T) {
			t.Parallel()

			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			workers := &fakeWorkers{exec: func(*worker.Job) worker.JobResult {
				return worker.JobResult{Err: tc.jobErr}
			}}
			_, c := newAPITestServer(t, accounts, workers)

			msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), nil)

			h := newTestServer(Deps{Auth: &fakeAuth{userID: 42}, Accounts: accounts, Workers: workers})

			rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
			if rec.Code != tc.wantHTTP {
				t.Fatalf("status = %d, want %d", rec.Code, tc.wantHTTP)
			}

			if !strings.Contains(rec.Body.String(), `data-velo-error="`+tc.wantCode+`"`) {
				t.Errorf("missing %q marker: %s", tc.wantCode, rec.Body.String())
			}

			assertFrameHeaders(t, rec)
		})
	}
}

// TestMessageHTMLTooLargeBody proves a body above the 2 MiB cap becomes the
// too-large document, not a 500 (plan §2.5).
func TestMessageHTMLTooLargeBody(t *testing.T) {
	t.Parallel()

	big := rawHTMLMessage("<p>" + strings.Repeat("x", (2<<20)+1) + "</p>")
	h, _, msg, _ := seededBodyMessage(t, big)

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Fatalf("status = %d, want 413", rec.Code)
	}

	if !strings.Contains(rec.Body.String(), `data-velo-error="too-large"`) {
		t.Errorf("missing too-large marker: %s", rec.Body.String())
	}
}

// TestSendersAllowlistRoutes proves POST/DELETE normalize, are idempotent, need
// CSRF + auth, and DELETE removes from the store (plan §2.6, §5).
func TestSendersAllowlistRoutes(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	want := testAddr("ann", "example.test")
	path := "/api/senders/" + url.PathEscape("Ann"+strings.ToUpper("")+"@"+"Example.test") + "/images"

	// A POST without CSRF is refused.
	rec := authedRequest(t, h, http.MethodPost, path, "", nil)
	if rec.Code != http.StatusForbidden {
		t.Fatalf("POST without CSRF = %d, want 403", rec.Code)
	}

	// A POST with CSRF normalizes the address to lower case.
	rec = authedRequest(t, h, http.MethodPost, path, "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("POST = %d, want 204 (body %q)", rec.Code, rec.Body.String())
	}

	if got := accounts.senderList(); len(got) != 1 || got[0] != want {
		t.Errorf("allowlist = %v, want [%s]", got, want)
	}

	// A second POST is idempotent.
	rec = authedRequest(t, h, http.MethodPost, path, "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("second POST = %d, want 204", rec.Code)
	}

	if got := accounts.senderList(); len(got) != 1 {
		t.Errorf("duplicate POST added a row: %v", got)
	}

	// DELETE removes it.
	rec = authedRequest(t, h, http.MethodDelete, path, "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE = %d, want 204", rec.Code)
	}

	if got := accounts.senderList(); len(got) != 0 {
		t.Errorf("DELETE left %v", got)
	}

	// DELETE again is idempotent.
	rec = authedRequest(t, h, http.MethodDelete, path, "", mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("second DELETE = %d, want 204", rec.Code)
	}

	// Auth is required.
	rec = do(t, h, http.MethodPost, path, nil, mutationHeaders())
	if rec.Code != http.StatusUnauthorized {
		t.Errorf("POST without a cookie = %d, want 401", rec.Code)
	}
}

// TestRequestLogRedactsSenderAddress proves no address appears in the request
// log for a sender call (plan §2.6, §5). It is the redaction's own proof.
func TestRequestLogRedactsSenderAddress(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
		user:     store.User{ID: 42},
	}

	rec := testsupport.NewRecordingHandler()
	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  &fakeWorkers{},
		Logger:   slog.New(rec),
	})

	addr := testAddr("ann", "example.test")
	path := "/api/senders/" + url.PathEscape(addr) + "/images"

	resp := authedRequest(t, h, http.MethodPost, path, "", mutationHeaders())
	if resp.Code != http.StatusNoContent {
		t.Fatalf("POST = %d, want 204", resp.Code)
	}

	text := rec.Text()
	if strings.Contains(strings.ToLower(text), addr) {
		t.Errorf("the sender address appeared in the log: %s", text)
	}

	if !strings.Contains(text, senderRouteFamily) {
		t.Errorf("the log did not carry the route family %q: %s", senderRouteFamily, text)
	}
}

// TestMessageHTMLSubmitErrorDocument proves a first open whose on-open fetch
// cannot even be submitted (Submit returns ErrNoWorker, an ensure error, …)
// still answers with a closed-set HTML error document, not a blank 200 (review
// B1, plan §2.1).
func TestMessageHTMLSubmitErrorDocument(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		submit   error
		wantCode string
		wantHTTP int
	}{
		{name: "no worker", submit: worker.ErrNoWorker, wantCode: "syncing", wantHTTP: http.StatusServiceUnavailable},
		{name: "ensure failed", submit: errors.New("ensure: boom"), wantCode: "mail-server-error", wantHTTP: http.StatusBadGateway},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			workers := &fakeWorkers{submitErr: tc.submit}
			_, c := newAPITestServer(t, accounts, workers)

			msg := seedBodyInCache(t, c, store.BodyStateNone, annAddress(), nil)

			h := newTestServer(Deps{Auth: &fakeAuth{userID: 42}, Accounts: accounts, Workers: workers})

			rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(msg.ID, ""), "", nil)
			if rec.Code != tc.wantHTTP {
				t.Fatalf("status = %d, want %d (body %q)", rec.Code, tc.wantHTTP, rec.Body.String())
			}

			if !strings.Contains(rec.Body.String(), `data-velo-error="`+tc.wantCode+`"`) {
				t.Errorf("missing %q marker: %s", tc.wantCode, rec.Body.String())
			}

			assertFrameHeaders(t, rec)
		})
	}
}

// TestMessageHTMLNotYetSynced proves the plan-§5 "not-yet-synced" frame case:
// when the user has no cache yet (openReadCache -> ErrCacheMissing) the frame
// path answers a 503 syncing HTML document with the full frame headers, never a
// JSON 503 or a 500 (review B3, plan §2.1, §5).
func TestMessageHTMLNotYetSynced(t *testing.T) {
	t.Parallel()

	// Point the accounts at an empty temp dir and give it the user, so the read
	// cache open finds no cache.db. No cache is created here.
	accounts := &fakeAccounts{
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
		user:     store.User{ID: 42},
	}

	h := newTestServer(Deps{
		Auth:     &fakeAuth{userID: 42},
		Accounts: accounts,
		Workers:  &fakeWorkers{},
	})

	rec := authedRequest(t, h, http.MethodGet, htmlMessagePath(1, ""), "", nil)
	if rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("status = %d, want 503 (body %q)", rec.Code, rec.Body.String())
	}

	if !strings.Contains(rec.Body.String(), `data-velo-error="syncing"`) {
		t.Errorf("missing syncing marker: %s", rec.Body.String())
	}

	assertFrameHeaders(t, rec)
}
