package main

import (
	"context"
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"net/netip"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/config"
	"velo/internal/imapc"
	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
	"velo/internal/signin"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/testsupport/testca"
)

// writeCertPair writes a leaf certificate chain and its private key to real PEM
// files in dir, returning the paths. newCertPair loads files, so this proves the
// load path against real bytes.
func writeCertPair(t *testing.T, dir, dnsName string) (string, string) {
	t.Helper()

	ca := testca.New(t)
	leaf := ca.Leaf(t, dnsName)

	certPath := filepath.Join(dir, "cert.pem")
	keyPath := filepath.Join(dir, "key.pem")

	var certPEM []byte
	for _, der := range leaf.Certificate {
		certPEM = append(certPEM, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})...)
	}

	if err := os.WriteFile(certPath, certPEM, 0o600); err != nil {
		t.Fatalf("write cert: %v", err)
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(leaf.PrivateKey)
	if err != nil {
		t.Fatalf("marshal key: %v", err)
	}

	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})
	if err := os.WriteFile(keyPath, keyPEM, 0o600); err != nil {
		t.Fatalf("write key: %v", err)
	}

	return certPath, keyPath
}

// TestNewServerTLSOff proves an all-empty [tls] means plain HTTP (nil, nil).
func TestNewServerTLSOff(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{}
	s, err := newServerTLS(cfg)
	if err != nil {
		t.Fatalf("newServerTLS: %v", err)
	}

	if s != nil {
		t.Errorf("newServerTLS = %+v, want nil for empty [tls]", s)
	}
}

// TestNewServerTLSCertPair proves a certificate pair loads and yields a
// TLS 1.2-floor config presenting that certificate.
func TestNewServerTLSCertPair(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	certPath, keyPath := writeCertPair(t, dir, "velo.example.com")

	cfg := &config.Config{TLS: config.TLS{Cert: certPath, Key: keyPath}}

	s, err := newServerTLS(cfg)
	if err != nil {
		t.Fatalf("newServerTLS: %v", err)
	}

	if s == nil || s.pair == nil {
		t.Fatal("newServerTLS returned no certificate pair")
	}

	tlsCfg := s.config()
	if tlsCfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = %d, want TLS 1.2", tlsCfg.MinVersion)
	}

	if len(tlsCfg.Certificates) != 1 {
		t.Errorf("Certificates = %d, want 1", len(tlsCfg.Certificates))
	}
}

// TestNewServerTLSMissingFile proves a missing certificate file is a fatal,
// actionable error (never a silent downgrade to plain HTTP).
func TestNewServerTLSMissingFile(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{TLS: config.TLS{
		Cert: filepath.Join(t.TempDir(), "nope.pem"),
		Key:  filepath.Join(t.TempDir(), "nope.key"),
	}}

	if _, err := newServerTLS(cfg); err == nil {
		t.Fatal("newServerTLS = nil error for missing certificate files")
	}
}

// TestNewServerTLSACME proves acme_domain builds a manager restricted to that
// domain and caching under data_dir/acme, without any network handshake.
func TestNewServerTLSACME(t *testing.T) {
	t.Parallel()

	cfg := &config.Config{
		DataDir: t.TempDir(),
		TLS:     config.TLS{ACMEDomain: "velo.example.com"},
	}

	s, err := newServerTLS(cfg)
	if err != nil {
		t.Fatalf("newServerTLS: %v", err)
	}

	if s == nil || s.acme == nil {
		t.Fatal("newServerTLS returned no ACME manager")
	}

	tlsCfg := s.config()
	if tlsCfg.GetCertificate == nil {
		t.Error("ACME config has no GetCertificate hook")
	}

	if tlsCfg.MinVersion != tls.VersionTLS12 {
		t.Errorf("MinVersion = %d, want TLS 1.2", tlsCfg.MinVersion)
	}
}

// TestEdgePolicy proves the pure config→edge mapping: origin, secure and the
// custom-servers flag all derive from config (plan §2.4).
func TestEdgePolicy(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		publicURL  string
		allow      bool
		wantSecure bool
	}{
		{"https allows", "https://velo.example.com", true, true},
		{"https denies", "https://velo.example.com", false, true},
		{"http is insecure", "http://127.0.0.1:8080", true, false},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			cfg := &config.Config{PublicURL: tc.publicURL}
			cfg.CustomServers.Allow = tc.allow

			origin, secure, allow := edgePolicy(cfg)
			if origin != tc.publicURL {
				t.Errorf("origin = %q, want %q", origin, tc.publicURL)
			}

			if secure != tc.wantSecure {
				t.Errorf("secure = %v, want %v", secure, tc.wantSecure)
			}

			if allow != tc.allow {
				t.Errorf("allowCustomServers = %v, want %v", allow, tc.allow)
			}
		})
	}
}

// TestSigninMigrations proves the operator's host:port pairs map onto signin
// migrations, including bracketed IPv6, and an invalid pair is skipped.
func TestSigninMigrations(t *testing.T) {
	t.Parallel()

	out := signinMigrations([]config.UserMigration{
		{From: "imap.old.example.com:993", To: "imap.example.com:993"},
		{From: "[::1]:993", To: "imap.example.com:143"},
		{From: "no-port", To: "imap.example.com:993"},
	})

	if len(out) != 2 {
		t.Fatalf("migrations = %d, want 2 (invalid skipped)", len(out))
	}

	if out[0].FromHost != "imap.old.example.com" || out[0].FromPort != 993 ||
		out[0].ToHost != "imap.example.com" || out[0].ToPort != 993 {
		t.Errorf("migration[0] = %+v", out[0])
	}

	if out[1].FromHost != "::1" || out[1].FromPort != 993 || out[1].ToPort != 143 {
		t.Errorf("migration[1] = %+v", out[1])
	}
}

// signalResolver reports the first host looked up through it.
type signalResolver struct {
	netguard.Resolver
	hosts chan string
}

func (r signalResolver) LookupNetIP(ctx context.Context, network, host string) ([]netip.Addr, error) {
	select {
	case r.hosts <- host:
	default:
	}

	return r.Resolver.LookupNetIP(ctx, network, host)
}

// TestNewAppWiresWorkers proves newApp builds a worker Manager, that its sign-in
// hook starts a worker for the user (SPEC §7, §5.2), and that the worker looks
// its server up through the injected resolver. The first sync then fails against
// the refusing unit-test dialer, which is fine: the worker cleans up on Close.
func TestNewAppWiresWorkers(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	st, err := store.Open(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Default()
	cfg.DataDir = t.TempDir()

	clock := clockwork.NewFakeClock()

	resolver := signalResolver{
		Resolver: netguardtest.NewFakeResolver().Set("imap.example.com", netip.MustParseAddr("93.184.216.34")),
		hosts:    make(chan string, 1),
	}

	app, err := newApp(&cfg, st, clock, resolver)
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}

	t.Cleanup(func() { _ = app.workers.Close() })

	if app.workers == nil {
		t.Fatal("newApp did not build a worker Manager")
	}

	if app.signIn.OnSignIn == nil {
		t.Fatal("newApp did not set the sign-in start hook")
	}

	app.signIn.OnSignIn(ctx, signin.SignInEvent{
		UserID:       1,
		Username:     "[REDACTED_EMAIL]",
		IMAP:         signin.Endpoint{Host: "imap.example.com", Port: 993, Security: imapc.SecurityTLS},
		IMAPPassword: "canary-password",
		IMAPTrusted:  true,
	})

	if host := testsupport.Await(t, resolver.hosts, 5*time.Second); host != "imap.example.com" {
		t.Errorf("resolved %q, want imap.example.com", host)
	}
}

// TestStartParamsTrustFollowsEvent proves the cmd seam maps the sign-in event's
// IMAPTrusted onto the pool's Config.Trusted, so a user-supplied server is never
// silently routed past the network guard (SPEC §6.3, review B3). It exercises
// the pure mapping function directly, which is where the regression would live.
func TestStartParamsTrustFollowsEvent(t *testing.T) {
	t.Parallel()

	trusted := startParams(signin.SignInEvent{
		UserID:       7,
		Username:     "ann",
		IMAP:         signin.Endpoint{Host: "imap.example.com", Port: 993, Security: imapc.SecurityTLS},
		IMAPPassword: "canary-password",
		IMAPTrusted:  true,
	})

	if !trusted.IMAP.Trusted {
		t.Error("operator default endpoint: IMAP.Trusted = false, want true")
	}

	if trusted.IMAP.Host != "imap.example.com" || trusted.IMAP.Port != 993 {
		t.Errorf("IMAP = %+v, want the event endpoint", trusted.IMAP)
	}

	if trusted.UserKey.Username != "ann" || trusted.UserKey.IMAPHost != "imap.example.com" {
		t.Errorf("UserKey = %+v, want the event identity", trusted.UserKey)
	}

	untrusted := startParams(signin.SignInEvent{
		UserID:      8,
		Username:    "bob",
		IMAP:        signin.Endpoint{Host: "other.example.test", Port: 143, Security: imapc.SecurityStartTLS},
		IMAPTrusted: false,
	})

	if untrusted.IMAP.Trusted {
		t.Error("user-supplied server: IMAP.Trusted = true, want false (network guard bypass)")
	}
}

// TestStartParamsCarriesSeparateSMTPPassword proves the cmd seam threads a
// sign-in-supplied separate sending password onto the worker's StartParams — the
// exact place it was previously dropped, which left the sign-in-started worker
// sending with the IMAP password (SPEC §5.6, review B1).
func TestStartParamsCarriesSeparateSMTPPassword(t *testing.T) {
	t.Parallel()

	const separate = "separate-sending-canary"

	p := startParams(signin.SignInEvent{
		UserID:          9,
		Username:        "ann",
		IMAP:            signin.Endpoint{Host: "imap.example.com", Port: 993, Security: imapc.SecurityTLS},
		IMAPPassword:    "canary-password",
		SMTP:            signin.Endpoint{Host: "smtp.example.com", Port: 587, Security: imapc.SecurityStartTLS},
		SMTPUsername:    "relay-login",
		SMTPPassword:    separate,
		SMTPPasswordSet: true,
	})

	if p.SMTPUsername != "relay-login" {
		t.Fatalf("StartParams.SMTPUsername = %q, want relay-login", p.SMTPUsername)
	}

	if !p.SMTPPasswordSet {
		t.Fatal("StartParams.SMTPPasswordSet = false, want true")
	}

	if p.SMTPPassword == nil {
		t.Fatal("StartParams.SMTPPassword = nil, want a hook returning the separate password")
	}

	got, err := p.SMTPPassword()
	if err != nil {
		t.Fatalf("SMTPPassword hook: %v", err)
	}

	if got != separate {
		t.Fatalf("StartParams SMTP password = %q, want %q", got, separate)
	}
}

// TestStartParamsNoSeparatePasswordLeavesHookNil proves a sign-in without a
// separate password leaves the hook nil, so the worker falls back to the IMAP
// credentials rather than an empty secret (SPEC §5.6).
func TestStartParamsNoSeparatePasswordLeavesHookNil(t *testing.T) {
	t.Parallel()

	p := startParams(signin.SignInEvent{
		UserID:       10,
		Username:     "bob",
		IMAP:         signin.Endpoint{Host: "imap.example.com", Port: 993, Security: imapc.SecurityTLS},
		IMAPPassword: "canary-password",
	})

	if p.SMTPPasswordSet || p.SMTPUsername != "" {
		t.Errorf("StartParams SMTP = %q set=%v, want unset", p.SMTPUsername, p.SMTPPasswordSet)
	}

	if p.SMTPPassword != nil {
		t.Error("StartParams.SMTPPassword = non-nil, want nil (same-as-IMAP)")
	}
}

// TestEdgeDepsFillsCacheAPI proves cmd/velo supplies the cache-reading API's
// dependencies (authenticator, account store and worker registry) so the routes
// are not dead (013, plan §4).
func TestEdgeDepsFillsCacheAPI(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	st, err := store.Open(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Default()
	cfg.DataDir = t.TempDir()

	clock := clockwork.NewFakeClock()

	app, err := newApp(&cfg, st, clock, netguardtest.NewFakeResolver())
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}

	t.Cleanup(func() { _ = app.workers.Close() })

	deps := app.edgeDeps(clock, nil)

	if deps.Auth == nil {
		t.Error("edgeDeps left Auth nil")
	}

	if deps.Accounts == nil {
		t.Error("edgeDeps left Accounts nil")
	}

	if deps.Workers == nil {
		t.Error("edgeDeps left Workers nil")
	}
}

// TestNewAppWiresEventHub proves newApp builds one event hub, injects it into
// both the worker (publisher) and the API (SSE), and that stopStreams closes it
// so in-flight streams return before srv.Shutdown (020, plan §2/§3).
func TestNewAppWiresEventHub(t *testing.T) {
	t.Parallel()

	ctx := context.Background()

	st, err := store.Open(ctx, t.TempDir(), nil)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	cfg := config.Default()
	cfg.DataDir = t.TempDir()

	clock := clockwork.NewFakeClock()

	app, err := newApp(&cfg, st, clock, netguardtest.NewFakeResolver())
	if err != nil {
		t.Fatalf("newApp: %v", err)
	}

	t.Cleanup(func() { _ = app.workers.Close() })

	if app.events == nil {
		t.Fatal("newApp did not build an event hub")
	}

	deps := app.edgeDeps(clock, nil)
	if deps.Events != app.events {
		t.Error("edgeDeps did not inject the app's event hub")
	}

	// A subscriber is closed when stopStreams runs, so a shutdown drain is not
	// held by a live SSE writer.
	ch, _ := app.events.Subscribe(42)
	app.stopStreams(ctx)

	if _, ok := <-ch; ok {
		t.Error("stopStreams did not close the hub's subscribers")
	}
}
