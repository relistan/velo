// Package api is the HTTP edge of Velo (SPEC.md §14): it decodes requests,
// resolves the client IP, calls the domain services and writes the JSON
// envelope. Policy lives in the service packages; this package only translates
// (plan §2.1). 005 adds the sign-in handler; 007 wires it into the router with
// the rest of the surface.
package api

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
	"time"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/signin"
)

// SignInService is the slice of *signin.Service the handler needs.
type SignInService interface {
	SignIn(ctx context.Context, req signin.Request) (signin.Result, error)
}

// SignInHandler serves POST /api/session (SPEC.md §5.1, §14.2).
type SignInHandler struct {
	svc     SignInService
	trusted []netip.Prefix
	log     *slog.Logger
}

// NewSignInHandler builds the sign-in handler. trusted is the parsed
// http.trusted_proxies list; log may be nil.
func NewSignInHandler(svc SignInService, trusted []netip.Prefix, log *slog.Logger) *SignInHandler {
	if log == nil {
		log = slog.New(slog.DiscardHandler)
	}

	return &SignInHandler{svc: svc, trusted: trusted, log: log}
}

// signInRequest is the JSON body 006's FakeApi and the goldens bind to
// (plan §2.3).
type signInRequest struct {
	Username     string          `json:"username"`
	Password     string          `json:"password"`
	Remember     bool            `json:"remember"`
	SMTPPassword *string         `json:"smtp_password,omitempty"`
	Servers      *serversRequest `json:"servers,omitempty"`
}

// serversRequest is the optional custom-servers block.
type serversRequest struct {
	IMAP *endpointRequest `json:"imap,omitempty"`
	SMTP *endpointRequest `json:"smtp,omitempty"`
}

// endpointRequest is one user-supplied endpoint.
type endpointRequest struct {
	Host     string `json:"host"`
	Port     int    `json:"port"`
	Security string `json:"security"`
}

// sessionResponse is a minimal success summary. 006 pins the exact fields; the
// cookie is set as a header, not in the body.
type sessionResponse struct {
	User userSummary `json:"user"`
}

// userSummary identifies the signed-in user without leaking the stored key.
type userSummary struct {
	ID       int64  `json:"id"`
	Username string `json:"username"`
}

// errorEnvelope is the SPEC.md §14.1 error shape.
type errorEnvelope struct {
	Error errorBody `json:"error"`
}

type errorBody struct {
	Code    string `json:"code"`
	Message string `json:"message"`
}

// ServeHTTP implements http.Handler.
func (h *SignInHandler) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	req, err := decodeSignIn(r)
	if err != nil {
		h.writeFailure(w, Failure{Status: 400, Code: "invalid_request",
			Message: "The sign-in request couldn't be read."})

		return
	}

	ip := auth.ClientIP(peerAddr(r), r.Header.Values("X-Forwarded-For"), h.trusted)
	req.ClientIP = ip

	result, err := h.svc.SignIn(r.Context(), req)
	if err != nil {
		h.writeFailure(w, Classify(err))

		return
	}

	setSessionCookie(w, result.Cookie)

	h.writeJSON(w, http.StatusOK, sessionResponse{
		User: userSummary{ID: result.User.ID, Username: result.User.Key.Username},
	})
}

// decodeSignIn reads and validates the JSON body, translating the request's
// servers block into signin endpoints.
func decodeSignIn(r *http.Request) (signin.Request, error) {
	var body signInRequest

	dec := json.NewDecoder(r.Body)
	if err := dec.Decode(&body); err != nil {
		return signin.Request{}, err
	}

	req := signin.Request{
		Username:     body.Username,
		Password:     body.Password,
		Remember:     body.Remember,
		SMTPPassword: body.SMTPPassword,
	}

	if body.Servers != nil {
		imapEp, err := toEndpoint(body.Servers.IMAP)
		if err != nil {
			return signin.Request{}, err
		}

		smtpEp, err := toEndpoint(body.Servers.SMTP)
		if err != nil {
			return signin.Request{}, err
		}

		req.IMAP = imapEp
		req.SMTP = smtpEp
	}

	return req, nil
}

// toEndpoint maps one endpoint request, or returns nil for an absent block.
// The request vocabulary is only tls and starttls: security="none" is a
// config-gated dev mode (SPEC.md §4) and is never accepted from a request, so a
// user cannot make Velo send a password in the clear (INTENT P2).
func toEndpoint(ep *endpointRequest) (*signin.Endpoint, error) {
	if ep == nil {
		return nil, nil
	}

	sec := imapc.Security(ep.Security)
	if !sec.Valid() || sec == imapc.SecurityNone {
		return nil, errors.New("api: unknown security mode")
	}

	return &signin.Endpoint{Host: ep.Host, Port: ep.Port, Security: sec}, nil
}

// peerAddr extracts the connection peer's address, or an invalid address when
// it cannot be parsed (ClientIP then treats the request as untrusted).
func peerAddr(r *http.Request) netip.Addr {
	host, _, err := net.SplitHostPort(r.RemoteAddr)
	if err != nil {
		host = r.RemoteAddr
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return netip.Addr{}
	}

	return addr.Unmap()
}

// setSessionCookie maps auth.Cookie onto http.Cookie (SPEC.md §5.3).
func setSessionCookie(w http.ResponseWriter, c auth.Cookie) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CookieName,
		Value:    c.Value,
		Path:     c.Path,
		Secure:   c.Secure,
		HttpOnly: c.HTTPOnly,
		SameSite: toSameSite(c.SameSite),
		MaxAge:   maxAgeSeconds(c.MaxAge),
	})
}

// maxAgeSeconds converts a cookie lifetime to Max-Age seconds; zero means a
// browser-session cookie.
func maxAgeSeconds(d time.Duration) int {
	if d <= 0 {
		return 0
	}

	return int(d / time.Second)
}

// toSameSite maps auth.SameSite onto net/http's enum.
func toSameSite(s auth.SameSite) http.SameSite {
	switch s {
	case auth.SameSiteLax:
		return http.SameSiteLaxMode
	case auth.SameSiteStrict:
		return http.SameSiteStrictMode
	case auth.SameSiteNone:
		return http.SameSiteNoneMode
	case auth.SameSiteDefault:
		return http.SameSiteDefaultMode
	default:
		return http.SameSiteDefaultMode
	}
}

// writeFailure writes the classified error envelope.
func (h *SignInHandler) writeFailure(w http.ResponseWriter, f Failure) {
	h.writeJSON(w, f.Status, errorEnvelope{Error: errorBody{Code: f.Code, Message: f.Message}})
}

// writeJSON writes v as JSON with the given status. A marshal failure cannot be
// recovered after headers are sent, so it is logged and the status is left as
// is.
func (h *SignInHandler) writeJSON(w http.ResponseWriter, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(v); err != nil {
		h.log.Error("api: encode response", "error", err)
	}
}
