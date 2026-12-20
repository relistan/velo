package api

import (
	"context"
	"errors"
	"mime"
	"net/http"
	"net/url"
	"path"
	"strconv"
	"strings"
	"unicode"

	"velo/internal/auth"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file serves the binary endpoints of SPEC §13.5 / §14.2 (017): a single
// attachment/inline part, the raw message (Show original / .eml), and the
// guarded remote-image proxy. Success is bytes; every failure is the §14.1 JSON
// envelope. No response here is ever framed HTML, so the app-wide CSP is fine.

// binaryCSP is the sandboxing policy every binary response carries (SPEC
// §13.3, §13.5): the browser may render the bytes but cannot run or load
// anything from them.
const binaryCSP = "default-src 'none'; sandbox"

// inlineImageCacheControl lets the browser keep an inline image for five
// minutes, so reopening a message or moving between a thread's messages does not
// refetch every cid: image from the mail server. It is deliberately short and
// private: a part is immutable for a given message row, but row ids are cache
// row ids, which a cache rebuild or the reuse of the top rowid after an expunge
// can hand to a different message, and a short life bounds that. The response
// also varies on the session cookie (see writeBytesCached), so one browser
// shared by two sign-ins never shows one user the other's image from cache.
const inlineImageCacheControl = "private, max-age=300"

// imageFetchMaxBytes caps a proxied image (SPEC §13.3).
const imageFetchMaxBytes = 10 << 20

// ImageFetch fetches one remote image for the guarded proxy. It is a seam: the
// production implementation (internal/imgfetch) enforces the network guard, the
// clock-driven timeout and the size limit, while the API unit tier injects a
// fake. It returns the bytes and their sniffed content type, or an error.
type ImageFetch func(ctx context.Context, rawURL string) ([]byte, string, error)

// serveMessagePart answers GET /api/messages/{id}/parts/{part} (SPEC §13.5,
// §14.2). A foreign or unknown id/part is a plain 404; a non-image part downloads
// as an attachment and a sniffed image may render inline for 016's cid: frame.
func (s *server) serveMessagePart(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	id, part, ok := messagePartPath(r.URL.Path)
	if !ok {
		s.writeBinaryNotFound(w, r)

		return
	}

	sess, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	if !ok {
		s.writeSyncing(w, r)

		return
	}

	_, merr := c.Message(r.Context(), id)
	var parts []store.Part
	if merr == nil {
		parts, merr = c.Parts(r.Context(), id)
	}
	_ = c.Close()

	if merr != nil {
		if errors.Is(merr, store.ErrNotFound) {
			s.writeBinaryNotFound(w, r)
		} else {
			s.writeInternal(w, r, merr)
		}

		return
	}

	var meta store.Part
	found := false

	for _, p := range parts {
		if p.Part == part {
			meta = p
			found = true

			break
		}
	}

	if !found {
		s.writeBinaryNotFound(w, r)

		return
	}

	res, err := s.fetchPart(r, user, sess.auth, id, part)
	if err != nil {
		s.writeWorkerBinaryError(w, r, err)

		return
	}

	if res.Err != nil {
		s.writeWorkerBinaryError(w, r, res.Err)

		return
	}

	ct := http.DetectContentType(res.Bytes)
	disposition := "attachment"

	// An explicit ?download=1 always forces an attachment disposition, even for
	// an image, so the toolbar's "Download" never just opens the image inline
	// (SPEC §13.5).
	if r.URL.Query().Get("download") == "1" {
		s.writeBytes(w, r, res.Bytes, ct, contentDisposition(disposition, attachmentName(meta, part)))

		return
	}

	// A PDF opens in the browser's own viewer only through ?preview=1, where the
	// response itself is the sandbox: application/pdf inline with binaryCSP and
	// nosniff, so the viewer renders it while nothing inside can run or escape
	// (SPEC §13.5, 038). Every other part, preview or not, stays a download.
	if r.URL.Query().Get("preview") == "1" && isPDFPart(meta, ct) {
		ct = "application/pdf"
		disposition = "inline"
	} else if strings.HasPrefix(ct, "image/") {
		// An inline image is what a message's cid: references load, often many
		// at once and again on every reopen, so it may sit in the browser's
		// private cache for a short while (see inlineImageCacheControl).
		s.writeBytesCached(w, r, res.Bytes, ct,
			contentDisposition("inline", attachmentName(meta, part)), inlineImageCacheControl)

		return
	}

	s.writeBytes(w, r, res.Bytes, ct, contentDisposition(disposition, attachmentName(meta, part)))
}

// isPDFPart reports whether a part is a PDF, by its declared type or the
// server's own sniff of the bytes. The viewer is only offered for real PDF
// content; a mislabeled part still fails closed behind nosniff.
func isPDFPart(meta store.Part, sniffed string) bool {
	if strings.HasPrefix(strings.ToLower(strings.TrimSpace(meta.ContentType)), "application/pdf") {
		return true
	}

	return strings.HasPrefix(sniffed, "application/pdf")
}

// serveMessageRaw answers GET /api/messages/{id}/raw (SPEC §13.5, §14.2).
// Default is text/plain inline (Show original); ?download=1 is an .eml
// attachment. A reduced (body_state text) cache is treated as "not the whole
// message" and the full raw is fetched from the server.
func (s *server) serveMessageRaw(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	id, ok := messageRawPath(r.URL.Path)
	if !ok {
		s.writeBinaryNotFound(w, r)

		return
	}

	sess, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	if !ok {
		s.writeSyncing(w, r)

		return
	}

	msg, merr := c.Message(r.Context(), id)
	_ = c.Close()

	if merr != nil {
		if errors.Is(merr, store.ErrNotFound) {
			s.writeBinaryNotFound(w, r)
		} else {
			s.writeInternal(w, r, merr)
		}

		return
	}

	var raw []byte

	if msg.BodyState == store.BodyStateFull {
		if cached, have, rerr := s.readRaw(w, r, user, id); rerr == nil && have {
			raw = cached
		}
	}

	if raw == nil {
		res, ferr := s.fetchPart(r, user, sess.auth, id, "")
		if ferr != nil {
			s.writeWorkerBinaryError(w, r, ferr)

			return
		}

		if res.Err != nil {
			s.writeWorkerBinaryError(w, r, res.Err)

			return
		}

		raw = res.Bytes
	}

	name := "message-" + strconv.FormatInt(id, 10) + ".eml"
	disposition := "inline"
	ct := "text/plain; charset=utf-8"

	if r.URL.Query().Get("download") == "1" {
		disposition = "attachment"
		ct = "message/rfc822"
	}

	s.writeBytes(w, r, raw, ct, contentDisposition(disposition, name))
}

// serveImageProxy answers GET /api/img?u=&s= (SPEC §13.3). It verifies the
// user-scoped signature before dialing and returns only a sniffed image with
// sandbox CSP and nosniff; every other outcome is one closed proxy error.
func (s *server) serveImageProxy(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	_, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	q := r.URL.Query()
	rawURL, sig := q.Get("u"), q.Get("s")

	if rawURL == "" || sig == "" || s.deps.ImageProxy == nil ||
		!s.deps.ImageProxy.Verify(user.ID, rawURL, sig) {
		s.writeImageRefused(w, r, "missing or invalid signature")

		return
	}

	if s.deps.ImageFetch == nil {
		s.writeImageRefused(w, r, "image fetching is not configured")

		return
	}

	body, contentType, err := s.deps.ImageFetch(r.Context(), rawURL)
	if err != nil {
		s.writeImageRefused(w, r, err.Error())

		return
	}

	if len(body) == 0 || len(body) > imageFetchMaxBytes {
		s.writeImageRefused(w, r, "empty body or over the size cap")

		return
	}

	sniffed := http.DetectContentType(body)
	if !strings.HasPrefix(sniffed, "image/") {
		s.writeImageRefused(w, r, "response is not an image")

		return
	}

	ct := sniffed
	if contentType != "" && strings.HasPrefix(contentType, "image/") {
		ct = contentType
	}

	s.writeBytes(w, r, body, ct, "")
	s.apiLogger().Debug("api: image proxied", "bytes", len(body), "type", ct)
}

// fetchPart submits a part-bytes job and returns its reply.
func (s *server) fetchPart(
	r *http.Request, user store.User, authed auth.Authenticated, id int64, part string,
) (worker.JobResult, error) {
	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, authed))
	}

	res, err := s.deps.Workers.Submit(r.Context(), user.ID, worker.NewFetchPartJob(id, part), ensure)
	if err != nil {
		return worker.JobResult{}, err
	}

	return res, nil
}

// writeBytes writes a non-empty binary success response with the safety headers.
// It is never cached: a download, the raw message and a proxied image are
// fetched on demand.
func (s *server) writeBytes(
	w http.ResponseWriter, r *http.Request, body []byte, contentType, disposition string,
) {
	s.writeBytesCached(w, r, body, contentType, disposition, "no-store")
}

// writeBytesCached is writeBytes with an explicit Cache-Control. Any response
// that is not no-store also carries Vary: Cookie, so a shared cache or a browser
// that sees a different session never replays this user's bytes (P4).
func (s *server) writeBytesCached(
	w http.ResponseWriter, r *http.Request, body []byte, contentType, disposition, cacheControl string,
) {
	h := w.Header()
	h.Set("Content-Type", contentType)
	h.Set("Content-Security-Policy", binaryCSP)
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Cache-Control", cacheControl)

	if cacheControl != "no-store" {
		h.Add("Vary", "Cookie")
	}

	if disposition != "" {
		h.Set("Content-Disposition", disposition)
	}

	h.Set("Content-Length", strconv.Itoa(len(body)))
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = w.Write(body)
	}
}

// contentDisposition formats a Content-Disposition value with an RFC 6266
// filename, so a non-ASCII name becomes filename* and a sender filename can
// never inject a header line (plan §2.5).
func contentDisposition(kind, name string) string {
	name = sanitizeFilename(name)
	if name == "" {
		return kind
	}

	return mime.FormatMediaType(kind, map[string]string{"filename": name})
}

// sanitizeFilename strips path separators and control characters from a sender
// filename so a hostile name cannot escape the browser's download directory or
// corrupt the header. Dots alone are harmless; empty and "."/".." names are
// refused so the caller falls back to its fixed name.
func sanitizeFilename(name string) string {
	name = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, name)
	name = strings.TrimSpace(name)
	if name == "" {
		return ""
	}

	name = strings.ReplaceAll(name, "\\", "/")
	base := path.Base(name)
	if base == "." || base == ".." || base == "/" {
		return ""
	}

	return strings.TrimSpace(base)
}

// attachmentName returns the cached filename or a fixed safe fallback.
func attachmentName(meta store.Part, part string) string {
	if name := sanitizeFilename(meta.Filename); name != "" {
		return name
	}

	return "part-" + strings.ReplaceAll(part, ".", "-")
}

// writeBinaryNotFound writes the §14.1 not_found envelope.
func (s *server) writeBinaryNotFound(w http.ResponseWriter, r *http.Request) {
	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusNotFound, Code: "not_found", Message: "That message or part does not exist.",
	})
}

// writeImageRefused writes the one opaque proxy refusal. The client never learns
// why; the reason goes to the operator's log, without the image URL (the URL is
// the sender's and may identify the recipient).
func (s *server) writeImageRefused(w http.ResponseWriter, r *http.Request, reason string) {
	s.apiLogger().Info("api: image refused", userLogAttrs(r, "reason", reason)...)

	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusBadGateway, Code: "image_refused", Message: "That image couldn't be loaded.",
	})
}

// writeWorkerBinaryError maps a part-fetch failure onto the JSON envelope.
func (s *server) writeWorkerBinaryError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, worker.ErrMessageNotFound), errors.Is(err, worker.ErrMessageGone):
		s.writeBinaryNotFound(w, r)
	case errors.Is(err, worker.ErrAttachmentTooLarge):
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusRequestEntityTooLarge, Code: "too_large", Message: "That file is too large to open here.",
		})
	case errors.Is(err, worker.ErrNoWorker), errors.Is(err, context.Canceled), errors.Is(err, context.DeadlineExceeded):
		s.writeSyncing(w, r)
	default:
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusBadGateway, Code: "mail_server_error",
			Message: "The mail server couldn't deliver that file. Try again in a moment.",
		})
	}
}

// messagePartPath parses /api/messages/{id}/parts/{part}.
func messagePartPath(p string) (int64, string, bool) {
	if !strings.HasPrefix(p, "/api/messages/") || !strings.Contains(p, "/parts/") {
		return 0, "", false
	}

	rest := strings.TrimPrefix(p, "/api/messages/")
	idx := strings.Index(rest, "/parts/")
	if idx < 0 {
		return 0, "", false
	}

	id, err := strconv.ParseInt(rest[:idx], 10, 64)
	if err != nil || id == 0 {
		return 0, "", false
	}

	part := rest[idx+len("/parts/"):]
	if part == "" || strings.Contains(part, "/") {
		return 0, "", false
	}

	part, err = url.PathUnescape(part)
	if err != nil {
		return 0, "", false
	}

	return id, part, true
}

// messageRawPath parses /api/messages/{id}/raw.
func messageRawPath(p string) (int64, bool) {
	if !strings.HasPrefix(p, "/api/messages/") || !strings.HasSuffix(p, "/raw") {
		return 0, false
	}

	mid := strings.TrimSuffix(strings.TrimPrefix(p, "/api/messages/"), "/raw")
	if mid == "" || strings.Contains(mid, "/") {
		return 0, false
	}

	id, err := strconv.ParseInt(mid, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}

	return id, true
}

// isMessagePartPath reports whether p is the parts endpoint family, so routing
// is by registration (plan §2.1).
func isMessagePartPath(p string) bool {
	return strings.HasPrefix(p, "/api/messages/") && strings.Contains(p, "/parts/")
}

// isMessageRawPath reports whether p is the raw-message endpoint.
func isMessageRawPath(p string) bool {
	return strings.HasPrefix(p, "/api/messages/") && strings.HasSuffix(p, "/raw")
}
