package api

import (
	"encoding/json"
	"log/slog"
	"net"
	"net/http"
	"net/netip"
)

// writeJSON writes v as JSON with the given status. A marshal failure cannot be
// recovered after headers are sent, so it is logged and the status is left as
// is. Every handler in this package shares it, so the envelope shape cannot
// drift between endpoints (SPEC.md §14.1).
func writeJSON(w http.ResponseWriter, log *slog.Logger, status int, v any) {
	w.Header().Set("Content-Type", "application/json")
	w.WriteHeader(status)

	if err := json.NewEncoder(w).Encode(v); err != nil {
		log.Error("api: encode response", "error", err)
	}
}

// writeFailure writes the §14.1 error envelope for a classified error.
func writeFailure(w http.ResponseWriter, log *slog.Logger, f Failure) {
	writeJSON(w, log, f.Status, errorEnvelope{Error: errorBody{Code: f.Code, Message: f.Message}})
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
