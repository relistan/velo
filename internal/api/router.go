package api

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"errors"
	"io"
	"io/fs"
	"log/slog"
	"net/http"
	"path"
	"strings"
	"time"

	"github.com/jonboulle/clockwork"
	"github.com/vearutop/statigz"

	"velo/internal/auth"
	"velo/internal/events"
	"velo/internal/imgproxy"
	"velo/internal/smtpc"
)

// Clock is the edge's time source: the request log times itself with it
// (time.Since is lint-forbidden, TESTING §11.5), the SSE keep-alive arms a timer
// from it (020, plan §2) and the action handler bounds its HTTP wait with it
// (021, plan §2). It is clockwork.Clock so a fake clock can drive a deadline in
// tests.
type Clock = clockwork.Clock

// Deps are the api package's dependencies, filled by cmd/velo (plan §2.1). The
// handlers and the assets are injected, so the edge has no globals and the unit
// tier can drive it with fakes and fstest.MapFS.
type Deps struct {
	// SignIn serves POST /api/session (005).
	SignIn http.Handler
	// Discover serves GET /api/discover (006).
	Discover http.Handler
	// Auth resolves a session cookie (013). Required for the authenticated
	// routes; nil leaves them all signed out (the unit tier fills it).
	Auth Authenticator
	// Accounts reads the user and settings an authenticated request needs (013).
	Accounts AccountStore
	// Workers starts, touches and drives the account workers (013).
	Workers Workers
	// Roaming persists a user's separate SMTP credentials per user (SPEC §5.6).
	// nil keeps them per session only and reports smtpRoaming false.
	Roaming SMTPRoaming
	// Origin is the normalized public_url, compared exactly against a
	// request's Origin header (SPEC §5.3).
	Origin string
	// Secure is true when public_url is HTTPS; it gates the HSTS header.
	Secure bool
	// Assets is the built SPA, rooted at web/dist.
	Assets fs.ReadDirFS
	// Clock times the request log; required.
	Clock Clock
	// Logger receives the request log and handler errors; nil discards.
	Logger *slog.Logger
	// AllowCustomServers is the operator's custom_servers.allow policy, injected
	// into the SPA bootstrap (plan §2.4). It is a display hint only; the server
	// enforces the policy.
	AllowCustomServers bool
	// ImageProxy signs /api/img URLs the body frame renders (016, SPEC §13.3,
	// plan §2.3). 017 serves them; nil hides every remote image.
	ImageProxy *imgproxy.Signer
	// ImageFetch is the guarded remote-image fetch seam (017). The production
	// implementation lives in internal/imgfetch; nil refuses every proxy request.
	ImageFetch ImageFetch
	// Events is the per-user event hub the SSE endpoint subscribes to (020).
	// nil makes /api/events answer 503 unavailable.
	Events *events.Hub
	// ActionTimeout bounds the HTTP wait for an action's IMAP round-trip (021).
	// Zero uses the package default; tests set a short value to exercise the
	// deadline path deterministically.
	ActionTimeout time.Duration
	// UploadMaxBytes is the POST /api/uploads body cap (024, SPEC §16: request
	// bodies are 1 MiB "except uploads (attachment_mb)"). Zero uses a 25 MiB
	// default; tests set a tiny value to assert the boundary cheaply.
	UploadMaxBytes int64
	// BodyDiskBytes is limits.body_disk_mb in bytes, reported by GET /api/cache.
	BodyDiskBytes int64
	// Rand mints upload ids (024, TESTING §3.4) and the action ids async deletes
	// return before dispatch (velo-e1m). nil refuses either with a 500 rather
	// than reaching crypto/rand below cmd/velo.
	Rand io.Reader
	// DefaultSMTP is the operator's submission endpoint, used when a user row
	// carries none (025, SPEC §5.6, §12.3). The API never reads config.
	DefaultSMTP smtpc.Config
	// Limiter enforces the §16 per-session API rate limit (50 req/s, burst 100)
	// on every authenticated request. nil refuses no request, so unit tests that
	// do not care about limits need not build one; cmd/velo always injects it.
	Limiter SessionLimiter
}

// SessionLimiter is the slice of *auth.Limiter the edge needs: one allowance
// check keyed by a fixed-size session hash (SPEC §16). It is an interface so a
// test can build one with a small burst and a fake clock.
type SessionLimiter interface {
	AdmitSession(key [sha256.Size]byte) bool
}

// server is the assembled HTTP edge.
type server struct {
	deps Deps

	assets    *statigz.Server
	shell     []byte
	shellOK   bool
	bootstrap [4]string // indexed by bootstrapIndex(allow, signedIn), HTML-escaped JSON
}

// bootstrapPlaceholder is the one token web/index.html carries; the handler
// substitutes the escaped bootstrap JSON for it (plan §2.4).
const bootstrapPlaceholder = "__VELO_BOOTSTRAP__"

// maxBodyBytes is the §16 request-body cap for the JSON API: 1 MiB. Uploads
// (024) register their own cap.
const maxBodyBytes = 1 << 20

// New builds the HTTP handler: the mux wrapped by the security-header and
// request-log middleware, outer to inner (plan §2.3). It never panics on unbuilt
// assets; a missing index.html is a per-request 503.
func New(deps Deps) http.Handler {
	if deps.Logger == nil {
		deps.Logger = slog.New(slog.DiscardHandler)
	}

	s := &server{deps: deps}

	if deps.Assets != nil {
		s.assets = statigz.FileServer(deps.Assets)
		if index, err := fs.ReadFile(deps.Assets, "index.html"); err == nil {
			s.shell = index
			s.shellOK = true
		}
	}

	s.bootstrap[bootstrapIndex(false, false)] = escapeBootstrap(false, false)
	s.bootstrap[bootstrapIndex(false, true)] = escapeBootstrap(false, true)
	s.bootstrap[bootstrapIndex(true, false)] = escapeBootstrap(true, false)
	s.bootstrap[bootstrapIndex(true, true)] = escapeBootstrap(true, true)

	return requestLog(deps.Logger, deps.Clock, securityHeaders(deps.Secure, s))
}

// bootstrapIndex maps the two flags onto the precomputed array slot.
func bootstrapIndex(allow, signedIn bool) int {
	i := 0
	if allow {
		i |= 2
	}

	if signedIn {
		i |= 1
	}

	return i
}

// escapeBootstrap renders the bootstrap JSON for the given values and
// HTML-escapes it, so a future non-boolean value cannot break out of the
// attribute (plan §3).
func escapeBootstrap(allow, signedIn bool) string {
	body, err := json.Marshal(bootstrap{AllowCustomServers: allow, SignedIn: signedIn})
	if err != nil {
		// Marshalling two fixed booleans cannot fail.
		panic("api: marshal bootstrap: " + err.Error())
	}

	// json.Marshal already escapes '<', '>' and '&'; escaping '"' as well keeps
	// the value safe inside a double-quoted HTML attribute.
	return strings.ReplaceAll(string(body), `"`, "&quot;")
}

// bootstrap is the pre-auth payload injected into the SPA shell (plan §2.4).
type bootstrap struct {
	AllowCustomServers bool `json:"allowCustomServers"`
	// SignedIn is a hint only: cookie presence, never authentication. The server
	// still enforces every request; a stale true just produces a shell the first
	// 401 collapses to sign-in (014, plan §3).
	SignedIn bool `json:"signedIn"`
}

// ServeHTTP dispatches by path family. Routing is by registration, not path
// sniffing, so CSRF and the body cap cannot be forgotten on a future POST and
// GET/HEAD stay exempt by construction (plan §2.3).
func (s *server) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/healthz":
		s.serveHealthz(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/"):
		s.serveAPI(w, r)
	case strings.HasPrefix(r.URL.Path, "/assets/"):
		s.serveAsset(w, r)
	default:
		s.serveShell(w, r)
	}
}

// serveHealthz answers a liveness probe: 200 text/plain, no store or session
// probe (plan §2.3).
func (s *server) serveHealthz(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	w.Header().Set("Content-Type", "text/plain; charset=utf-8")
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = io.WriteString(w, "ok\n")
	}
}

// serveAPI dispatches the known API endpoints and answers everything else with
// the JSON envelope, including the wrong method (405) and an unknown path
// (404) — never ServeMux's plain-text variants (plan §2.3).
func (s *server) serveAPI(w http.ResponseWriter, r *http.Request) {
	switch {
	case r.URL.Path == "/api/session":
		s.serveSessionRoute(w, r)
	case r.URL.Path == "/api/settings":
		s.serveSettingsRoute(w, r)
	case r.URL.Path == "/api/cache":
		s.serveCacheRoute(w, r)
	case r.URL.Path == "/api/discover":
		if !methodAllowed(r, http.MethodGet, http.MethodHead) {
			s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

			return
		}

		s.deps.Discover.ServeHTTP(w, r)
	case r.URL.Path == "/api/folders":
		s.serveFoldersRoute(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/folders/"):
		s.serveFolderByID(w, r)
	case r.URL.Path == "/api/threads":
		s.serveThreadsRoute(w, r)
	case r.URL.Path == "/api/contacts":
		s.serveContacts(w, r)
	case isThreadDetailPath(r.URL.Path):
		s.serveThreadDetail(w, r)
	case isMessageHTMLPath(r.URL.Path):
		s.serveMessageHTML(w, r)
	case isMessagePartPath(r.URL.Path):
		s.serveMessagePart(w, r)
	case isMessageRawPath(r.URL.Path):
		s.serveMessageRaw(w, r)
	case r.URL.Path == "/api/actions":
		s.serveActionsRoute(w, r)
	case isActionUndoPath(r.URL.Path):
		s.serveActionUndoRoute(w, r)
	case r.URL.Path == "/api/events":
		s.serveEvents(w, r)
	case r.URL.Path == "/api/img":
		s.serveImageProxy(w, r)
	case r.URL.Path == "/api/uploads":
		s.serveUploadRoute(w, r)
	case isDraftSendPath(r.URL.Path):
		s.serveDraftSendRoute(w, r)
	case isDraftPath(r.URL.Path):
		s.serveDraftRoute(w, r)
	case isSendUndoPath(r.URL.Path):
		s.serveSendUndoRoute(w, r)
	case r.URL.Path == "/api/smtp_credentials":
		s.serveSMTPCredentialsRoute(w, r)
	case strings.HasPrefix(r.URL.Path, "/api/senders/"):
		s.serveSendersRoute(w, r)
	default:
		writeFailure(w, s.deps.Logger, Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That endpoint does not exist.",
		})
	}
}

// serveSessionRoute dispatches /api/session by method (014): GET/HEAD reads the
// current user and settings, POST is the existing sign-in, else 405. The POST is
// wrapped by the §5.3 CSRF and §16 body cap; the GET is a plain authenticated
// read.
func (s *server) serveSessionRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveSession(w, r)
	case http.MethodPost:
		s.serveProtected(w, r, s.deps.SignIn)
	case http.MethodDelete:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.deleteSession))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead, http.MethodPost, http.MethodDelete)
	}
}

// serveFoldersRoute dispatches GET (list) and POST (create) on /api/folders. The
// GET is authenticated; the POST is authenticated and wrapped by the §5.3 CSRF
// and §16 body cap (013, plan §2.3).
func (s *server) serveFoldersRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveFolders(w, r)
	case http.MethodPost:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.createFolder))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodPost)
	}
}

// serveFolderByID dispatches PATCH (rename/move) and DELETE on
// /api/folders/{id}.
func (s *server) serveFolderByID(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPatch:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.renameFolder))
	case http.MethodDelete:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.deleteFolder))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodPatch, http.MethodDelete)
	}
}

// serveActionsRoute dispatches POST on /api/actions.
func (s *server) serveActionsRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeMethodNotAllowed(w, r, http.MethodPost)

		return
	}

	s.serveProtectedAPI(w, r, http.HandlerFunc(s.postAction))
}

// serveActionUndoRoute dispatches POST on /api/actions/{id}/undo.
func (s *server) serveActionUndoRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeMethodNotAllowed(w, r, http.MethodPost)

		return
	}

	s.serveProtectedAPI(w, r, http.HandlerFunc(s.postUndo))
}

// serveThreadsRoute serves the authenticated GET /api/threads list.
func (s *server) serveThreadsRoute(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	s.serveThreads(w, r)
}

// serveProtectedAPI wraps an authenticated, state-changing handler with the
// §5.3 CSRF check and the §16 body cap, then authenticates and dispatches
// (013, plan §2.3). Auth runs after CSRF so a forged cross-origin write never
// reaches the session check.
func (s *server) serveProtectedAPI(w http.ResponseWriter, r *http.Request, h http.Handler) {
	if !s.csrfOK(w, r) {
		return
	}

	body, ok := s.readCapped(w, r)
	if !ok {
		return
	}

	r.Body = io.NopCloser(bytes.NewReader(body))

	r2, ok := s.authenticate(w, r)
	if !ok {
		return
	}

	h.ServeHTTP(w, r2)
}

// serveProtected wraps a state-changing API handler with the §5.3 CSRF check
// and the §16 body cap. The CSRF refusal never reaches the service.
func (s *server) serveProtected(w http.ResponseWriter, r *http.Request, h http.Handler) {
	if !s.csrfOK(w, r) {
		return
	}

	body, ok := s.readCapped(w, r)
	if !ok {
		return
	}

	r.Body = io.NopCloser(bytes.NewReader(body))
	h.ServeHTTP(w, r)
}

// csrfOK enforces the §5.3 rule: a non-GET/HEAD request must carry X-Velo: 1
// and an Origin exactly equal to public_url. Every failure is one opaque 403.
func (s *server) csrfOK(w http.ResponseWriter, r *http.Request) bool {
	if r.Method == http.MethodGet || r.Method == http.MethodHead {
		return true
	}

	refuse := func() bool {
		writeFailure(w, s.deps.Logger, Failure{
			Status: http.StatusForbidden, Code: "request_refused",
			Message: "This request was refused.",
		})

		return false
	}

	if r.Header.Get("X-Velo") != "1" {
		return refuse()
	}

	origin := r.Header.Get("Origin")
	if origin == "" || origin != s.deps.Origin {
		return refuse()
	}

	return true
}

// readCapped reads the request body up to maxBodyBytes. An over-cap body is a
// 413 request_too_large and never reaches the service; a read failure is a 400
// (plan §2.3).
func (s *server) readCapped(w http.ResponseWriter, r *http.Request) ([]byte, bool) {
	if r.Body == nil {
		return nil, true
	}

	limited := http.MaxBytesReader(w, r.Body, maxBodyBytes)

	body, err := io.ReadAll(limited)
	if err != nil {
		var tooLarge *http.MaxBytesError
		if errors.As(err, &tooLarge) {
			writeFailure(w, s.deps.Logger, Failure{
				Status: http.StatusRequestEntityTooLarge, Code: "request_too_large",
				Message: "That request is too large.",
			})

			return nil, false
		}

		writeFailure(w, s.deps.Logger, Failure{
			Status: http.StatusBadRequest, Code: "invalid_request",
			Message: "The request couldn't be read.",
		})

		return nil, false
	}

	return body, true
}

// serveAsset serves a hashed build asset from the embedded FS with long-lived
// immutable caching. A missing asset is a 404, never the shell; a traversal
// attempt serves nothing (plan §2.3).
func (s *server) serveAsset(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	if hasDotDot(r.URL.Path) {
		http.NotFound(w, r)

		return
	}

	if s.assets == nil || !s.assets.Found(r) {
		http.NotFound(w, r)

		return
	}

	w.Header().Set("Cache-Control", "public, max-age=31536000, immutable")
	s.assets.ServeHTTP(w, r)
}

// hasSessionCookie reports whether the request carries a session cookie. It is
// a presence check only, never a validation: the bootstrap's signedIn flag just
// lets the first paint skip the sign-in form for a likely-signed-in browser, and
// the first 401 still collapses the shell to sign-in (014, plan §3).
func hasSessionCookie(r *http.Request) bool {
	_, err := r.Cookie(auth.CookieName)

	return err == nil
}

// serveShell serves index.html with the bootstrap JSON substituted for every
// page path (SPEC §14.1). index.html is revalidated so a policy change reaches
// browsers; a missing build is a 503, not a panic.
func (s *server) serveShell(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	if !s.shellOK {
		w.Header().Set("Content-Type", "text/plain; charset=utf-8")
		w.WriteHeader(http.StatusServiceUnavailable)
		_, _ = io.WriteString(w, "web assets are not built; run `make web`\n")

		return
	}

	// A shell without the token is served as-is (a token-less build), which is
	// what bytes.Replace leaves unchanged.
	signedIn := hasSessionCookie(r)
	page := bytes.Replace(s.shell, []byte(bootstrapPlaceholder),
		[]byte(s.bootstrap[bootstrapIndex(s.deps.AllowCustomServers, signedIn)]), 1)

	w.Header().Set("Content-Type", "text/html; charset=utf-8")
	w.Header().Set("Cache-Control", "no-cache")
	w.WriteHeader(http.StatusOK)

	if r.Method != http.MethodHead {
		_, _ = w.Write(page)
	}
}

// writeMethodNotAllowed writes the JSON 405 envelope and the Allow header.
func (s *server) writeMethodNotAllowed(w http.ResponseWriter, r *http.Request, allow ...string) {
	w.Header().Set("Allow", strings.Join(allow, ", "))
	writeFailure(w, s.deps.Logger, Failure{
		Status: http.StatusMethodNotAllowed, Code: "method_not_allowed",
		Message: "That method isn't allowed here.",
	})
}

// methodAllowed reports whether r's method (or HEAD, which every GET route
// tolerates) is in the allowed set.
func methodAllowed(r *http.Request, allowed ...string) bool {
	for _, m := range allowed {
		if r.Method == m {
			return true
		}
	}

	return false
}

// hasDotDot reports whether any path segment is "..".
func hasDotDot(p string) bool {
	for _, seg := range strings.Split(path.Clean(p), "/") {
		if seg == ".." {
			return true
		}
	}

	return false
}
