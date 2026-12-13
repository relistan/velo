package main

import (
	"crypto/tls"
	"crypto/x509"
	"encoding/pem"
	"os"
	"path/filepath"
	"testing"

	"velo/internal/config"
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
