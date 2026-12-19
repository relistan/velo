package api

import (
	"context"
	"log/slog"
	"net/http"
	"strings"
	"sync"
)

// securityHeaders adds the SPEC.md §16 response headers to every response,
// static included (plan §2.3): the verbatim CSP, Referrer-Policy, nosniff, a
// minimal non-enabling Permissions-Policy, and HSTS only under an HTTPS
// public_url.
func securityHeaders(secure bool, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		h := w.Header()
		h.Set("Content-Security-Policy", contentSecurityPolicy)
		h.Set("Referrer-Policy", "no-referrer")
		h.Set("X-Content-Type-Options", "nosniff")
		h.Set("Permissions-Policy", "accelerometer=(), camera=(), geolocation=(), microphone=()")

		if secure {
			h.Set("Strict-Transport-Security", "max-age=31536000; includeSubDomains")
		}

		next.ServeHTTP(w, r)
	})
}

// contentSecurityPolicy is SPEC.md §16's policy verbatim.
const contentSecurityPolicy = "default-src 'self'; " +
	"script-src 'self'; " +
	"style-src 'self' 'unsafe-inline'; " +
	"img-src 'self' data: blob:; " +
	"frame-src 'self'; " +
	"connect-src 'self'; " +
	"object-src 'none'; " +
	"base-uri 'none'; " +
	"form-action 'self'; " +
	"frame-ancestors 'none'"

// requestLog logs method, path (without query), status and duration through l,
// timed with the injected clock. It never logs headers, cookies, bodies or the
// query string — a `?email=` is an address (plan §2.3, SPEC §16). It passes
// Flush and Unwrap through so 020's SSE writers are not buffered forever.
func requestLog(l *slog.Logger, clock Clock, next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		start := clock.Now()
		rec := &statusRecorder{ResponseWriter: w, status: http.StatusOK}

		// A per-request holder lets the auth edge record the user-key hash after
		// the session resolves; this log line runs after the handler, so it can
		// name the user without any handler having to thread the value back.
		fields := &logFields{}
		r = r.WithContext(context.WithValue(r.Context(), logFieldsKey{}, fields))

		next.ServeHTTP(rec, r)

		attrs := []any{
			"method", r.Method,
			"path", logPath(r.URL.Path),
			"status", rec.status,
			"duration", clock.Now().Sub(start),
		}
		attrs = append(attrs, fields.attrs()...)

		l.Info("http request", attrs...)
	})
}

// logFieldsKey is the context key carrying the per-request log holder.
type logFieldsKey struct{}

// logFields is the mutable per-request record the middleware reads after the
// handler returns: only a short user-key hash may be added (SPEC §16).
type logFields struct {
	mu       sync.Mutex
	userHash string
}

// setUserHash records the request's short user-key hash for the request log.
func (f *logFields) setUserHash(hash string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.userHash = hash
}

// attrs returns the extra slog attributes for the request, or nil.
func (f *logFields) attrs() []any {
	f.mu.Lock()
	defer f.mu.Unlock()

	if f.userHash == "" {
		return nil
	}

	return []any{"user_hash", f.userHash}
}

// requestLogFields returns the current request's log holder, or nil.
func requestLogFields(r *http.Request) *logFields {
	f, _ := r.Context().Value(logFieldsKey{}).(*logFields)

	return f
}

// userLogAttrs builds handler-error attributes that carry the authenticated
// user's short key hash when the request has one, so post-auth errors can be
// tied to a user without naming them (SPEC §16, P4).
func userLogAttrs(r *http.Request, attrs ...any) []any {
	f := requestLogFields(r)
	if f == nil {
		return attrs
	}

	f.mu.Lock()
	hash := f.userHash
	f.mu.Unlock()

	if hash == "" {
		return attrs
	}

	return append(attrs, "user_hash", hash)
}

// userHashPrefix shortens a user-key hash to the 12 hex characters the worker
// logs, so the API and worker name the same user the same way (SPEC §16).
func userHashPrefix(hash string) string {
	if len(hash) > 12 {
		return hash[:12]
	}

	return hash
}

// senderPathPrefix is the route family whose {addr} segment carries a
// correspondent's address and must never reach a log line (SPEC §16, plan §2.6).
const senderPathPrefix = "/api/senders/"

// senderRouteFamily is the redacted spelling logged for any sender route.
const senderRouteFamily = "/api/senders/:addr/images"

// logPath returns the path a log line may carry: the route family for the
// sender allowlist (never the address), and the path itself otherwise. Handler
// error logs use it too, so an address cannot leak through either sink.
func logPath(p string) string {
	if strings.HasPrefix(p, senderPathPrefix) {
		return senderRouteFamily
	}

	return p
}

// statusRecorder captures the status code for the request log while forwarding
// Flush and Unwrap so streaming writers keep working (plan §2.3, 020).
type statusRecorder struct {
	http.ResponseWriter
	status      int
	wroteHeader bool
}

// WriteHeader records the status once and forwards it. A second call is
// ignored, matching net/http's own behaviour (the first header wins).
func (r *statusRecorder) WriteHeader(status int) {
	if r.wroteHeader {
		return
	}

	r.status = status
	r.wroteHeader = true
	r.ResponseWriter.WriteHeader(status)
}

// Write records an implicit 200 if no header was written yet.
func (r *statusRecorder) Write(b []byte) (int, error) {
	if !r.wroteHeader {
		r.WriteHeader(http.StatusOK)
	}

	return r.ResponseWriter.Write(b)
}

// Flush forwards to the underlying writer when it supports flushing.
func (r *statusRecorder) Flush() {
	if f, ok := r.ResponseWriter.(http.Flusher); ok {
		f.Flush()
	}
}

// Unwrap exposes the underlying writer to http.ResponseController (020's SSE).
func (r *statusRecorder) Unwrap() http.ResponseWriter {
	return r.ResponseWriter
}

// compile-time assertions that the recorder forwards the optional interfaces.
var (
	_ http.Flusher                              = (*statusRecorder)(nil)
	_ interface{ Unwrap() http.ResponseWriter } = (*statusRecorder)(nil)
)
