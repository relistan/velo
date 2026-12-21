// Package signin orchestrates a sign-in (SPEC.md §5.1): it resolves the IMAP and
// SMTP endpoints, applies the brute-force limits (§5.4), dials the IMAP server
// through the network guard via internal/imapc, authenticates, enforces the
// required capabilities (§6.4), upserts the user and starts a vault-backed
// session (§5.2). A user's stored separate SMTP credentials roam to the new
// session through a best-effort read of the mailbox-held vault key (§5.6).
//
// It is orchestration only: it imports no net, net/http or config (depguard),
// reads no wall-clock time (the Clock is injected) and never logs a credential.
// The HTTP envelope and status mapping live at the API edge (internal/api); the
// user-facing message for every failure is chosen there from the sentinels this
// package returns (TESTING.md §8.2, P2).
package signin

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"net/netip"
	"strconv"
	"strings"
	"sync"
	"time"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/keystore"
	"velo/internal/store"
	"velo/internal/vault"
)

// Sentinels. Every user-facing failure is one of these (or a netguard/imapc
// sentinel passed through unchanged), so internal/api owns exactly one
// classification table (Classify).
var (
	// ErrWrongCredentials is returned for a server auth refusal and for a
	// tripped failure limit, so the two are indistinguishable to a caller.
	ErrWrongCredentials = errors.New("signin: wrong credentials")
	// ErrRateLimited reports an exhausted IP request window (HTTP 429).
	ErrRateLimited = errors.New("signin: rate limited")
	// ErrCustomServersDisabled reports a supplied endpoint when the operator
	// does not allow custom servers (SPEC.md §6.3).
	ErrCustomServersDisabled = errors.New("signin: custom servers disabled")
	// ErrInvalidRequest reports a malformed request (missing fields, an unknown
	// security mode).
	ErrInvalidRequest = errors.New("signin: invalid request")
	// ErrTimeout reports that the connect+secure+login attempt exceeded the
	// budget (SPEC.md §5.1.3). It classifies with the unreachable family.
	ErrTimeout = errors.New("signin: sign-in timed out")
)

// Endpoint is one mail server to connect to. It maps a request's servers block
// or the operator's configured default.
type Endpoint struct {
	Host     string
	Port     int
	Security imapc.Security
}

// Migration is one [[user_migration]] entry (SPEC.md §9.1): an operator has moved
// mail from FromHost:FromPort to ToHost:ToPort, and the signing-in user has the
// same username on both. When a sign-in resolves to the To endpoint, the old
// identity's settings and cache are adopted onto it.
type Migration struct {
	FromHost string
	FromPort int
	ToHost   string
	ToPort   int
}

// Config is the sign-in service's policy, all plain values. The operator's
// default endpoints are dialed Trusted (they skip the network guard, SPEC.md
// §6.3); a user-supplied endpoint is always untrusted.
type Config struct {
	// IMAP and SMTP are the operator's default endpoints.
	IMAP Endpoint
	SMTP Endpoint
	// AllowCustomServers permits a request to name its own endpoints.
	AllowCustomServers bool
	// Migrations adopt identities from decommissioned mail servers (§9.1).
	Migrations []Migration
	// Timeout is the connect+secure+login budget (15 s in production).
	Timeout time.Duration
	// Logger receives the warnings a sign-in swallows rather than fails on. Nil
	// discards them.
	Logger *slog.Logger
}

// Request is one sign-in attempt. ClientIP is the resolved client address for
// the §5.4 request window. SMTPUsername and SMTPPassword are the optional
// separate sending login and password. They apply to this session only and are
// never stored; "" and nil mean the user's stored value if there is one, else the
// IMAP username and password (§5.6). IMAP/SMTP name user endpoints and are
// honoured only when custom servers are allowed.
type Request struct {
	Username     string
	Password     string
	Remember     bool
	SMTPUsername string
	SMTPPassword *string
	IMAP         *Endpoint
	SMTP         *Endpoint
	ClientIP     netip.Addr
}

// Result is a successful sign-in: the stored user and the cookie to set.
type Result struct {
	User   store.User
	Cookie auth.Cookie
}

// SignInEvent is handed to OnSignIn after a successful sign-in. It carries the
// resolved endpoints, capabilities and the decrypted IMAP password so 007/011
// can start the account worker (SPEC.md §5.6). The resolved SMTP endpoint is
// also persisted to the user row by SignIn, so a restart start reproduces it.
//
// IMAPPassword is the one plaintext credential that crosses this boundary. It
// is never logged, stored or rendered: String redacts it, so a %v of the event
// (or a slice of events) cannot leak it (TESTING §8.2, P2).
type SignInEvent struct {
	UserID       int64
	Username     string
	IMAP         Endpoint
	SMTP         Endpoint
	Capabilities imapc.Capabilities
	// IMAPPassword is the plaintext IMAP password, held in memory only for the
	// account worker. Never render it.
	IMAPPassword string
	// IMAPTrusted mirrors the dial rule: the operator's default endpoint is
	// trusted (it skips the network guard, SPEC §6.3); a user-supplied endpoint
	// is not. The worker's pool reuses it for reconnects.
	IMAPTrusted bool
	// SMTPTrusted mirrors IMAPTrusted for the submission dial: the operator's
	// default SMTP endpoint is trusted; a user-supplied one is not (§6.3).
	SMTPTrusted bool
	// SMTPUsername is the separate sending login this sign-in resolved (the
	// request's, else the user's stored one), or "" for same-as-IMAP (SPEC §5.6).
	// It is not a secret, so String renders it.
	SMTPUsername string
	// SMTPPassword is the separate sending password this sign-in resolved (the
	// request's, else the one opened from the user's stored blob), or "" for
	// same-as-IMAP (SPEC §5.6). It is held in memory only, so a worker
	// started by the sign-in hook authenticates its first send with it rather
	// than with the IMAP password; String redacts it (TESTING §8.2, P2).
	SMTPPassword string
	// SMTPPasswordSet reports whether the sign-in supplied a separate password,
	// so the worker knows to prefer it over the IMAP one (§5.6). An empty
	// password therefore means "same as IMAP" only when this is false.
	SMTPPasswordSet bool
}

// String renders the event with the password redacted, so a %v of the event
// (or of a slice of events) in a test or log cannot leak the credential
// (TESTING §8.2, P2).
func (e SignInEvent) String() string {
	return "signin.SignInEvent{" +
		"UserID:" + strconv.FormatInt(e.UserID, 10) +
		",Username:" + e.Username +
		",IMAP:" + e.IMAP.Host +
		",SMTP:" + e.SMTP.Host +
		",SMTPUsername:" + e.SMTPUsername +
		",IMAPPassword:<redacted>" +
		",SMTPPassword:<redacted>" +
		"}"
}

// Store is the slice of *store.Velo a sign-in writes: the atomic user upsert
// (recording the resolved connection mode, 013) and the §9.1 identity
// migration.
type Store interface {
	UpsertUserConnection(
		ctx context.Context, key store.UserKey, now time.Time, security string, trusted bool,
	) (store.User, error)
	MigrateUser(ctx context.Context, from, to store.UserKey) error
	// SetUserSMTP persists the resolved submission endpoint on the user row, so
	// a restart start reproduces the dial (§5.6, §12.3).
	SetUserSMTP(ctx context.Context, userID int64, host string, port int, security string, trusted bool) error
}

// KeyFetcher reads the user's vault key from the mailbox behind an authenticated
// session (SPEC §5.6). *keystore.Store satisfies it. It never creates the key: a
// sign-in only opens what an earlier Settings save sealed.
type KeyFetcher interface {
	Fetch(ctx context.Context, sess imapc.Session) (vault.Key, error)
}

// Clock is the slice of time the service needs: the current instant and a timer
// channel, so the 15 s budget uses no wall-clock timer (TESTING.md §4.5).
// clockwork.Clock satisfies it.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Service signs users in.
type Service struct {
	store   Store
	mgr     *auth.Manager
	limit   *auth.Limiter
	factory imapc.Factory
	clock   Clock
	cfg     Config
	log     *slog.Logger

	// OnSignIn, when set, receives each successful sign-in (see SignInEvent).
	OnSignIn func(ctx context.Context, ev SignInEvent)

	// Keys, when set, lets a sign-in carry the user's stored separate SMTP
	// password to the new session (SPEC §5.6). Nil leaves credentials per session
	// only, as before roaming.
	Keys KeyFetcher
}

// New builds a sign-in service.
func New(
	st Store,
	mgr *auth.Manager,
	limit *auth.Limiter,
	factory imapc.Factory,
	clock Clock,
	cfg Config,
) *Service {
	logger := cfg.Logger
	if logger == nil {
		logger = slog.New(slog.DiscardHandler)
	}

	return &Service{store: st, mgr: mgr, limit: limit, factory: factory, clock: clock, cfg: cfg, log: logger}
}

// SignIn runs one sign-in attempt end to end.
func (s *Service) SignIn(ctx context.Context, req Request) (Result, error) {
	if req.Username == "" || req.Password == "" {
		return Result{}, ErrInvalidRequest
	}

	// Validate the separate SMTP login before any dial, so a malformed one costs
	// nothing and never reaches a server (SPEC §5.6).
	smtpUsername, err := auth.NormalizeSMTPUsername(req.SMTPUsername, req.Username)
	if err != nil {
		return Result{}, err
	}

	imapEp, err := s.resolve(req.IMAP, s.cfg.IMAP)
	if err != nil {
		return Result{}, err
	}

	smtpEp, err := s.resolve(req.SMTP, s.cfg.SMTP)
	if err != nil {
		return Result{}, err
	}

	ip := req.ClientIP.Unmap()
	account := accountKey(imapEp, req.Username)

	// Admit counts the request window and may refuse before any dial (§5.4).
	switch s.limit.Admit(account, ip) {
	case auth.Refuse:
		return Result{}, ErrWrongCredentials
	case auth.RateLimited:
		return Result{}, ErrRateLimited
	case auth.Allow:
	}

	caps, conn, err := s.authenticate(ctx, imapEp, req)
	if err != nil {
		// Only a credential refusal is charged as an account/IP failure; a down
		// server or a capability gap must not lock an account (plan §3).
		if errors.Is(err, ErrWrongCredentials) {
			s.limit.Failed(account, ip)
		}

		return Result{}, err
	}

	// The authenticated connection stays open for the best-effort vault key read
	// below, and is closed on every path out (connections belong to the worker).
	defer func() { _ = conn.Close() }()

	now := s.clock.Now()

	toKey := store.UserKey{
		IMAPHost: imapEp.Host,
		IMAPPort: imapEp.Port,
		Username: req.Username,
	}

	user, err := s.store.UpsertUserConnection(ctx, toKey, now, string(imapEp.Security), req.IMAP == nil)
	if err != nil {
		return Result{}, fmt.Errorf("signin: upsert user: %w", err)
	}

	// Record the resolved evidence for the submission dial so a restart start
	// reproduces it (§5.6, §12.3). Best-effort: a failure here does not fail the
	// sign-in, because the worker falls back to the operator default until the
	// next sign-in retries. The endpoint recorded is the *resolved* one; a user
	// endpoint records its own host, and a default sign-in records empty so a
	// later operator-default change still reaches it.
	var smtpHost string
	smtpTrusted := true

	if req.SMTP != nil {
		smtpHost = smtpEp.Host
		smtpTrusted = false
	}

	if err := s.store.SetUserSMTP(
		ctx, user.ID, smtpHost, smtpEp.Port, string(smtpEp.Security), smtpTrusted,
	); err != nil {
		// Not fatal, but a later restart start would send through the operator's
		// default endpoint instead of this user's own, so the cause of that send
		// failure must be findable (velo-5dw).
		s.log.Warn("signin: record smtp endpoint failed", "user_hash", string(user.Key.Hash())[:12], "error", err)
	}

	// Adopt any configured old identity onto this endpoint before the session
	// starts (SPEC.md §9.1). Best-effort: a failure is idempotent-safe (the
	// adoption retries on the next sign-in) and must not fail a valid sign-in.
	s.migrate(ctx, imapEp, req.Username, toKey)

	smtpUsername, smtpPassword := s.resolveSMTP(ctx, conn, user, req, smtpUsername)

	cookie, err := s.mgr.Start(ctx, auth.StartParams{
		UserID:       user.ID,
		Remember:     req.Remember,
		IMAPPassword: req.Password,
		SMTPUsername: smtpUsername,
		SMTPPassword: smtpPassword,
	})
	if err != nil {
		return Result{}, fmt.Errorf("signin: start session: %w", err)
	}

	s.limit.Succeeded(account, ip)

	if s.OnSignIn != nil {
		smtpPlain, smtpSet := smtpPasswordOf(smtpPassword)

		s.OnSignIn(ctx, SignInEvent{
			UserID:          user.ID,
			Username:        req.Username,
			IMAP:            imapEp,
			SMTP:            smtpEp,
			Capabilities:    caps,
			IMAPPassword:    req.Password,
			IMAPTrusted:     req.IMAP == nil,
			SMTPTrusted:     req.SMTP == nil,
			SMTPUsername:    smtpUsername,
			SMTPPassword:    smtpPlain,
			SMTPPasswordSet: smtpSet,
		})
	}

	return Result{User: user, Cookie: cookie}, nil
}

// smtpPasswordOf splits a request's optional separate sending password into the
// plaintext the sign-in-started worker needs and the flag that says it is set
// (SPEC §5.6). A nil (or empty) request field means "same as IMAP", so the
// event carries no secret and the worker falls back to the IMAP password.
func smtpPasswordOf(p *string) (string, bool) {
	if p == nil || *p == "" {
		return "", false
	}

	return *p, true
}

// resolveSMTP picks the separate SMTP login and password for the new session
// (SPEC §5.6). In order: an explicit value in the sign-in request, which is
// session-only and never persisted; then the user's stored value; then none
// (sends with the IMAP credentials). The login and password resolve
// independently, so a stored login with no stored password keeps sending with the
// IMAP password.
//
// The stored password is sealed under a key held in the user's mailbox, which is
// read over conn, the connection that just authenticated. That read is
// best-effort and bounded: any failure (no key, a refused command, a timeout, a
// blob that will not open) logs a warning with the user hash and failing stage,
// never the key or a password, and falls back to no stored password. It never
// fails or delays the sign-in beyond the key store's own budget.
func (s *Service) resolveSMTP(
	ctx context.Context, conn imapc.Conn, user store.User, req Request, requested string,
) (string, *string) {
	username := requested
	if strings.TrimSpace(req.SMTPUsername) == "" {
		username = user.SMTPUsername
	}

	password := req.SMTPPassword
	if _, explicit := smtpPasswordOf(password); explicit || len(user.SMTPBlob) == 0 || s.Keys == nil {
		return username, password
	}

	if stored, ok := s.storedSMTPPassword(ctx, conn, user); ok {
		password = &stored
	}

	return username, password
}

// storedSMTPPassword opens the user's stored separate SMTP password with the
// mailbox-held key. It reports false, after logging, whenever it cannot.
func (s *Service) storedSMTPPassword(ctx context.Context, conn imapc.Conn, user store.User) (string, bool) {
	sess, ok := conn.(imapc.Session)
	if !ok {
		return "", false
	}

	hash := string(user.Key.Hash())[:12]

	key, err := s.Keys.Fetch(ctx, sess)
	if err != nil {
		stage := string(keystore.StageOf(err))
		if errors.Is(err, keystore.ErrNoKey) {
			stage = "missing"
		}

		s.log.Warn("signin: vault key unavailable", "user_hash", hash, "stage", stage)

		return "", false
	}

	plain, err := vault.OpenWithKey(key, user.SMTPBlob, vault.PurposeUserSMTP, user.ID, user.SMTPKeyID)
	if err != nil {
		// The key was replaced or the blob is from an old key: treat it as no
		// stored password. The user enters it once in Settings, which seals it
		// under the current key.
		s.log.Warn("signin: stored smtp password did not open", "user_hash", hash)

		return "", false
	}

	return string(plain), true
}

// migrate runs any configured [[user_migration]] whose To endpoint equals the
// resolved endpoint, carrying the old identity onto toKey (SPEC.md §9.1). The
// adoption is idempotent and retried on the next sign-in, so a failure is
// logged by the store and does not fail a valid sign-in.
func (s *Service) migrate(ctx context.Context, ep Endpoint, username string, toKey store.UserKey) {
	for _, m := range s.cfg.Migrations {
		if m.ToHost != ep.Host || m.ToPort != ep.Port {
			continue
		}

		fromKey := store.UserKey{IMAPHost: m.FromHost, IMAPPort: m.FromPort, Username: username}
		_ = s.store.MigrateUser(ctx, fromKey, toKey)
	}
}

// authenticate dials, secures and logs in to the IMAP server inside the timeout
// budget and applies the capability gate. It returns the advertised capabilities
// and the open authenticated connection on success, which the caller must close;
// every failure closes it here.
func (s *Service) authenticate(
	ctx context.Context, ep Endpoint, req Request,
) (imapc.Capabilities, imapc.Conn, error) {
	dialCfg := imapc.Config{
		Host:     ep.Host,
		Port:     ep.Port,
		Security: ep.Security,
		Trusted:  req.IMAP == nil, // operator default is trusted; user endpoint is not
	}

	// A connSlot lets the timeout branch close whatever connection the attempt
	// goroutine holds, which unblocks a blocked Login (close, not cancellation,
	// is the guarantee, per the plan).
	slot := &connSlot{}

	type outcome struct {
		caps imapc.Capabilities
		conn imapc.Conn
		err  error
	}

	done := make(chan outcome, 1)

	go func() {
		c, err := s.factory.Dial(ctx, dialCfg)
		if err != nil {
			done <- outcome{err: err}

			return
		}

		if !slot.adopt(c) {
			// The timeout fired before the dial finished; do not leak the conn.
			done <- outcome{err: ErrTimeout}

			return
		}

		if err := c.Login(ctx, req.Username, req.Password); err != nil {
			_ = c.Close()

			// A server auth refusal is Velo's opaque wrong-credentials
			// sentinel; every other error (transport, TLS, STARTTLS) passes
			// through unchanged so internal/api can classify it specifically.
			if errors.Is(err, imapc.ErrAuthFailed) {
				done <- outcome{err: ErrWrongCredentials}

				return
			}

			done <- outcome{err: err}

			return
		}

		done <- outcome{caps: c.Capabilities(), conn: c}
	}()

	expiry := s.clock.After(s.cfg.Timeout)

	select {
	case out := <-done:
		if out.err != nil {
			return imapc.Capabilities{}, nil, out.err
		}

		if err := imapc.CheckRequired(out.caps); err != nil {
			_ = out.conn.Close()

			return imapc.Capabilities{}, nil, err
		}

		return out.caps, out.conn, nil
	case <-expiry:
		slot.close()
		<-done // let the attempt goroutine finish (goleak-clean)

		return imapc.Capabilities{}, nil, ErrTimeout
	case <-ctx.Done():
		slot.close()
		<-done

		return imapc.Capabilities{}, nil, ctx.Err()
	}
}

// resolve picks a request endpoint when supplied (and allowed) or the operator's
// default. A supplied endpoint is validated; a nil one uses the default.
//
// A request may only name a secure endpoint (tls or starttls). Plaintext
// (security="none") is a dev-only, config-gated mode (SPEC.md §4): accepting it
// from a request would let a user send a password in the clear, so it is
// refused here even when custom servers are allowed (INTENT P2). The operator's
// default is left untouched, so the config-gated dev path still works.
func (s *Service) resolve(reqEp *Endpoint, def Endpoint) (Endpoint, error) {
	if reqEp == nil {
		return def, nil
	}

	if !s.cfg.AllowCustomServers {
		return Endpoint{}, ErrCustomServersDisabled
	}

	if reqEp.Host == "" || reqEp.Port <= 0 || !reqEp.Security.Valid() ||
		reqEp.Security == imapc.SecurityNone {
		return Endpoint{}, ErrInvalidRequest
	}

	return *reqEp, nil
}

// accountKey is the §5.4 "username + server" identity, "host:port|username".
// The limiter hashes it, so no username or host is kept in memory.
func accountKey(ep Endpoint, username string) string {
	return ep.Host + ":" + strconv.Itoa(ep.Port) + "|" + username
}

// connSlot guards the attempt goroutine's connection so the timeout branch can
// close it. adopt returns false when close already ran (the dial lost the race
// with the timeout); close is idempotent.
type connSlot struct {
	mu     sync.Mutex
	conn   imapc.Conn
	closed bool
}

// adopt stores c and reports whether it may be used. If the slot was already
// closed, it closes c and returns false.
func (s *connSlot) adopt(c imapc.Conn) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()

		_ = c.Close()

		return false
	}

	s.conn = c

	s.mu.Unlock()

	return true
}

// close closes any adopted connection and marks the slot closed, so a dial that
// finishes later is closed on adopt.
func (s *connSlot) close() {
	s.mu.Lock()
	s.closed = true
	c := s.conn
	s.conn = nil
	s.mu.Unlock()

	if c != nil {
		_ = c.Close()
	}
}
