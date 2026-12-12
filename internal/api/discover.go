package api

import (
	"context"
	"log/slog"
	"net/http"
	"net/netip"

	"velo/internal/auth"
	"velo/internal/discover"
	"velo/internal/signin"
)

// DiscoverService is the slice of *discover.Service the handler needs.
type DiscoverService interface {
	Lookup(ctx context.Context, email string) discover.Result
}

// RequestLimiter counts a non-sign-in request against the §5.4 per-IP request
// window. *auth.Limiter satisfies it through AdmitRequest.
type RequestLimiter interface {
	AdmitRequest(ip netip.Addr) auth.Decision
}

// DiscoverHandler serves GET /api/discover?email= (SPEC.md §5.1.2, §14.2). It
// is callable without a session — it runs on the sign-in page — and is limited
// per IP under the sign-in request window. It never distinguishes an unknown
// domain from a domain with no records.
type DiscoverHandler struct {
	svc     DiscoverService
	limiter RequestLimiter
	trusted []netip.Prefix
	log     *slog.Logger
}

// NewDiscoverHandler builds the discover handler. limiter may be nil (no request
// window), trusted is the parsed http.trusted_proxies list, and log may be nil.
func NewDiscoverHandler(
	svc DiscoverService, limiter RequestLimiter, trusted []netip.Prefix, log *slog.Logger,
) *DiscoverHandler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &DiscoverHandler{svc: svc, limiter: limiter, trusted: trusted, log: log}
}

// discoverResponse is the §14.2 answer: each endpoint is null when it did not
// resolve. The security mode comes from the record that answered, never from a
// guess at the port (plan §2.5, plan-review note 2).
type discoverResponse struct {
	IMAP *discoverEndpoint `json:"imap"`
	SMTP *discoverEndpoint `json:"smtp"`
}

// discoverEndpoint is one resolved server triple.
type discoverEndpoint struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
}

// ServeHTTP implements http.Handler.
func (h *DiscoverHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	if h.limiter != nil {
		ip := auth.ClientIP(peerAddr(r), r.Header.Values("X-Forwarded-For"), h.trusted)
		if h.limiter.AdmitRequest(ip) == auth.RateLimited {
			writeFailure(w, h.log, Classify(signin.ErrRateLimited))

			return
		}
	}

	result := h.svc.Lookup(r.Context(), r.URL.Query().Get("email"))

	writeJSON(w, h.log, http.StatusOK, discoverResponse{
		IMAP: toDiscoverEndpoint(result.IMAP),
		SMTP: toDiscoverEndpoint(result.SMTP),
	})
}

// toDiscoverEndpoint maps a resolved endpoint, or nil for "not found".
func toDiscoverEndpoint(ep *discover.Endpoint) *discoverEndpoint {
	if ep == nil {
		return nil
	}

	return &discoverEndpoint{Host: ep.Host, Port: ep.Port, Security: string(ep.Security)}
}
