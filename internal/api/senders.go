package api

import (
	"net/http"
	"net/url"
	"strings"
)

// This file serves the per-sender remote-image allowlist (016, SPEC §13.3, plan
// §2.6): POST /api/senders/{addr}/images adds an address and DELETE removes it.
// Both are idempotent 204s behind the §5.3 CSRF check and auth, and the address
// is normalized (trim, lowercase) before it reaches the store.
//
// The address is a user's correspondent, so it must never reach the request log
// or a handler error log (SPEC §16). requestLog redacts this path family (see
// middleware.go) and the handlers here log nothing about the address.

// serveSendersRoute dispatches /api/senders/{addr}/images by method.
func (s *server) serveSendersRoute(w http.ResponseWriter, r *http.Request) {
	addr, ok := senderImagesAddress(r.URL.Path)
	if !ok {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That endpoint does not exist.",
		})

		return
	}

	switch r.Method {
	case http.MethodPost:
		s.serveProtectedAPI(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.addSenderImages(w, r, addr)
		}))
	case http.MethodDelete:
		s.serveProtectedAPI(w, r, http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			s.removeSenderImages(w, r, addr)
		}))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodPost, http.MethodDelete)
	}
}

// senderImagesAddress parses {addr} from /api/senders/{addr}/images, decoding
// the percent-encoded segment. A missing or empty segment reports false.
func senderImagesAddress(p string) (string, bool) {
	rest := strings.TrimPrefix(p, "/api/senders/")
	if !strings.HasSuffix(rest, "/images") {
		return "", false
	}

	raw := strings.TrimSuffix(rest, "/images")
	if raw == "" || strings.Contains(raw, "/") {
		return "", false
	}

	addr, err := url.PathUnescape(raw)
	if err != nil {
		return "", false
	}

	addr = normalizeSenderAddress(addr)
	if addr == "" {
		return "", false
	}

	return addr, true
}

// addSenderImages adds addr to the caller's allowlist (idempotent 204).
func (s *server) addSenderImages(w http.ResponseWriter, r *http.Request, addr string) {
	_, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	if addr == "" || !strings.Contains(addr, "@") {
		s.writeInvalidRequest(w, "That address is not valid.")

		return
	}

	if err := s.deps.Accounts.AddImageSender(r.Context(), user.ID, addr); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// removeSenderImages removes addr from the caller's allowlist (idempotent 204).
func (s *server) removeSenderImages(w http.ResponseWriter, r *http.Request, addr string) {
	_, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	if err := s.deps.Accounts.RemoveImageSender(r.Context(), user.ID, addr); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}
