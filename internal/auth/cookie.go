package auth

import "time"

// CookieName is the session cookie's name (SPEC §5.2).
const CookieName = "velo_session"

// SameSite mirrors net/http.SameSite without importing net/http (depguard bans
// it outside the API edge). 005 maps these onto http.Cookie.
type SameSite int

const (
	// SameSiteDefault leaves the attribute unset.
	SameSiteDefault SameSite = iota
	// SameSiteLax is the policy Velo sets (SPEC §5.3).
	SameSiteLax
	// SameSiteStrict is available for completeness.
	SameSiteStrict
	// SameSiteNone is available for completeness.
	SameSiteNone
)

// Cookie is the session cookie's metadata as a plain struct, so 005 can build
// the *http.Cookie without auth touching http or config (SPEC §5.3). MaxAge is
// zero for a browser-session cookie (non-remember); it is session_days for a
// remember session.
type Cookie struct {
	Value    string
	Path     string
	Secure   bool
	HTTPOnly bool
	SameSite SameSite
	MaxAge   time.Duration
}
