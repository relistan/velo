package main

import (
	"crypto/tls"
	"errors"
	"fmt"
	"log/slog"
	"net"
	"net/http"

	"golang.org/x/crypto/acme"
	"golang.org/x/crypto/acme/autocert"

	"velo/internal/config"
)

// serverTLS is the assembled built-in-HTTPS configuration (SPEC §4.1): either a
// certificate pair or an ACME manager. A nil *serverTLS means plain HTTP behind
// a proxy, the supported path.
type serverTLS struct {
	// pair is the loaded certificate, when tls.cert/key are set.
	pair *tls.Certificate
	// acme, when non-nil, provides certificates on demand.
	acme *autocert.Manager
}

// newServerTLS assembles built-in HTTPS from config, or returns (nil, nil) when
// [tls] is unset. Assembly is pure (no sockets, no handshakes) so it is
// unit-tested; the port-80 HTTP-01 helper is wired separately (plan §2.6).
//
// A malformed config is a fatal error with an actionable message: an operator
// who asked for HTTPS must never silently get plain HTTP.
func newServerTLS(cfg *config.Config) (*serverTLS, error) {
	switch {
	case cfg.TLS.ACMEDomain != "":
		return newACME(cfg), nil
	case cfg.TLS.Cert != "" || cfg.TLS.Key != "":
		return newCertPair(cfg)
	default:
		return nil, nil
	}
}

// newCertPair loads the configured certificate and key once.
func newCertPair(cfg *config.Config) (*serverTLS, error) {
	if cfg.TLS.Cert == "" || cfg.TLS.Key == "" {
		return nil, errors.New("tls: cert and key must both be set")
	}

	cert, err := tls.LoadX509KeyPair(cfg.TLS.Cert, cfg.TLS.Key)
	if err != nil {
		return nil, fmt.Errorf("tls: load certificate %q and key %q: %w", cfg.TLS.Cert, cfg.TLS.Key, err)
	}

	return &serverTLS{pair: &cert}, nil
}

// newACME builds an autocert manager for the one configured domain, caching
// under data_dir/acme (SPEC §4.1).
func newACME(cfg *config.Config) *serverTLS {
	manager := &autocert.Manager{
		Prompt:     autocert.AcceptTOS,
		HostPolicy: autocert.HostWhitelist(cfg.TLS.ACMEDomain),
		Cache:      autocert.DirCache(cfg.DataDir + "/acme"),
	}

	return &serverTLS{acme: manager}
}

// config returns the listener's tls.Config with TLS 1.2 as the floor (SPEC §6.2
// leaves verification on and a recent floor; built-in HTTPS follows the same).
func (s *serverTLS) config() *tls.Config {
	cfg := &tls.Config{MinVersion: tls.VersionTLS12}
	if s.pair != nil {
		cfg.Certificates = []tls.Certificate{*s.pair}
	} else if s.acme != nil {
		cfg.GetCertificate = s.acme.GetCertificate
		cfg.NextProtos = []string{acme.ALPNProto}
	}

	return cfg
}

// newTLSListener wraps a TCP listener with TLS.
func newTLSListener(inner net.Listener, cfg *tls.Config) net.Listener {
	return tls.NewListener(inner, cfg)
}

// startPort80 tries to bind port 80 for the ACME HTTP-01 challenge. It returns a
// running *http.Server to shut down later, or nil when port 80 is unavailable —
// in which case it logs a warning and ACME falls back to TLS-ALPN-01 only
// (plan §2.6). It is best-effort and never fatal.
func startPort80(logger *slog.Logger, s *serverTLS) *http.Server {
	if s.acme == nil {
		return nil
	}

	ln, err := net.Listen("tcp", ":80")
	if err != nil {
		logger.Warn("ACME port 80 unavailable; using TLS-ALPN-01 only", "error", err)

		return nil
	}

	srv := &http.Server{
		Handler:  s.acme.HTTPHandler(nil),
		ErrorLog: slog.NewLogLogger(logger.Handler(), slog.LevelWarn),
	}

	go func() {
		_ = srv.Serve(ln)
	}()

	return srv
}
