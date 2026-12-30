// Command velo is Velo's single binary (SPEC.md §17, §20): it loads and
// validates the configuration, logs it once with secrets masked, opens the
// store, builds the HTTP edge and serves it until SIGINT or SIGTERM, then
// drains and exits 0.
//
// Everything below main takes its dependencies as parameters or reads them once
// here: the environment is captured into a map, the clock and the random source
// are constructed here, and no package below this one reads the environment,
// the clock or the system resolver directly (TESTING.md §4.5).
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"net"
	"net/http"
	"os"
	"os/signal"
	"strings"
	"syscall"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/api"
	"velo/internal/config"
	"velo/internal/random"
	"velo/internal/store"
)

// version is the value -version prints. It is a constant-like global the
// gochecknoglobals allow-list permits by name.
const version = "dev"

// secretName and secretLen name the image-proxy URL-signing secret created on
// first start (SPEC §17, plan §2.5). They live here so 016/017 cannot drift.
const (
	secretName = "image_proxy"
	secretLen  = 32
)

// drainTimeout bounds a graceful shutdown (SPEC §17: exit within 30 s).
const drainTimeout = 30 * time.Second

// sweepInterval is how often idle limiter entries and orphaned draft uploads are
// swept (SPEC §5.4, §12.1).
const sweepInterval = 5 * time.Minute

// uploadMaxAge is how long an upload no draft uses survives (SPEC §12.1: 24
// hours). It is swept on the same ticker as the limiter; a save touches the
// uploads it embeds, so an active draft keeps its files.
const uploadMaxAge = 24 * time.Hour

func main() {
	if err := run(os.Args[1:], os.Stdout, os.Stderr); err != nil {
		fmt.Fprintln(os.Stderr, "velo: "+err.Error())
		os.Exit(1)
	}
}

// run is main's body, returning an error so its exit code is testable.
func run(args []string, stdout, stderr io.Writer) error {
	flags := flag.NewFlagSet("velo", flag.ContinueOnError)
	flags.SetOutput(stderr)

	configPath := flags.String("config", "./velo.toml", "path to the TOML configuration file")
	showVersion := flags.Bool("version", false, "print the version and exit")

	if err := flags.Parse(args); err != nil {
		return err
	}

	if *showVersion {
		if _, err := fmt.Fprintln(stdout, version); err != nil {
			return err
		}

		return nil
	}

	// The environment is read once, here, into a map: config.Load takes it as a
	// value so no package below reads process state (TESTING.md §4.5).
	env := environMap(os.Environ())

	cfg, err := config.Load(*configPath, env)
	if err != nil {
		return err
	}

	// Stdout carries only the plain-text config block; the structured JSON log
	// goes to stderr (SPEC §17), so a collector can tell them apart.
	logger := slog.New(slog.NewJSONHandler(stderr, &slog.HandlerOptions{Level: slog.LevelInfo}))
	slog.SetDefault(logger)

	if err := cfg.PrintStartup(stdout); err != nil {
		logger.Warn("print startup config", "error", err)
	}

	for _, warning := range cfg.Warnings() {
		logger.Warn(warning)
	}

	return serve(cfg, logger)
}

// serve runs the server lifecycle: open the store, build the edge, listen,
// announce readiness, serve until a signal, then drain. It is separate from run
// so the wiring is readable and the lifecycle has one owner.
func serve(cfg *config.Config, logger *slog.Logger) error {
	ctx := context.Background()

	clock := newServerClock()

	st, err := store.Open(ctx, cfg.DataDir, logger)
	if err != nil {
		return err
	}

	defer func() {
		if closeErr := st.Close(); closeErr != nil {
			logger.Error("store close", "error", closeErr)
		}
	}()

	if _, err := st.EnsureSecret(ctx, secretName, secretLen, random.Reader()); err != nil {
		return fmt.Errorf("ensure %s secret: %w", secretName, err)
	}

	app, err := newApp(cfg, st, clock, net.DefaultResolver)
	if err != nil {
		return err
	}

	// Join every account worker on the way out, after the HTTP drain (below)
	// and before the store closes (SPEC §7, §17).
	defer func() {
		if err := app.workers.Close(); err != nil {
			logger.Error("worker close", "error", err)
		}
	}()

	handler := api.New(app.edgeDeps(clock, logger))

	serverTLS, err := newServerTLS(cfg)
	if err != nil {
		return err
	}

	listener, err := net.Listen("tcp", cfg.Listen)
	if err != nil {
		return fmt.Errorf("listen on %s: %w", cfg.Listen, err)
	}

	secure := serverTLS != nil

	var port80 *http.Server

	if secure {
		listener = newTLSListener(listener, serverTLS.config())
		port80 = startPort80(logger, serverTLS)
	}

	srv := &http.Server{
		Handler: handler,
		// ReadHeaderTimeout and ReadTimeout bound a slow client; WriteTimeout
		// is deliberately zero so 020's SSE streams are never cut.
		ReadHeaderTimeout: 10 * time.Second,
		ReadTimeout:       30 * time.Second,
		WriteTimeout:      0, // SSE (020) must not be cut; see plan §2.3.
		ErrorLog:          slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	logger.Info("listening", "addr", listener.Addr().String(), "tls", secure)

	announceReadiness(listener.Addr().String(), secure)

	if port80 != nil {
		defer func() {
			_ = port80.Close()
		}()
	}

	return runServer(ctx, srv, listener, app, clock, logger)
}

// runServer serves until a signal, then drains within drainTimeout. The limiter
// sweep stops on the same signal.
func runServer(
	ctx context.Context, srv *http.Server, listener net.Listener, app *app,
	clock clockwork.Clock, logger *slog.Logger,
) error {
	signalCtx, stopSignals := signal.NotifyContext(ctx, os.Interrupt, syscall.SIGTERM)

	sweepDone := app.startSweep(signalCtx)

	// Stop the sweep on every return path (a signal, a Serve error), cancelling
	// before joining so the goroutine cannot outlive runServer.
	defer func() {
		stopSignals()
		<-sweepDone
	}()

	serveErr := make(chan error, 1)

	go func() {
		err := srv.Serve(listener)
		if err != nil && !errors.Is(err, http.ErrServerClosed) {
			serveErr <- err

			return
		}

		serveErr <- nil
	}()

	select {
	case err := <-serveErr:
		return err
	case <-signalCtx.Done():
		logger.Info("shutdown requested")
	}

	// Drain: close event streams first so their SSE writers return, then stop
	// accepting and wait for in-flight requests within the budget (020, SPEC §17).
	drainCtx, cancel := drainContext(clock)
	defer cancel()

	app.stopStreams(drainCtx)

	if err := srv.Shutdown(drainCtx); err != nil {
		logger.Warn("shutdown drain incomplete", "error", err)
	}

	// Submit pending sends before exit (SPEC §12.3, §17). This runs before the
	// deferred workers.Close: a send still in flight when the budget ends is
	// drained by Close. Both remove or guard a submitted entry, so a graceful
	// shutdown never double-submits.
	app.flushSends(drainCtx)

	// Join the workers here too, so a final flush that a slow submission endpoint
	// interrupted is bounded by the same drain budget rather than a fresh one, and
	// the process exits within §17's 30 s. Close is idempotent, so serve's deferred
	// Close is a no-op after this.
	if err := app.workers.CloseWithin(drainCtx, drainTimeout); err != nil {
		logger.Warn("worker drain incomplete", "error", err)
	}

	logger.Info("shutdown complete")

	return nil
}

// environMap turns a KEY=VALUE list into a map. Duplicate keys keep the last
// value, matching os.Getenv's behaviour.
func environMap(environ []string) map[string]string {
	env := make(map[string]string, len(environ))

	for _, entry := range environ {
		key, value, ok := strings.Cut(entry, "=")
		if !ok {
			continue
		}

		env[key] = value
	}

	return env
}
