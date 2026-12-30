package main

import (
	"context"
	"crypto/x509"
	"fmt"
	"log/slog"
	"net"
	"net/netip"
	"strconv"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/api"
	"velo/internal/auth"
	"velo/internal/config"
	"velo/internal/discover"
	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/imgfetch"
	"velo/internal/imgproxy"
	"velo/internal/keystore"
	"velo/internal/netguard"
	"velo/internal/random"
	"velo/internal/signin"
	"velo/internal/smtpc"
	"velo/internal/store"
	"velo/internal/worker"
	"velo/web"
)

// signInTimeout is the connect+secure+login budget (SPEC §5.1.3).
const signInTimeout = 15 * time.Second

// app holds the wired services plus the clock the sweep reads.
type app struct {
	cfg        *config.Config
	store      *store.Velo
	clock      clockwork.Clock
	limiter    *auth.Limiter
	auth       *auth.Manager
	signIn     *signin.Service
	roaming    *keystore.Roaming
	disc       *discover.Service
	workers    *worker.Manager
	imageProxy *imgproxy.Signer
	imgFetch   api.ImageFetch
	trusted    []netip.Prefix
	// events is the in-memory event hub shared by the worker (publisher) and the
	// API (SSE subscribers), built once here (020, plan §2).
	events *events.Hub
}

// mailResolver does every lookup of a mail server's name: the guard's address
// lookups and SRV discovery.
type mailResolver interface {
	netguard.Resolver
	discover.Resolver
}

// newApp builds every service dependency from the loaded config. All
// environment/clock/random/system-resolver reads happen in cmd/velo
// (TESTING.md §4.5). The resolver for mail-server dialing is a parameter so that
// no test looks a mail server up for real.
func newApp(cfg *config.Config, st *store.Velo, clock clockwork.Clock, resolver mailResolver) (*app, error) {
	trusted, err := auth.ParseTrustedProxies(cfg.HTTP.TrustedProxies)
	if err != nil {
		return nil, err
	}

	// The mail-server trust pool: system roots plus the operator's extra CA
	// bundle (SPEC §6.2). This is cmd/velo's one system-pool read.
	base, err := x509.SystemCertPool()
	if err != nil {
		return nil, fmt.Errorf("load system roots: %w", err)
	}

	pool, err := netguard.NewTrust(base, cfg.TLSTrust.CAFile)
	if err != nil {
		return nil, err
	}

	conn := netguard.New(netguard.Config{
		Resolver: resolver,
		Dialer:   netguard.DefaultDialer(),
		RootCAs:  pool,
		Policy: netguard.Policy{
			AllowedHosts:         cfg.CustomServers.AllowedHosts,
			AllowedPorts:         cfg.CustomServers.AllowedPorts,
			AllowPrivateNetworks: cfg.CustomServers.AllowPrivateNetworks,
		},
	})

	factory := imapc.NewFactory(conn)

	// One hub keyed strictly by session user id; the worker publishes and the
	// /api/events stream subscribes (020, plan §2).
	hub := events.New()

	smtpDialer := smtpc.NewDialer(conn)

	workers := worker.New(worker.Config{
		Paths:              st.Paths(),
		Roles:              st,
		Opener:             factory,
		Clock:              clock,
		Logger:             slog.Default(),
		AttachmentMaxBytes: int64(cfg.Limits.AttachmentMB) << 20,
		DraftAutosaveBytes: int64(cfg.Limits.DraftAutosaveMB) << 20,
		BodyDays:           cfg.Limits.BodyDays,
		BodyDiskBytes:      int64(cfg.Limits.BodyDiskMB) << 20,
		Publisher:          hub,
		Rand:               random.Reader(),
		SMTPDialer:         smtpDialer,
		SMTPAuth:           cfg.SMTP.Auth,
		SMTPSavesSent:      string(cfg.SMTP.SavesSent),
		OnAuthFailure: func(ctx context.Context, userID int64) {
			// SPEC §5.5: a refused password ends every session for the user. The
			// worker stops; cookie auth then fails naturally on the next request.
			// The SPA learns to collapse to sign-in from the signed_out hint
			// (§14.3), published before the sessions are gone.
			hub.Publish(userID, events.Event{
				Name: events.NameSignedOut,
				Data: events.SignedOut{Reason: "credentials"},
			})

			if err := st.DeleteAllSessions(ctx, userID); err != nil {
				slog.Default().Warn("worker: end sessions", "error", err)
			}
		},
	})

	limiter := auth.NewLimiter(clock, auth.DefaultLimits())

	manager := auth.NewManager(st, clock, random.Reader(), auth.Config{
		SessionDays:      cfg.Limits.SessionDays,
		SessionIdleHours: cfg.Limits.SessionIdleHours,
		SecureCookie:     cfg.CookiesSecure(),
	})

	signIn := signin.New(st, manager, limiter, factory, clock, signin.Config{
		IMAP: signin.Endpoint{
			Host:     cfg.IMAP.Host,
			Port:     cfg.IMAP.Port,
			Security: imapc.Security(cfg.IMAP.Security),
		},
		SMTP: signin.Endpoint{
			Host:     cfg.SMTP.Host,
			Port:     cfg.SMTP.Port,
			Security: imapc.Security(cfg.SMTP.Security),
		},
		AllowCustomServers: cfg.CustomServers.Allow,
		Migrations:         signinMigrations(cfg.UserMigration),
		Timeout:            signInTimeout,
		Logger:             slog.Default(),
	})

	// A user's separate SMTP password is sealed under a key held in their own
	// mailbox (SPEC §5.6). The key store reads it at sign-in and the roaming writer
	// creates and uses it from Settings; both share the sign-in budget so a stuck
	// mailbox cannot hold a request open.
	keys := keystore.New(random.Reader(), clock, keystore.Config{Timeout: signInTimeout})
	signIn.Keys = keys
	roaming := keystore.NewRoaming(st, keys, factory, random.Reader(), slog.Default())

	// The image-proxy secret signs the /api/img URLs a rendered body frame mints
	// (016, SPEC §13.3). cmd/velo ensures it on first start (main.go); an absent
	// secret yields a signer that declines every URL rather than a weak one.
	imgProxy := newImageProxySigner(context.Background(), st)

	// The fetcher enforces the guard's address rules, the clock-driven 10 s
	// deadline, the configured redirect budget and the 10 MiB cap for /api/img (017).
	imgFetch := imgfetch.WithRedirectHops(conn, clock, cfg.Limits.ImageRedirectHops).Fetch

	// Sign-in is the only authenticated moment today, so it is the worker's
	// start hook (SPEC §7; 013 adds first-request start). The plaintext password
	// reaches the worker only through the event (SPEC §5.2).
	signIn.OnSignIn = func(ctx context.Context, ev signin.SignInEvent) {
		if err := workers.Ensure(ctx, startParams(ev)); err != nil {
			slog.Default().Warn("worker: start", "error", err)
		}
	}

	return &app{
		cfg:        cfg,
		store:      st,
		clock:      clock,
		limiter:    limiter,
		auth:       manager,
		signIn:     signIn,
		roaming:    roaming,
		disc:       discover.New(resolver),
		workers:    workers,
		imageProxy: imgProxy,
		imgFetch:   imgFetch,
		trusted:    trusted,
		events:     hub,
	}, nil
}

// defaultSMTP is the operator's submission endpoint as the api edge sees it
// (025, SPEC §5.6, §12.3): resolved from config here, so the API never reads
// config and a user row without its own endpoint uses this.
func (a *app) defaultSMTP() smtpc.Config {
	return smtpc.Config{
		Host:     a.cfg.SMTP.Host,
		Port:     a.cfg.SMTP.Port,
		Security: smtpc.Security(a.cfg.SMTP.Security),
		Trusted:  true,
	}
}

// flushSends submits pending sends before exit (SPEC §12.3, §17). It runs before
// the deferred workers.Close in main.go; Close drains anything a slow server
// leaves. A nil manager is a no-op so a test app without workers is safe.
func (a *app) flushSends(ctx context.Context) {
	if a.workers != nil {
		a.workers.FlushSends(ctx)
	}
}

// newImageProxySigner loads the persisted image_proxy secret into a signer. The
// secret is ensured by serve() on first start; a read failure here logs and
// leaves a nil signer (every remote image hidden) rather than failing startup.
func newImageProxySigner(ctx context.Context, st *store.Velo) *imgproxy.Signer {
	secret, err := st.EnsureSecret(ctx, secretName, secretLen, random.Reader())
	if err != nil {
		slog.Default().Warn("image proxy secret unavailable", "error", err)

		return nil
	}

	return imgproxy.NewSigner(secret)
}

// startParams maps a successful sign-in event onto the worker's StartParams
// (SPEC §5.2, §7). It is a pure function so the trust flag — which keeps a
// user-supplied server behind the network guard (§6.3) — is unit-tested at the
// seam rather than only through the closed-over hook. The plaintext password
// reaches the worker only through the lazily-called Password func and is never
// logged or stored.
func startParams(ev signin.SignInEvent) worker.StartParams {
	return worker.StartParams{
		UserID: ev.UserID,
		UserKey: store.UserKey{
			IMAPHost: ev.IMAP.Host,
			IMAPPort: ev.IMAP.Port,
			Username: ev.Username,
		},
		IMAP:         imapc.Config{Host: ev.IMAP.Host, Port: ev.IMAP.Port, Security: ev.IMAP.Security, Trusted: ev.IMAPTrusted},
		Capabilities: ev.Capabilities,
		Password:     func() (string, error) { return ev.IMAPPassword, nil },
		SMTP: smtpc.Config{
			Host:     ev.SMTP.Host,
			Port:     ev.SMTP.Port,
			Security: smtpc.Security(ev.SMTP.Security),
			Trusted:  ev.SMTPTrusted,
		},
		// A separate sending login and password supplied at sign-in reach the
		// worker here, so its first send authenticates with them instead of the
		// IMAP ones (SPEC §5.6). The plaintext travels only through the deferred hook.
		SMTPUsername:    ev.SMTPUsername,
		SMTPPassword:    smtpPasswordFunc(ev),
		SMTPPasswordSet: ev.SMTPPasswordSet,
	}
}

// smtpPasswordFunc returns the event's separate SMTP password hook, or nil when
// the sign-in supplied none (same-as-IMAP). The plaintext is captured by value so
// the event itself is never retained by the worker (SPEC §5.6, P2).
func smtpPasswordFunc(ev signin.SignInEvent) func() (string, error) {
	if !ev.SMTPPasswordSet {
		return nil
	}

	pass := ev.SMTPPassword

	return func() (string, error) { return pass, nil }
}

// signinMigrations maps the operator's [[user_migration]] host:port pairs onto
// signin migrations (SPEC §9.1). Config validation already guarantees the shape,
// so a pair that still fails to parse is skipped rather than failing startup.
func signinMigrations(in []config.UserMigration) []signin.Migration {
	out := make([]signin.Migration, 0, len(in))

	for _, m := range in {
		fromHost, fromPort, err := splitHostPort(m.From)
		if err != nil {
			continue
		}

		toHost, toPort, err := splitHostPort(m.To)
		if err != nil {
			continue
		}

		out = append(out, signin.Migration{
			FromHost: fromHost, FromPort: fromPort, ToHost: toHost, ToPort: toPort,
		})
	}

	return out
}

// splitHostPort splits a validated "host:port" pair (host, port).
func splitHostPort(addr string) (string, int, error) {
	host, portStr, err := net.SplitHostPort(addr)
	if err != nil {
		return "", 0, err
	}

	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, err
	}

	return host, port, nil
}

// edgePolicy is the pure config→edge mapping: the Origin header compared
// against requests' Origin (§5.3), whether HSTS applies (§16), and the SPA's
// pre-auth custom-servers flag (plan §2.4). It is a function, not methods on the
// live wiring, so it is unit-tested without sockets or a store.
func edgePolicy(cfg *config.Config) (origin string, secure, allowCustomServers bool) {
	return cfg.PublicURL, cfg.CookiesSecure(), cfg.CustomServers.Allow
}

// edgeDeps assembles the api.Deps the HTTP edge needs (plan §2.1).
func (a *app) edgeDeps(clock api.Clock, logger *slog.Logger) api.Deps {
	origin, secure, allowCustom := edgePolicy(a.cfg)

	// A nil roaming writer must stay a nil interface, not a typed nil, so the API
	// keeps credentials per session when a test app has none.
	var roaming api.SMTPRoaming
	if a.roaming != nil {
		roaming = a.roaming
	}

	return api.Deps{
		SignIn:             api.NewSignInHandler(a.signIn, a.trusted, logger),
		Discover:           api.NewDiscoverHandler(a.disc, a.limiter, a.trusted, logger),
		Auth:               a.auth,
		Accounts:           a.store,
		Workers:            a.workers,
		Roaming:            roaming,
		Origin:             origin,
		Secure:             secure,
		Assets:             web.FS(),
		Clock:              clock,
		Logger:             logger,
		AllowCustomServers: allowCustom,
		ImageProxy:         a.imageProxy,
		ImageFetch:         a.imgFetch,
		Events:             a.events,
		UploadMaxBytes:     int64(a.cfg.Limits.AttachmentMB) << 20,
		BodyDiskBytes:      int64(a.cfg.Limits.BodyDiskMB) << 20,
		Rand:               random.Reader(),
		DefaultSMTP:        a.defaultSMTP(),
		Limiter:            a.limiter,
	}
}

// stopStreams closes the event hub so every in-flight SSE writer returns before
// srv.Shutdown drains (020, plan §3). It is called before Shutdown in main.go;
// a nil hub is a no-op so a test app without events is safe.
func (a *app) stopStreams(context.Context) {
	if a.events != nil {
		a.events.Close()
	}
}

// startSweep runs the limiter sweep and the 24-hour upload sweep on a clockwork
// ticker until ctx is done, and returns a channel closed when the goroutine has
// joined (plan §2.5; 024 reuses the ticker for uploads, keeping the clock here).
func (a *app) startSweep(ctx context.Context) <-chan struct{} {
	done := make(chan struct{})

	ticker := a.clock.NewTicker(sweepInterval)

	go func() {
		defer close(done)
		defer ticker.Stop()

		for {
			select {
			case <-ctx.Done():
				return
			case <-ticker.Chan():
				now := a.clock.Now()
				a.limiter.Sweep(now)

				// Uploads not used by any draft are deleted after 24 hours
				// (SPEC §12.1); a save touches the uploads it embeds, so an
				// active draft keeps its files.
				if removed, err := store.SweepUploads(ctx, a.store.Paths(), now, uploadMaxAge); err != nil {
					slog.Default().Warn("store: sweep uploads", "error", err)
				} else if removed > 0 {
					slog.Default().Info("store: uploads swept", "removed", removed)
				}
			}
		}
	}()

	return done
}
