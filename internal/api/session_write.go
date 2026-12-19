package api

import (
	"errors"
	"net/http"

	"velo/internal/auth"
)

// deleteSession handles DELETE /api/session (031, SPEC §5.5): it signs out this
// session and clears the cookie, or, with ?others=1, signs out every other
// session of the user while keeping this one. It is idempotent: an unknown cookie
// is the same 204 as a known one.
func (s *server) deleteSession(w http.ResponseWriter, r *http.Request) {
	_, _, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	cookie, ok := s.sessionCookie(w, r)
	if !ok {
		return
	}

	others := r.URL.Query().Get("others") == "1"

	var err error
	if others {
		err = s.deps.Auth.SignOutOthers(r.Context(), cookie)
	} else {
		err = s.deps.Auth.SignOut(r.Context(), cookie)
	}

	if err != nil {
		if errors.Is(err, auth.ErrSignedOut) {
			s.writeSignedOut(w, r)

			return
		}

		s.writeInternal(w, r, err)

		return
	}

	// A self sign-out clears the cookie so the browser forgets it; a
	// sign-out-everywhere keeps this session's cookie (it is still valid).
	if !others {
		clearSessionCookie(w, s.deps.Secure)
	}

	w.WriteHeader(http.StatusNoContent)
}

// clearSessionCookie expires the session cookie. The attributes mirror
// setSessionCookie so a browser matches and removes the existing cookie.
func clearSessionCookie(w http.ResponseWriter, secure bool) {
	http.SetCookie(w, &http.Cookie{
		Name:     auth.CookieName,
		Value:    "",
		Path:     "/",
		Secure:   secure,
		MaxAge:   -1,
		HttpOnly: true,
		SameSite: http.SameSiteLaxMode,
	})
}
