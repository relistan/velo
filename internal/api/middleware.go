package api

import (
	"log/slog"
	"net/http"
	"strings"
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

		next.ServeHTTP(rec, r)

		l.Info("http request",
			"method", r.Method,
			"path", logPath(r.URL.Path),
			"status", rec.status,
			"duration", clock.Now().Sub(start),
		)
	})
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
