// Package auth holds Velo's session policy on top of the credential vault
// (SPEC §5.2-§5.5): starting a session, authenticating a cookie and sliding its
// expiry, signing out, plus the in-memory brute-force limiter (§5.4) and client
// IP resolution behind trusted proxies.
//
// It owns no goroutine, imports neither net nor net/http (depguard forbids both
// outside netguard/imapc/api/cmd), and reads no wall-clock time: the clock, the
// random source and the store are all injected. 005 builds the sign-in HTTP flow
// on top of Manager, and 007/005 drive Limiter.Sweep from a ticker.
package auth

import (
	"context"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"
	"unicode"
	"unicode/utf8"

	"velo/internal/store"
	"velo/internal/vault"
)

// ErrSignedOut is the one opaque error every cookie failure collapses to at the
// API edge: an unknown, malformed, wrong-key, expired or re-minted-away cookie
// is indistinguishable, so the answer reveals nothing about which check failed.
var ErrSignedOut = errors.New("auth: signed out")

// refreshInterval is how often a remember session may be re-minted (SPEC §5.3:
// "refreshed at most once a day").
const refreshInterval = 24 * time.Hour

// Store is the slice of *store.Velo the session manager needs: create, look up,
// slide and delete rows. Ending all sessions at once (SPEC §5.5) uses
// DeleteAllSessions, which the store exposes as its own method.
type Store interface {
	CreateSession(ctx context.Context, s store.Session) error
	Session(ctx context.Context, idHash []byte) (store.Session, error)
	TouchSession(ctx context.Context, idHash []byte, lastSeenAt, expiresAt time.Time) error
	DeleteSession(ctx context.Context, idHash []byte) error
	DeleteOtherSessions(ctx context.Context, userID int64, keep []byte) error
	// UpdateSessionSMTP replaces (or clears, for "" and nil) one session's
	// separate SMTP login and sealed SMTP password (025, SPEC §5.6).
	UpdateSessionSMTP(ctx context.Context, idHash []byte, username string, blob []byte) error
	// UpdateSessionSMTPUsername changes only the separate SMTP login, keeping
	// the sealed password (velo-bf4).
	UpdateSessionSMTPUsername(ctx context.Context, idHash []byte, username string) error
}

// maxSMTPUsernameBytes caps a separate SMTP login. It is the longest an
// address can be (RFC 5321's 254 octets), which no real login exceeds.
const maxSMTPUsernameBytes = 254

// ErrInvalidSMTPUsername reports a separate SMTP login that is too long, not
// valid UTF-8 or holds a control character (CR, LF and NUL included), which
// could otherwise be smuggled into the SMTP AUTH exchange (SPEC §5.6). It never
// carries the offending value.
var ErrInvalidSMTPUsername = errors.New("auth: invalid SMTP username")

// NormalizeSMTPUsername validates and returns the separate SMTP login to store
// for a session: trimmed of surrounding space, and "" (same as IMAP) when blank
// or when it equals the IMAP username, so a login pinned to the account name
// never goes stale if the default is later what the user meant (SPEC §5.6). A
// login that fails validation is ErrInvalidSMTPUsername.
func NormalizeSMTPUsername(smtpUsername, imapUsername string) (string, error) {
	smtpUsername = strings.TrimSpace(smtpUsername)

	if len(smtpUsername) > maxSMTPUsernameBytes || !utf8.ValidString(smtpUsername) ||
		strings.ContainsFunc(smtpUsername, unicode.IsControl) {
		return "", ErrInvalidSMTPUsername
	}

	if smtpUsername == imapUsername {
		return "", nil
	}

	return smtpUsername, nil
}

// Config is the session policy the manager enforces, taken from config.Limits
// and the public URL's scheme (SPEC §5.3). It is plain values, not the config
// struct, so auth never imports config.
type Config struct {
	// SessionDays is the remember session's sliding lifetime.
	SessionDays int
	// SessionIdleHours is the non-remember session's idle lifetime.
	SessionIdleHours int
	// SecureCookie is true when public_url is HTTPS.
	SecureCookie bool
}

// StartParams is one sign-in: the user, whether the browser asked to stay
// signed in, and the IMAP password plus an optional separate SMTP login and
// password (empty and nil mean "same as IMAP", SPEC §5.6). Either may be set
// without the other.
type StartParams struct {
	UserID       int64
	Remember     bool
	IMAPPassword string
	SMTPUsername string
	SMTPPassword *string
}

// Authenticated is a successfully authenticated cookie. The passwords are
// decode hooks so a caller decrypts only when it needs one (SPEC §5.2), and
// NewCookie is non-nil only when a remember session was re-minted.
type Authenticated struct {
	UserID   int64
	Remember bool
	// SessionHash is sha256(session id), the same fixed-size key the store holds
	// the session under. The API keys its per-session rate limit with it, so the
	// limiter never sees the raw cookie (SPEC §16, P2/P4).
	SessionHash [sha256.Size]byte
	// IMAPPassword decrypts and returns the session's IMAP password on demand.
	IMAPPassword func() (string, error)
	// SMTPPassword decrypts and returns the session's separate SMTP password on
	// demand, or ("", nil) when the session sends with the IMAP credentials.
	SMTPPassword func() (string, error)
	// SMTPUsername is the session's separate SMTP login, or "" when it sends as
	// the IMAP username. A login is not a secret, so it is not behind a hook.
	SMTPUsername string
	// NewCookie is the replacement cookie when Authenticate re-minted a remember
	// session; nil otherwise.
	NewCookie *Cookie
	// SMTPCredentialsSet reports whether this session carries a separate SMTP
	// login or password. It is an explicit flag, not "SMTPPassword returned
	// non-empty": an empty reply also means "same as IMAP", so the two are
	// distinct (§5.6, plan-review note 4).
	SMTPCredentialsSet bool
	// SMTPPasswordSet reports the narrower fact that the session holds a separate
	// SMTP password (the SMTPPassword hook returns it). A session may set only a
	// separate login, in which case sending still uses the IMAP password.
	SMTPPasswordSet bool
}

// Manager starts, authenticates and signs out sessions.
type Manager struct {
	store Store
	clock Clock
	rand  io.Reader
	cfg   Config
}

// NewManager builds a session manager. rand supplies session ids, keys and GCM
// nonces; clock supplies every timestamp the manager hands the store.
func NewManager(st Store, clock Clock, rand io.Reader, cfg Config) *Manager {
	return &Manager{store: st, clock: clock, rand: rand, cfg: cfg}
}

// Start creates a session for p, sealing both passwords under a fresh session
// key, and returns the cookie the browser must hold. Nothing the store keeps is
// reversible without that cookie.
func (m *Manager) Start(ctx context.Context, p StartParams) (Cookie, error) {
	if p.UserID == 0 {
		return Cookie{}, errors.New("auth: start: missing user id")
	}

	vs, err := vault.NewSession(m.rand)
	if err != nil {
		return Cookie{}, fmt.Errorf("auth: start: %w", err)
	}

	now := m.clock.Now()

	expires := m.expiry(now, p.Remember)

	imapBlob, err := vs.Seal([]byte(p.IMAPPassword), vault.PurposeIMAP, p.UserID)
	if err != nil {
		return Cookie{}, fmt.Errorf("auth: start: seal imap: %w", err)
	}

	var smtpBlob []byte

	if p.SMTPPassword != nil {
		smtpBlob, err = vs.Seal([]byte(*p.SMTPPassword), vault.PurposeSMTP, p.UserID)
		if err != nil {
			return Cookie{}, fmt.Errorf("auth: start: seal smtp: %w", err)
		}
	}

	row := store.Session{
		IDHash:     vs.IDHash(),
		UserID:     p.UserID,
		CreatedAt:  now,
		ExpiresAt:  expires,
		LastSeenAt: now,
		Remember:   p.Remember,
		IMAPSecret: imapBlob,
		SMTPSecret: smtpBlob,

		SMTPUsername: p.SMTPUsername,
	}

	if err := m.store.CreateSession(ctx, row); err != nil {
		return Cookie{}, fmt.Errorf("auth: start: %w", err)
	}

	return m.cookie(vs, p.Remember), nil
}

// Authenticate looks up the session behind raw, rejects it opaquely if expired
// (deleting only that row), slides its expiry, and re-mints a remember session
// due for a daily refresh. Every cookie failure is ErrSignedOut.
func (m *Manager) Authenticate(ctx context.Context, raw string) (Authenticated, error) {
	vs, err := vault.ParseCookieValue(raw)
	if err != nil {
		return Authenticated{}, ErrSignedOut
	}

	idHash := vs.IDHash()

	row, err := m.store.Session(ctx, idHash)
	if errors.Is(err, store.ErrNotFound) {
		return Authenticated{}, ErrSignedOut
	}

	if err != nil {
		return Authenticated{}, fmt.Errorf("auth: authenticate: %w", err)
	}

	now := m.clock.Now()

	if !now.Before(row.ExpiresAt) {
		// Only an expired row is deleted; deleting is best-effort, the answer is
		// ErrSignedOut either way.
		_ = m.store.DeleteSession(ctx, idHash)

		return Authenticated{}, ErrSignedOut
	}

	if row.Remember && !now.Before(row.CreatedAt.Add(refreshInterval)) {
		return m.refresh(ctx, vs, row, now)
	}

	var expires time.Time
	if row.Remember {
		expires = row.ExpiresAt
	} else {
		expires = m.expiry(now, false)
	}

	if err := m.store.TouchSession(ctx, idHash, now, expires); err != nil {
		return Authenticated{}, fmt.Errorf("auth: authenticate: touch: %w", err)
	}

	return m.authenticated(vs, row, nil), nil
}

// SignOut deletes the session behind raw. A malformed or unknown cookie deletes
// nothing and is not an error (signing out is idempotent).
func (m *Manager) SignOut(ctx context.Context, raw string) error {
	vs, err := vault.ParseCookieValue(raw)
	if err != nil {
		return nil
	}

	if err := m.store.DeleteSession(ctx, vs.IDHash()); err != nil && !errors.Is(err, store.ErrNotFound) {
		return fmt.Errorf("auth: sign out: %w", err)
	}

	return nil
}

// SignOutOthers deletes every other session of the user behind raw, keeping the
// current one. An unknown cookie leaves nothing to do.
func (m *Manager) SignOutOthers(ctx context.Context, raw string) error {
	vs, err := vault.ParseCookieValue(raw)
	if err != nil {
		return nil
	}

	idHash := vs.IDHash()

	row, err := m.store.Session(ctx, idHash)
	if errors.Is(err, store.ErrNotFound) {
		return nil
	}

	if err != nil {
		return fmt.Errorf("auth: sign out others: %w", err)
	}

	if err := m.store.DeleteOtherSessions(ctx, row.UserID, idHash); err != nil {
		return fmt.Errorf("auth: sign out others: %w", err)
	}

	return nil
}

// refresh re-mints a remember session: it opens both blobs under the old key,
// seals them under a fresh key, creates the new row, then deletes the old one.
// Creating before deleting means a crash or store error leaves the old session
// valid rather than signing the user out.
func (m *Manager) refresh(
	ctx context.Context, old vault.Session, row store.Session, now time.Time,
) (Authenticated, error) {
	imapPassword, err := old.Open(row.IMAPSecret, vault.PurposeIMAP, row.UserID)
	if err != nil {
		return Authenticated{}, ErrSignedOut
	}

	var smtpPassword []byte

	if row.SMTPSecret != nil {
		smtpPassword, err = old.Open(row.SMTPSecret, vault.PurposeSMTP, row.UserID)
		if err != nil {
			return Authenticated{}, ErrSignedOut
		}
	}

	fresh, err := vault.NewSession(m.rand)
	if err != nil {
		return Authenticated{}, fmt.Errorf("auth: refresh: %w", err)
	}

	imapBlob, err := fresh.Seal(imapPassword, vault.PurposeIMAP, row.UserID)
	if err != nil {
		return Authenticated{}, fmt.Errorf("auth: refresh: seal imap: %w", err)
	}

	var smtpBlob []byte

	if smtpPassword != nil {
		smtpBlob, err = fresh.Seal(smtpPassword, vault.PurposeSMTP, row.UserID)
		if err != nil {
			return Authenticated{}, fmt.Errorf("auth: refresh: seal smtp: %w", err)
		}
	}

	newRow := store.Session{
		IDHash:     fresh.IDHash(),
		UserID:     row.UserID,
		CreatedAt:  now,
		ExpiresAt:  m.expiry(now, true),
		LastSeenAt: now,
		Remember:   true,
		IMAPSecret: imapBlob,
		SMTPSecret: smtpBlob,

		SMTPUsername: row.SMTPUsername,
	}

	if err := m.store.CreateSession(ctx, newRow); err != nil {
		return Authenticated{}, fmt.Errorf("auth: refresh: create: %w", err)
	}

	// Delete only the row we minted away from; a concurrent page load may have
	// refreshed too, and its row must survive.
	if err := m.store.DeleteSession(ctx, row.IDHash); err != nil && !errors.Is(err, store.ErrNotFound) {
		return Authenticated{}, fmt.Errorf("auth: refresh: delete old: %w", err)
	}

	cookie := m.cookie(fresh, true)

	return m.authenticated(fresh, newRow, &cookie), nil
}

// authenticated builds the result with on-demand decode hooks over vs.
func (m *Manager) authenticated(vs vault.Session, row store.Session, cookie *Cookie) Authenticated {
	var sessionHash [sha256.Size]byte
	copy(sessionHash[:], vs.IDHash())

	a := Authenticated{
		UserID:      row.UserID,
		Remember:    row.Remember,
		SessionHash: sessionHash,
		NewCookie:   cookie,

		SMTPUsername:       row.SMTPUsername,
		SMTPCredentialsSet: row.SMTPUsername != "",
		IMAPPassword: func() (string, error) {
			pt, err := vs.Open(row.IMAPSecret, vault.PurposeIMAP, row.UserID)
			if err != nil {
				return "", err
			}

			return string(pt), nil
		},
	}

	smtp := row.SMTPSecret
	if smtp == nil {
		a.SMTPPassword = func() (string, error) { return "", nil }
	} else {
		a.SMTPCredentialsSet = true
		a.SMTPPasswordSet = true
		a.SMTPPassword = func() (string, error) {
			pt, err := vs.Open(smtp, vault.PurposeSMTP, row.UserID)
			if err != nil {
				return "", err
			}

			return string(pt), nil
		}
	}

	return a
}

// UpdateSMTPCredentials replaces the separate SMTP login and password of the
// session behind raw, for that session only (SPEC §5.6). The API stores them per
// user as well, through keystore.Roaming, so a later sign-in gets them. An empty username means
// "same as IMAP username" and a nil password "same as IMAP password"; both
// together clear the session's separate credentials. It
// re-seals under the session's existing key — never a fresh session — so the
// cookie is unchanged and other browsers keep their own copy until their next
// sign-in. A malformed or unknown cookie is ErrSignedOut.
func (m *Manager) UpdateSMTPCredentials(
	ctx context.Context, raw string, username string, password *string,
) error {
	vs, err := vault.ParseCookieValue(raw)
	if err != nil {
		return ErrSignedOut
	}

	idHash := vs.IDHash()

	row, err := m.store.Session(ctx, idHash)
	if errors.Is(err, store.ErrNotFound) {
		return ErrSignedOut
	}

	if err != nil {
		return fmt.Errorf("auth: update smtp credentials: %w", err)
	}

	if password == nil && username == "" {
		return m.clearSMTP(ctx, idHash)
	}

	// Re-seal under the same sid/key, so the row key and the cookie do not move.
	// WithRandom is what makes a parsed session able to Seal at all (§5.6,
	// plan-review note 3); it must never be NewSession, which would rotate the
	// cookie and sign the browser out of its own session.
	var blob []byte

	if password != nil {
		blob, err = vs.WithRandom(m.rand).Seal([]byte(*password), vault.PurposeSMTP, row.UserID)
		if err != nil {
			return fmt.Errorf("auth: update smtp credentials: seal: %w", err)
		}
	}

	if err := m.store.UpdateSessionSMTP(ctx, idHash, username, blob); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSignedOut
		}

		return fmt.Errorf("auth: update smtp credentials: %w", err)
	}

	return nil
}

// UpdateSMTPUsername changes only the separate SMTP login of the session behind
// raw and keeps the separate SMTP password it already holds, if any (SPEC §5.6,
// velo-bf4). It is the "password omitted" mode of PUT /api/smtp_credentials: the
// server never returns the password, so a client that only edits the login
// cannot resend it. An empty username means "same as IMAP username". The cookie
// is unchanged. A malformed or unknown cookie is ErrSignedOut.
func (m *Manager) UpdateSMTPUsername(ctx context.Context, raw string, username string) error {
	vs, err := vault.ParseCookieValue(raw)
	if err != nil {
		return ErrSignedOut
	}

	if err := m.store.UpdateSessionSMTPUsername(ctx, vs.IDHash(), username); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSignedOut
		}

		return fmt.Errorf("auth: update smtp username: %w", err)
	}

	return nil
}

// clearSMTP removes the session's separate SMTP login and password, returning it
// to "same as IMAP" (SPEC §5.6).
func (m *Manager) clearSMTP(ctx context.Context, idHash []byte) error {
	if err := m.store.UpdateSessionSMTP(ctx, idHash, "", nil); err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return ErrSignedOut
		}

		return fmt.Errorf("auth: clear smtp credentials: %w", err)
	}

	return nil
}

// expiry computes expires_at for a session starting or sliding at now.
func (m *Manager) expiry(now time.Time, remember bool) time.Time {
	if remember {
		return now.Add(time.Duration(m.cfg.SessionDays) * 24 * time.Hour)
	}

	return now.Add(time.Duration(m.cfg.SessionIdleHours) * time.Hour)
}

// cookie builds the cookie metadata for vs. Max-Age is set only for a remember
// session; a non-remember session is a browser-session cookie (SPEC §5.3).
func (m *Manager) cookie(vs vault.Session, remember bool) Cookie {
	c := Cookie{
		Value:    vs.CookieValue(),
		Path:     "/",
		Secure:   m.cfg.SecureCookie,
		HTTPOnly: true,
		SameSite: SameSiteLax,
	}

	if remember {
		c.MaxAge = time.Duration(m.cfg.SessionDays) * 24 * time.Hour
	}

	return c
}
