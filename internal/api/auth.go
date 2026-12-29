package api

import (
	"context"
	"errors"
	"log/slog"
	"net/http"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/smtpc"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the session-auth edge for the cache-reading API (013, plan §2.3):
// every authenticated route resolves the cookie, re-sets a re-minted remember
// cookie, starts/touches the user's worker (the first-request start §7 promised)
// and answers an opaque 401 signed_out when the session is gone.

// Authenticator is the slice of *auth.Manager the edge needs (013): resolve a
// cookie, replace or clear one session's separate SMTP login and password (025,
// SPEC §5.6), and sign a session out (031, SPEC §5.5).
type Authenticator interface {
	Authenticate(ctx context.Context, raw string) (auth.Authenticated, error)
	UpdateSMTPCredentials(ctx context.Context, raw string, username string, password *string) error
	// UpdateSMTPUsername changes only the separate SMTP login and keeps the saved
	// password: PUT /api/smtp_credentials with the password omitted (velo-bf4).
	UpdateSMTPUsername(ctx context.Context, raw string, username string) error
	// SignOut deletes the session behind raw and is idempotent for an unknown
	// cookie (031, SPEC §5.5).
	SignOut(ctx context.Context, raw string) error
	// SignOutOthers deletes every other session of the user behind raw, keeping
	// the current one (031, SPEC §5.5).
	SignOutOthers(ctx context.Context, raw string) error
}

// AccountStore reads the rows an authenticated request needs: the user (its key
// and connection mode, to start a worker) and the user's settings (page size and
// conversation view), and writes a user's settings (031, SPEC §14.2).
type AccountStore interface {
	UserByID(ctx context.Context, id int64) (store.User, error)
	Settings(ctx context.Context, userID int64) (store.Settings, error)
	// SaveSettings validates and persists a user's settings (031, SPEC §14.2).
	SaveSettings(ctx context.Context, userID int64, s store.Settings) error
	Paths() store.Paths
	// ImageSenders, AddImageSender and RemoveImageSender are the per-sender
	// remote-image allowlist (016, SPEC §13.3, plan §2.6). The store normalizes
	// nothing; the API normalizes before calling.
	ImageSenders(ctx context.Context, userID int64) ([]string, error)
	AddImageSender(ctx context.Context, userID int64, addr string) error
	RemoveImageSender(ctx context.Context, userID int64, addr string) error
}

// Workers is the account-worker registry the edge drives (013). It is satisfied
// by *worker.Manager.
type Workers interface {
	Touch(userID int64)
	Ensure(ctx context.Context, p worker.StartParams) error
	Submit(
		ctx context.Context, userID int64, j *worker.Job, ensure func(context.Context) error,
	) (worker.JobResult, error)
	// Enqueue records a job on the worker's queue without waiting for its IMAP
	// work, so an async delete can answer once the intent is accepted (velo-e1m).
	Enqueue(ctx context.Context, userID int64, j *worker.Job, ensure func(context.Context) error) error
	// SearchHits returns the rows the mail server matched for a search query as
	// typed, or false when no pass has answered it (029, SPEC §11.2).
	SearchHits(userID int64, query string) ([]int64, bool)
	// SetSMTPCredentials updates a live worker's SMTP login and password so
	// PUT/DELETE /api/smtp_credentials takes effect without a restart (025, SPEC
	// §5.6).
	SetSMTPCredentials(userID int64, username, password string, set bool)
	// SetSMTPUsername updates only a live worker's SMTP login, keeping its
	// password (velo-bf4).
	SetSMTPUsername(userID int64, username string)
	// Stop joins and removes the user's worker so DELETE /api/cache can delete
	// the cache without a writer recreating it (031, SPEC §9.5).
	Stop(ctx context.Context, userID int64) error
}

// SMTPRoaming persists a user's separate SMTP credentials per user, not only per
// session, so other browsers and fresh sign-ins get them (SPEC §5.6). It is
// satisfied by *keystore.Roaming. A nil Deps.Roaming keeps credentials per
// session, as before roaming.
type SMTPRoaming interface {
	// Save stores the login and, when password is non-nil, the password sealed
	// under the key in the user's mailbox, opened with the session's IMAP
	// password. A key store that is unavailable is not an error: the stored
	// credentials are cleared and the session keeps its own.
	Save(ctx context.Context, user store.User, imapPassword, username string, password *string) error
	// SaveUsername changes only the stored login and keeps the stored password.
	SaveUsername(ctx context.Context, userID int64, username string) error
	// Clear removes the stored login, password and key id.
	Clear(ctx context.Context, userID int64) error
}

// authResult is the resolved session carried on the request for handlers that
// need more than the user id (the worker's password hook).
type authResult struct {
	userID int64
	user   store.User
	auth   auth.Authenticated
}

// authCtxKey is the context key carrying the resolved session.
type authCtxKey struct{}

// sessionFrom returns the resolved session placed on the request.
func sessionFrom(ctx context.Context) (authResult, bool) {
	s, ok := ctx.Value(authCtxKey{}).(authResult)

	return s, ok
}

// authenticate resolves the session cookie and, on success, starts/touches the
// user's worker and returns a request carrying the session. It writes the 401
// itself on any failure and reports false. A re-minted remember cookie is set on
// w so the SPA keeps a sliding session (SPEC §5.3).
func (s *server) authenticate(w http.ResponseWriter, r *http.Request) (*http.Request, bool) {
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		s.writeSignedOut(w, r)

		return nil, false
	}

	authed, err := s.deps.Auth.Authenticate(r.Context(), cookie.Value)
	if err != nil {
		// Every cookie failure is the one opaque 401 signed_out (SPEC §14.1).
		s.writeSignedOut(w, r)

		return nil, false
	}

	if authed.NewCookie != nil {
		setSessionCookie(w, *authed.NewCookie)
	}

	// The §16 per-session allowance is checked after the session resolves and
	// before the user row loads, so a refused request starts no worker and reads
	// no cache. It is counted once per request; SSE is one request, not a frame.
	if !s.admitSession(w, r, authed) {
		return nil, false
	}

	user, err := s.deps.Accounts.UserByID(r.Context(), authed.UserID)
	if err != nil {
		s.deps.Logger.Error("api: load user for session", "error", err)
		writeFailure(w, s.deps.Logger, Failure{
			Status: http.StatusInternalServerError, Code: "internal",
			Message: "Something went wrong on Vélo's side.",
		})

		return nil, false
	}

	s.setLogUserHash(r, user)

	params := s.startParams(user, authed)

	// The first-request start §7 promised (011 deferred it here): an idle-stopped
	// or restart-lost worker restarts from the session's sealed password.
	if err := s.deps.Workers.Ensure(r.Context(), params); err != nil && !errors.Is(err, worker.ErrClosed) {
		s.deps.Logger.Error("api: start worker", "error", err)
		writeFailure(w, s.deps.Logger, Failure{
			Status: http.StatusServiceUnavailable, Code: "syncing",
			Message: "Vélo is still getting your mail ready. Please try again in a moment.",
		})

		return nil, false
	}

	s.deps.Workers.Touch(user.ID)

	ctx := context.WithValue(r.Context(), authCtxKey{}, authResult{userID: user.ID, user: user, auth: authed})

	return r.WithContext(ctx), true
}

// startParams maps a stored user plus the resolved session onto the worker's
// StartParams (013). The plaintext password is reached only through the session's
// lazy decode hook and never logged (SPEC §5.2, P2).
func (s *server) startParams(user store.User, authed auth.Authenticated) worker.StartParams {
	return worker.StartParams{
		UserID:  user.ID,
		UserKey: user.Key,
		IMAP: imapc.Config{
			Host:     user.Key.IMAPHost,
			Port:     user.Key.IMAPPort,
			Security: imapc.Security(user.IMAPSecurity),
			Trusted:  user.IMAPTrusted,
		},
		Password:        authed.IMAPPassword,
		SMTP:            s.smtpConfig(user),
		SMTPUsername:    authed.SMTPUsername,
		SMTPPassword:    authed.SMTPPassword,
		SMTPPasswordSet: authed.SMTPPasswordSet,
	}
}

// smtpConfig resolves the submission endpoint for a user: the user's own server
// when the row carries one (a custom server or a restart start of one), otherwise
// the operator's default (025, SPEC §5.6, §12.3). Trust travels with the source,
// so a user-entered server stays behind the network guard (SPEC §6.3).
func (s *server) smtpConfig(user store.User) smtpc.Config {
	if user.SMTPHost != "" {
		return smtpc.Config{
			Host:     user.SMTPHost,
			Port:     user.SMTPPort,
			Security: smtpc.Security(user.SMTPSecurity),
			Trusted:  user.SMTPTrusted,
		}
	}

	return s.deps.DefaultSMTP
}

// writeSignedOut writes the one opaque 401 signed_out envelope.
func (s *server) writeSignedOut(w http.ResponseWriter, r *http.Request) {
	writeFailure(w, s.deps.Logger, Failure{
		Status: http.StatusUnauthorized, Code: "signed_out",
		Message: "You're signed out. Please sign in again.",
	})
}

// setLogUserHash records the resolved user's short key hash on the request log
// holder, so the request line and any post-auth error log name the user without
// revealing who they are (SPEC §16, P4).
func (s *server) setLogUserHash(r *http.Request, user store.User) {
	if fields := requestLogFields(r); fields != nil {
		fields.setUserHash(userHashPrefix(user.Key.Hash().String()))
	}
}

// admitSession enforces the §16 per-session rate limit for one authenticated
// request, writing the 429 envelope on refusal and reporting whether the request
// may proceed. It runs before the user row is read, so a refused request starts
// no worker and touches no cache.
func (s *server) admitSession(w http.ResponseWriter, r *http.Request, authed auth.Authenticated) bool {
	if s.deps.Limiter != nil && !s.deps.Limiter.AdmitSession(authed.SessionHash) {
		writeFailure(w, s.deps.Logger, Failure{
			Status: http.StatusTooManyRequests, Code: "rate_limited",
			Message: "You're sending requests too quickly. Please slow down and try again.",
		})

		return false
	}

	return true
}

// openReadCache opens the user's cache read-only for one request (013, plan
// §2.2). It never writes; a missing or not-yet-synced cache is a 503 syncing.
func (s *server) openReadCache(ctx context.Context, user store.User) (*store.Cache, bool, error) {
	c, err := store.OpenCacheRead(ctx, s.deps.Accounts.Paths(), user.Key.Hash(), s.deps.Logger)
	if errors.Is(err, store.ErrCacheMissing) {
		return nil, false, nil
	}

	if err != nil {
		return nil, false, err
	}

	return c, true, nil
}

// apiLogger returns the deps logger, defaulting to a discard logger.
func (s *server) apiLogger() *slog.Logger {
	if s.deps.Logger == nil {
		return slog.New(slog.DiscardHandler)
	}

	return s.deps.Logger
}
