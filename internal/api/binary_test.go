package api

import (
	"context"
	"errors"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"testing"

	"velo/internal/imgproxy"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file drives the binary endpoints (017, SPEC §13.5, §13.3): part and raw
// downloads with safe headers, inline images, foreign/unknown 404s, and the
// guarded image proxy's closed failures. The image fetch is a seam the unit tier
// fakes; nothing here touches the network.

// seedPartInCache ingests one message with the given parts and returns the
// handler's cache and the message row.
func seedPartInCache(t *testing.T, c *store.Cache, parts ...store.Part) store.CachedMessage {
	t.Helper()

	msg := seedBodyInCache(t, c, store.BodyStateFull, annAddress(), rawHTMLMessage("<p>hi</p>"))
	for _, p := range parts {
		p.MessageRowID = msg.ID
		if err := c.PutPart(context.Background(), p); err != nil {
			t.Fatalf("PutPart: %v", err)
		}
	}

	return msg
}

// partMessageFixture holds the message seedPartInCache ingests, without parts,
// ingested once per process (velo-e49).
var partMessageFixture seededFixture[store.CachedMessage] //nolint:gochecknoglobals // one immutable seeded cache per test process, built by sync.Once

// newPartTestServer is newAPITestServer plus seedPartInCache over a cache that
// already holds the part message; only the parts are written per test.
func newPartTestServer(
	t *testing.T, accounts *fakeAccounts, workers *fakeWorkers, parts ...store.Part,
) (http.Handler, *store.Cache, store.CachedMessage) {
	t.Helper()

	h, c, msg := seededAPITestServer(t, &partMessageFixture, accounts, workers,
		func(t *testing.T, c *store.Cache) store.CachedMessage {
			t.Helper()

			return seedPartInCache(t, c)
		})

	for _, p := range parts {
		p.MessageRowID = msg.ID
		if err := c.PutPart(context.Background(), p); err != nil {
			t.Fatalf("PutPart: %v", err)
		}
	}

	return h, c, msg
}

// partBytesWorker is a fake executor returning scripted part bytes.
func partBytesWorker(data map[string][]byte, over bool) *fakeWorkers {
	return &fakeWorkers{exec: func(j *worker.Job) worker.JobResult {
		if over {
			return worker.JobResult{Err: worker.ErrAttachmentTooLarge}
		}

		return worker.JobResult{Bytes: data[j.Part]}
	}}
}

// TestPartEndpointHeaders proves a non-image part downloads as an attachment
// with the RFC 6266 filename, nosniff and a sandboxing CSP, while an image part
// is served inline (017, plan §5).
func TestPartEndpointHeaders(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, partBytesWorker(map[string][]byte{
		"1": []byte("plain text body"),
		"2": []byte("\x89PNG\r\n\x1a\n...."),
	}, false))

	msg := seedPartInCache(t, c,
		store.Part{Part: "1", Filename: "résumé.txt", ContentType: "text/plain"},
		store.Part{Part: "2", Filename: "photo.png", ContentType: "image/png", ContentID: "img1", Inline: true},
	)

	rec := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/parts/1", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("part status = %d (%s)", rec.Code, rec.Body.String())
	}

	if got := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") ||
		!strings.Contains(got, "filename*=utf-8''") {
		t.Errorf("Content-Disposition = %q, want attachment with filename*", got)
	}

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("nosniff missing")
	}

	if rec.Header().Get("Content-Security-Policy") != binaryCSP {
		t.Errorf("CSP = %q, want the sandbox policy", rec.Header().Get("Content-Security-Policy"))
	}

	if rec.Body.String() != "plain text body" {
		t.Errorf("body = %q", rec.Body.String())
	}

	img := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/parts/2", "", nil)
	if img.Code != http.StatusOK {
		t.Fatalf("image part status = %d", img.Code)
	}

	if got := img.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "inline") {
		t.Errorf("image disposition = %q, want inline", got)
	}

	dl := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/parts/2?download=1", "", nil)
	if dl.Code != http.StatusOK {
		t.Fatalf("image download status = %d", dl.Code)
	}

	if got := dl.Header().Get("Content-Disposition"); !strings.HasPrefix(got, "attachment") {
		t.Errorf("image download disposition = %q, want attachment", got)
	}

	if ct := dl.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/png") {
		t.Errorf("image download content type = %q, want image/png", ct)
	}
}

// TestSanitizeFilename proves hostile sender filenames cannot escape the
// browser's download directory or inject header lines.
func TestSanitizeFilename(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"../../evil.txt":          "evil.txt",
		`C:\temp\evil.txt`:        "evil.txt",
		"evil\r\nInjected: x.txt": "evilInjected: x.txt",
		"  résumé.txt  ":          "résumé.txt",
		"":                        "",
		".":                       "",
		"..":                      "",
		"folder/with\x00nul.txt":  "withnul.txt",
	}

	for in, want := range tests {
		if got := sanitizeFilename(in); got != want {
			t.Errorf("sanitizeFilename(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestPartEndpointUnknownIs404 proves a foreign or absent id/part is a plain
// 404 with the JSON envelope (plan §2.1).
func TestPartEndpointUnknownIs404(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, partBytesWorker(nil, false))
	msg := seedPartInCache(t, c, store.Part{Part: "1", ContentType: "text/plain"})

	for _, path := range []string{
		"/api/messages/9999/parts/1",
		"/api/messages/" + itoa(msg.ID) + "/parts/9",
		"/api/messages/nope/parts/1",
	} {
		rec := authedRequest(t, h, http.MethodGet, path, "", nil)
		if rec.Code != http.StatusNotFound {
			t.Errorf("%s status = %d, want 404", path, rec.Code)
		}
	}
}

// TestRawEndpointInlineAndDownload proves default raw is text/plain inline and
// ?download=1 is an .eml attachment; a text-only cache still streams the full
// raw from the server (017, plan §2.4, §5).
func TestRawEndpointInlineAndDownload(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c, msg := newPartTestServer(t, accounts, partBytesWorker(map[string][]byte{"": []byte("Subject: Full\r\n\r\nwhole")}, false))

	rec := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/raw", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("raw status = %d (%s)", rec.Code, rec.Body.String())
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "text/plain") {
		t.Errorf("raw content type = %q, want text/plain", ct)
	}

	if d := rec.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "inline") {
		t.Errorf("raw disposition = %q, want inline", d)
	}

	dl := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/raw?download=1", "", nil)
	if dl.Code != http.StatusOK {
		t.Fatalf("download status = %d", dl.Code)
	}

	if d := dl.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") ||
		!strings.Contains(d, ".eml") {
		t.Errorf("download disposition = %q, want an .eml attachment", d)
	}

	if ct := dl.Header().Get("Content-Type"); ct != "message/rfc822" {
		t.Errorf("download content type = %q, want message/rfc822", ct)
	}

	if !strings.HasPrefix(dl.Body.String(), "From: Ann") || !strings.Contains(dl.Body.String(), "Message-ID: <body@test>") {
		t.Errorf("download body = %q, want the original RFC 822 source with its headers", dl.Body.String())
	}

	// Downgrade the cache to a reduced text body; the raw endpoint must fetch the
	// whole message from the worker rather than serve the reduced bytes.
	if err := c.SetMessageBodyState(context.Background(), msg.ID, store.BodyStateText); err != nil {
		t.Fatalf("SetMessageBodyState: %v", err)
	}

	reduced := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/raw", "", nil)
	if reduced.Code != http.StatusOK || !strings.Contains(reduced.Body.String(), "whole") {
		t.Errorf("reduced raw = %d / %q, want the full streamed message", reduced.Code, reduced.Body.String())
	}
}

// TestRawEndpointTooLarge proves a genuine too-large part fetch maps to the
// JSON envelope. Raw over-cap whole-message fetches use ErrAttachmentTooLarge.
func TestRawEndpointTooLarge(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, c := newAPITestServer(t, accounts, partBytesWorker(nil, true))
	msg := seedPartInCache(t, c)
	if err := c.SetMessageBodyState(context.Background(), msg.ID, store.BodyStateNone); err != nil {
		t.Fatalf("SetMessageBodyState: %v", err)
	}

	rec := authedRequest(t, h, http.MethodGet, "/api/messages/"+itoa(msg.ID)+"/raw", "", nil)
	if rec.Code != http.StatusRequestEntityTooLarge {
		t.Errorf("too-large raw status = %d, want 413", rec.Code)
	}
}

// fakeImageFetch records calls and returns a scripted result.
type fakeImageFetch struct {
	calls []string
	body  []byte
	ctype string
	err   error
}

func (f *fakeImageFetch) fetch(_ context.Context, rawURL string) ([]byte, string, error) {
	f.calls = append(f.calls, rawURL)

	if f.err != nil {
		return nil, "", f.err
	}

	return f.body, f.ctype, nil
}

// imageServer builds an edge with a signing proxy and the fake fetch seam.
func imageServer(t *testing.T) (http.Handler, *imgproxy.Signer, *fakeImageFetch) {
	t.Helper()

	signer := imgproxy.NewSigner([]byte("test-image-key"))
	fetch := &fakeImageFetch{body: []byte("\x89PNG\r\n\x1a\n...."), ctype: "image/png"}

	h := newTestServer(Deps{
		Auth:       &fakeAuth{userID: 42},
		Accounts:   &fakeAccounts{user: store.User{ID: 42}, settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())},
		Workers:    &fakeWorkers{},
		ImageProxy: signer,
		ImageFetch: fetch.fetch,
	})

	return h, signer, fetch
}

// TestImageProxyServesSignedImage proves a valid signature fetches once and
// returns only a sniffed image with sandbox CSP and nosniff (plan §5).
func TestImageProxyServesSignedImage(t *testing.T) {
	t.Parallel()

	h, signer, fetch := imageServer(t)
	rawURL := "https://images.example.test/a.png"
	proxyURL, ok := signer.URL(42, rawURL)
	if !ok {
		t.Fatal("signer declined a URL")
	}

	rec := authedRequest(t, h, http.MethodGet, proxyURL, "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("proxy status = %d (%s)", rec.Code, rec.Body.String())
	}

	if len(fetch.calls) != 1 || fetch.calls[0] != rawURL {
		t.Errorf("fetch calls = %v, want exactly the signed URL", fetch.calls)
	}

	if rec.Header().Get("Content-Security-Policy") != binaryCSP {
		t.Errorf("CSP = %q", rec.Header().Get("Content-Security-Policy"))
	}

	if rec.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("nosniff missing")
	}

	if ct := rec.Header().Get("Content-Type"); !strings.HasPrefix(ct, "image/") {
		t.Errorf("content type = %q, want image/*", ct)
	}
}

// TestImageProxyRefusals proves a wrong-user, tampered or missing signature and a
// non-image or failed fetch all collapse to the closed error with no second
// fetch (plan §5).
func TestImageProxyRefusals(t *testing.T) {
	t.Parallel()

	h, signer, fetch := imageServer(t)
	rawURL := "https://images.example.test/a.png"

	good, _ := signer.Sign(42, rawURL)
	wrong, _ := signer.Sign(99, rawURL)

	cases := []string{
		"/api/img?u=" + enc(rawURL) + "&s=" + enc(wrong),
		"/api/img?u=" + enc(rawURL) + "&s=tampered",
		"/api/img?u=" + enc(rawURL),
		"/api/img?u=" + enc("https://evil.example.test/x.png") + "&s=" + enc(good),
	}

	for _, target := range cases {
		rec := authedRequest(t, h, http.MethodGet, target, "", nil)
		if rec.Code != http.StatusBadGateway {
			t.Errorf("%s status = %d, want 502", target, rec.Code)
		}
	}

	if len(fetch.calls) != 0 {
		t.Errorf("refused requests fetched %v, want none", fetch.calls)
	}

	// A non-image response is refused even for a valid signature.
	fetch.body = []byte("<html>not an image</html>")
	valid, _ := signer.URL(42, rawURL)

	rec := authedRequest(t, h, http.MethodGet, valid, "", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("non-image status = %d, want 502", rec.Code)
	}

	fetch.err = errors.New("boom")
	rec = authedRequest(t, h, http.MethodGet, valid, "", nil)
	if rec.Code != http.StatusBadGateway {
		t.Errorf("fetch-error status = %d, want 502", rec.Code)
	}
}

// itoa formats a message id for a path.
func itoa(id int64) string { return strconv.FormatInt(id, 10) }

// enc URL-encodes a query value.
func enc(s string) string { return url.QueryEscape(s) }

var _ = httptest.NewRecorder

// TestPartEndpointPDFPreview proves a PDF part is inline only through the
// explicit ?preview=1 trigger, while other parts stay downloads and the
// response keeps its sandbox CSP and nosniff (038, SPEC §13.5). Chromium's
// viewer is refused in a sandbox-attribute iframe, so the response CSP is the
// sandbox the preview depends on.
func TestPartEndpointPDFPreview(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _, msg := newPartTestServer(t, accounts, partBytesWorker(map[string][]byte{
		"1": []byte("%PDF-1.4\n1 0 obj\n<<>>\nendobj\n%%EOF"),
		"2": []byte("plain text body"),
	}, false),
		store.Part{Part: "1", Filename: "report.pdf", ContentType: "application/pdf"},
		store.Part{Part: "2", Filename: "notes.txt", ContentType: "text/plain"},
	)

	base := "/api/messages/" + itoa(msg.ID) + "/parts/"

	preview := authedRequest(t, h, http.MethodGet, base+"1?preview=1", "", nil)
	if preview.Code != http.StatusOK {
		t.Fatalf("preview status = %d (%s)", preview.Code, preview.Body.String())
	}

	if ct := preview.Header().Get("Content-Type"); ct != "application/pdf" {
		t.Errorf("preview content type = %q, want application/pdf", ct)
	}

	if d := preview.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "inline") {
		t.Errorf("preview disposition = %q, want inline", d)
	}

	if preview.Header().Get("X-Content-Type-Options") != "nosniff" {
		t.Errorf("preview nosniff missing")
	}

	if preview.Header().Get("Content-Security-Policy") != binaryCSP {
		t.Errorf("preview CSP = %q, want the sandbox policy", preview.Header().Get("Content-Security-Policy"))
	}

	// Without the trigger the same part is a download.
	direct := authedRequest(t, h, http.MethodGet, base+"1", "", nil)
	if d := direct.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
		t.Errorf("direct disposition = %q, want attachment", d)
	}

	// ?preview=1 never makes a non-PDF part inline.
	other := authedRequest(t, h, http.MethodGet, base+"2?preview=1", "", nil)
	if d := other.Header().Get("Content-Disposition"); !strings.HasPrefix(d, "attachment") {
		t.Errorf("text preview disposition = %q, want attachment", d)
	}
}
