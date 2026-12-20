package api

import (
	"context"
	"errors"
	"html"
	"io"
	"net/http"
	"net/url"
	"strconv"
	"strings"

	"velo/internal/auth"
	"velo/internal/imgproxy"
	"velo/internal/render"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file serves the message body iframe (016, SPEC §13.4, §14.2). It is a
// documented, path-scoped exception to the §14.1 JSON envelope: the frame cannot
// read JSON, so *every* response on GET /api/messages/{id}/html — success, a
// closed-set error, and even the wrong method — is an HTML document carrying the
// frame's own strict CSP. Sender routes elsewhere keep the JSON envelope.
//
// The handler resolves the cookie, authenticates, loads the user and ensures the
// worker itself: it cannot reuse withSession/serveProtectedAPI because their
// failures emit JSON.

// frameCSP is the §13.4 policy the body document carries, so it is equally safe
// opened directly in a tab. It replaces the app-wide CSP (which forbids framing)
// for this path only.
const frameCSP = "default-src 'none'; " +
	"img-src 'self' data:; " +
	"style-src 'unsafe-inline'; " +
	"font-src data:; " +
	"sandbox allow-same-origin allow-popups allow-popups-to-escape-sandbox"

// The stable data- attributes the SPA reads on the frame document. The hidden
// image count rides on the body marker so the SPA shows the banner without
// trusting frame content (plan §2.2).
const (
	bodyFrameAttr    = "data-velo-message"
	kindFrameAttr    = "data-velo-kind"
	hiddenImagesAttr = "data-velo-hidden-images"
	errorFrameAttr   = "data-velo-error"
)

// htmlError is one closed-set body-iframe failure. code is the stable marker the
// SPA switches on; status is for logs and HTTP.
type htmlError struct {
	status int
	code   string
	text   string
}

// The closed body-iframe error set (plan §2.1). They are functions, not globals,
// so the linter against mutable package state holds and a value cannot be
// mutated at a distance.
func errSignedOut() htmlError {
	return htmlError{http.StatusUnauthorized, "signed-out", "You're signed out. Please sign in again."}
}

func errNotFound() htmlError {
	return htmlError{http.StatusNotFound, "not-found", "This message isn't here anymore."}
}

func errSyncing() htmlError {
	return htmlError{http.StatusServiceUnavailable, "syncing", "Vélo is still getting your mail ready. Try again in a moment."}
}

func errMailServer() htmlError {
	return htmlError{http.StatusBadGateway, "mail-server-error", "The mail server couldn't deliver this message. Try again in a moment."}
}

func errTooLarge() htmlError {
	return htmlError{http.StatusRequestEntityTooLarge, "too-large", "This message is too large to display here."}
}

func errUnavailable() htmlError {
	return htmlError{http.StatusInternalServerError, "unavailable", "Something went wrong on Vélo's side."}
}

func errRateLimited() htmlError {
	return htmlError{http.StatusTooManyRequests, "rate-limited", "You're loading messages too quickly. Please slow down and try again."}
}

func errMethodNotAllowed() htmlError {
	return htmlError{http.StatusMethodNotAllowed, "unavailable", "That method isn't allowed here."}
}

// isMessageHTMLPath reports whether p is the message-body iframe path
// /api/messages/{id}/html. It matches by shape, not a valid id, so a malformed
// id still gets an HTML error document on this path rather than a JSON 404
// (plan §2.1).
func isMessageHTMLPath(p string) bool {
	return strings.HasPrefix(p, "/api/messages/") && strings.HasSuffix(p, "/html")
}

// messageHTMLID parses the id of /api/messages/{id}/html, reporting false for
// any other shape.
func messageHTMLID(p string) (int64, bool) {
	if !strings.HasPrefix(p, "/api/messages/") || !strings.HasSuffix(p, "/html") {
		return 0, false
	}

	mid := strings.TrimSuffix(strings.TrimPrefix(p, "/api/messages/"), "/html")
	if mid == "" || strings.Contains(mid, "/") {
		return 0, false
	}

	id, err := strconv.ParseInt(mid, 10, 64)
	if err != nil || id == 0 {
		return 0, false
	}

	return id, true
}

// serveMessageHTML answers GET /api/messages/{id}/html[?images=1] with an HTML
// document. Every exit, 200–500, sets the frame policy headers first.
func (s *server) serveMessageHTML(w http.ResponseWriter, r *http.Request) {
	s.setFrameHeaders(w)

	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		w.Header().Set("Allow", http.MethodGet+", "+http.MethodHead)
		s.writeHTMLDocument(w, r, errMethodNotAllowed())

		return
	}

	id, ok := messageHTMLID(r.URL.Path)
	if !ok {
		s.writeHTMLDocument(w, r, errNotFound())

		return
	}

	user, authed, ok := s.htmlAuthenticate(w, r)
	if !ok {
		return
	}

	settings, err := s.deps.Accounts.Settings(r.Context(), user.ID)
	if err != nil {
		s.writeHTMLDocument(w, r, errUnavailable())

		return
	}

	raw, msg, ok := s.loadRawMessage(w, r, user, authed, id)
	if !ok {
		return
	}

	parts, ok := s.loadParts(w, r, user, id)
	if !ok {
		return
	}

	allow := s.imagesAllowed(r, user, msg, settings)

	result, err := render.Render(raw, render.Options{Resolver: &messageResolver{
		userID: user.ID, messageID: msg.ID, parts: parts, allow: allow, signer: s.deps.ImageProxy,
	}})
	if err != nil {
		s.writeHTMLDocument(w, r, renderErrorDoc(err))

		return
	}

	s.writeBodyDocument(w, r, result)
}

// loadRawMessage returns the cached raw message, fetching it on the worker's
// foreground lane when it is absent or not renderable (SPEC §9.4). A full or
// text-only body is renderable; only too-large is not (017, plan §2.4). It
// writes the matching error document and reports false when the body cannot be
// produced.
func (s *server) loadRawMessage(
	w http.ResponseWriter, r *http.Request, user store.User, authed auth.Authenticated, id int64,
) ([]byte, store.CachedMessage, bool) {
	msg, ok := s.readMessage(w, r, user, id)
	if !ok {
		return nil, store.CachedMessage{}, false
	}

	if msg.BodyState == store.BodyStateFull || msg.BodyState == store.BodyStateText {
		if raw, have, err := s.readRaw(w, r, user, id); err == nil && have {
			return raw, msg, true
		}
	}

	if !s.fetchBody(w, r, user, authed, id) {
		return nil, store.CachedMessage{}, false
	}

	// Re-open the read handle so the just-committed write is observed (WAL), so
	// the first open never races the store write it just waited for (plan §3).
	raw, ok := s.readRawAfterFetch(w, r, user, id)
	if !ok {
		return nil, store.CachedMessage{}, false
	}

	return raw, msg, true
}

// readMessage loads the message header row for the request's user, writing a
// not-found/unavailable document and reporting false on failure.
func (s *server) readMessage(w http.ResponseWriter, r *http.Request, user store.User, id int64) (store.CachedMessage, bool) {
	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil {
		s.writeHTMLDocument(w, r, errUnavailable())

		return store.CachedMessage{}, false
	}

	if !ok {
		s.writeHTMLDocument(w, r, errSyncing())

		return store.CachedMessage{}, false
	}

	defer func() { _ = c.Close() }()

	msg, err := c.Message(r.Context(), id)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			s.writeHTMLDocument(w, r, errNotFound())
		} else {
			s.writeHTMLDocument(w, r, errUnavailable())
		}

		return store.CachedMessage{}, false
	}

	return msg, true
}

// loadParts lists the message's parts for cid resolution.
func (s *server) loadParts(w http.ResponseWriter, r *http.Request, user store.User, id int64) ([]store.Part, bool) {
	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil || !ok {
		s.writeHTMLDocument(w, r, errUnavailable())

		return nil, false
	}

	defer func() { _ = c.Close() }()

	parts, err := c.Parts(r.Context(), id)
	if err != nil {
		s.writeHTMLDocument(w, r, errUnavailable())

		return nil, false
	}

	return parts, true
}

// readRaw opens a read handle and reads the message's raw body.
func (s *server) readRaw(w http.ResponseWriter, r *http.Request, user store.User, id int64) ([]byte, bool, error) {
	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil || !ok {
		return nil, false, err
	}

	defer func() { _ = c.Close() }()

	return c.RawMessage(r.Context(), id)
}

// readRawAfterFetch opens a fresh read handle and returns the raw message the
// worker just stored, writing an error document when it is still missing.
func (s *server) readRawAfterFetch(w http.ResponseWriter, r *http.Request, user store.User, id int64) ([]byte, bool) {
	raw, ok, err := s.readRaw(w, r, user, id)
	if err != nil || !ok {
		s.writeHTMLDocument(w, r, errUnavailable())

		return nil, false
	}

	return raw, true
}

// fetchBody submits an on-open body fetch job and maps its outcome.
func (s *server) fetchBody(
	w http.ResponseWriter, r *http.Request, user store.User, authed auth.Authenticated, id int64,
) bool {
	j := worker.NewFetchBodyJob(id)

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, authed))
	}

	res, err := s.deps.Workers.Submit(r.Context(), user.ID, j, ensure)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			// The client went away: the store write still runs, but there is
			// nobody to answer.
			return false
		}

		// Any other submission failure (ErrNoWorker, an ensure error, …) still
		// owes the frame a closed-set HTML document (plan §2.1): a silent blank
		// 200 would hide the syncing state from the SPA.
		s.writeHTMLDocument(w, r, workerErrorDoc(err))

		return false
	}

	if res.Err != nil {
		s.writeHTMLDocument(w, r, workerErrorDoc(res.Err))

		return false
	}

	return true
}

// imagesAllowed applies the server-side image policy (plan §2.2): ?images=1
// (literal "1") wins, else settings.Images == always, else the normalized
// sender is in the user's allowlist.
func (s *server) imagesAllowed(r *http.Request, user store.User, msg store.CachedMessage, settings store.Settings) bool {
	if r.URL.Query().Get("images") == "1" {
		return true
	}

	if settings.Images == store.ImagesAlways {
		return true
	}

	sender := normalizeSenderAddress(msg.FromAddr)
	if sender == "" {
		return false
	}

	senders, err := s.deps.Accounts.ImageSenders(r.Context(), user.ID)
	if err != nil {
		return false
	}

	for _, allowed := range senders {
		if normalizeSenderAddress(allowed) == sender {
			return true
		}
	}

	return false
}

// htmlAuthenticate resolves the cookie and user for the body iframe, writing the
// signed-out HTML document on any cookie failure, and starts/touches the worker
// like every authenticated route (SPEC §7).
func (s *server) htmlAuthenticate(
	w http.ResponseWriter, r *http.Request,
) (store.User, auth.Authenticated, bool) {
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		s.writeHTMLDocument(w, r, errSignedOut())

		return store.User{}, auth.Authenticated{}, false
	}

	authed, err := s.deps.Auth.Authenticate(r.Context(), cookie.Value)
	if err != nil {
		s.writeHTMLDocument(w, r, errSignedOut())

		return store.User{}, auth.Authenticated{}, false
	}

	if authed.NewCookie != nil {
		setSessionCookie(w, *authed.NewCookie)
	}

	// The iframe path carries the §16 per-session limit too, answered as an HTML
	// document rather than JSON (the frame cannot read JSON). It runs before the
	// user load and worker Ensure, so a refused request touches neither.
	if s.deps.Limiter != nil && !s.deps.Limiter.AdmitSession(authed.SessionHash) {
		s.writeHTMLDocument(w, r, errRateLimited())

		return store.User{}, auth.Authenticated{}, false
	}

	user, err := s.deps.Accounts.UserByID(r.Context(), authed.UserID)
	if err != nil {
		s.writeHTMLDocument(w, r, errUnavailable())

		return store.User{}, auth.Authenticated{}, false
	}

	s.setLogUserHash(r, user)

	if err := s.deps.Workers.Ensure(r.Context(), s.startParams(user, authed)); err != nil &&
		!errors.Is(err, worker.ErrClosed) {
		s.writeHTMLDocument(w, r, errSyncing())

		return store.User{}, auth.Authenticated{}, false
	}

	s.deps.Workers.Touch(user.ID)

	return user, authed, true
}

// setFrameHeaders sets the frame document's headers. It overwrites the app-wide
// CSP (whose frame-ancestors 'none' would block the frame).
func (s *server) setFrameHeaders(w http.ResponseWriter) {
	h := w.Header()
	h.Set("Content-Security-Policy", frameCSP)
	h.Set("Cache-Control", "no-store")
	h.Set("Referrer-Policy", "no-referrer")
	h.Set("X-Content-Type-Options", "nosniff")
	h.Set("Content-Type", "text/html; charset=utf-8")
}

// writeBodyDocument writes a successful rendered body as the frame document.
func (s *server) writeBodyDocument(w http.ResponseWriter, r *http.Request, result render.Result) {
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, bodyDocument(result))
	}
}

// writeHTMLDocument writes a closed-set error as the frame document with the
// frame headers and its HTTP status.
func (s *server) writeHTMLDocument(w http.ResponseWriter, r *http.Request, e htmlError) {
	s.setFrameHeaders(w)
	w.WriteHeader(e.status)

	if r.Method == http.MethodHead {
		return
	}

	_, _ = io.WriteString(w, errorDocument(e))
}

// bodyDocument wraps a rendered fragment in a complete, CSP-scoped HTML document
// with the hidden-image count marker (plan §2.2).
func bodyDocument(result render.Result) string {
	var b strings.Builder

	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">")
	b.WriteString("<style>" + frameBaseCSS + "</style></head>")
	b.WriteString("<body " + bodyFrameAttr + "=\"1\" " + kindFrameAttr + "=\"" + result.Kind.String() + "\" " +
		hiddenImagesAttr + "=\"" + strconv.Itoa(result.HiddenImages) + "\">")
	b.WriteString(result.HTML)
	b.WriteString("</body></html>")

	return b.String()
}

// errorDocument wraps a closed-set error in the frame document with the stable
// error marker (plan §2.1).
func errorDocument(e htmlError) string {
	var b strings.Builder

	b.WriteString("<!doctype html><html><head><meta charset=\"utf-8\">")
	b.WriteString("<meta name=\"referrer\" content=\"no-referrer\">")
	b.WriteString("<style>" + frameBaseCSS + "</style></head>")
	b.WriteString("<body " + errorFrameAttr + "=\"" + html.EscapeString(e.code) + "\">")
	b.WriteString("<p class=\"velo-body-error\">" + html.EscapeString(e.text) + "</p>")
	b.WriteString("</body></html>")

	return b.String()
}

// frameBaseCSS gives the frame a white paper surface (SPEC §13.4: most HTML
// mail assumes white; Velo never inverts sender colours) and a readable default.
const frameBaseCSS = `html,body{margin:0;padding:0;background:#ffffff;color:#111111;}` +
	`body{padding:12px;font:14px/1.45 system-ui,-apple-system,Segoe UI,Roboto,sans-serif;` +
	`overflow-wrap:break-word;}img{max-width:100%;height:auto;}`

// renderErrorDoc maps a render error onto the closed error set (plan §3).
func renderErrorDoc(err error) htmlError {
	var tooLarge render.ErrTooLarge
	if errors.As(err, &tooLarge) {
		return errTooLarge()
	}

	return errUnavailable()
}

// workerErrorDoc maps a fetch-body job sentinel onto the closed error set.
func workerErrorDoc(err error) htmlError {
	switch {
	case errors.Is(err, worker.ErrMessageNotFound), errors.Is(err, worker.ErrMessageGone):
		return errNotFound()
	case errors.Is(err, worker.ErrBodyTooLarge):
		return errTooLarge()
	case errors.Is(err, worker.ErrNoWorker):
		return errSyncing()
	default:
		return errMailServer()
	}
}

// messageResolver is the render.LinkResolver for one message (016, plan §2.3,
// §2.4). RemoteImage mints a signed /api/img URL only when images are allowed
// for this request; PartURL resolves a cid: reference from the cached part
// listing, never from request input.
type messageResolver struct {
	userID    int64
	messageID int64
	parts     []store.Part
	allow     bool
	signer    *imgproxy.Signer
}

// PartURL returns the parts-endpoint path for the inline part with this
// Content-ID, or ok=false when the id is unknown or ambiguous.
func (m *messageResolver) PartURL(contentID string) (string, bool) {
	id := strings.Trim(contentID, "<>")

	var (
		match string
		count int
	)

	for _, p := range m.parts {
		if p.ContentID == "" || p.ContentID != id {
			continue
		}

		match = p.Part
		count++
	}

	if count != 1 || match == "" {
		return "", false
	}

	return "/api/messages/" + strconv.FormatInt(m.messageID, 10) + "/parts/" + url.PathEscape(match), true
}

// RemoteImage mints a signed image-proxy URL when images are allowed, else
// declines (the reference is removed and counted by render).
func (m *messageResolver) RemoteImage(raw string) (string, bool) {
	if !m.allow || m.signer == nil {
		return "", false
	}

	return m.signer.URL(m.userID, raw)
}

// normalizeSenderAddress trims and lowercases an address for allowlist compare
// (plan §2.2). It never rewrites what is stored; the store normalizes on write.
func normalizeSenderAddress(addr string) string {
	return strings.ToLower(strings.TrimSpace(addr))
}
