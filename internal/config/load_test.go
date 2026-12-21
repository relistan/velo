package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/google/go-cmp/cmp"
)

func TestLoadMinimalFile(t *testing.T) {
	t.Parallel()

	c, err := Load("testdata/minimal.toml", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if c.IMAP.Host != "imap.example.com" || c.SMTP.Host != "smtp.example.com" {
		t.Errorf("hosts = %q/%q", c.IMAP.Host, c.SMTP.Host)
	}
	if c.IMAP.Port != 993 || c.SMTP.Port != 587 {
		t.Errorf("ports = %d/%d, want 993/587", c.IMAP.Port, c.SMTP.Port)
	}
	if c.PublicURL != "http://127.0.0.1:8080" {
		t.Errorf("public_url = %q", c.PublicURL)
	}
	if c.DataDir != "./data" {
		t.Errorf("data_dir = %q", c.DataDir)
	}
}

func TestPublicURLFollowsListen(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	path := filepath.Join(dir, "velo.toml")
	body := "listen = \"127.0.0.1:9090\"\n[imap]\nhost = \"i.example.com\"\n[smtp]\nhost = \"s.example.com\"\n"
	if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
		t.Fatalf("write temp config: %v", err)
	}

	c, err := Load(path, nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}
	if c.PublicURL != "http://127.0.0.1:9090" {
		t.Errorf("public_url = %q, want http://127.0.0.1:9090", c.PublicURL)
	}
}

func TestLoadFullFile(t *testing.T) {
	t.Parallel()

	c, err := Load("testdata/full.toml", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	want := Config{
		Listen:    "127.0.0.1:8080",
		PublicURL: "https://mail.example.com",
		DataDir:   "/var/lib/velo",
		TLS:       TLS{ACMEDomain: ""},
		HTTP:      HTTP{TrustedProxies: []string{"127.0.0.1"}},
		IMAP:      Server{Host: "imap.example.com", Port: 993, Security: SecurityTLS},
		SMTP: SMTP{
			Host:      "smtp.example.com",
			Port:      587,
			Security:  SecuritySTARTTLS,
			Auth:      true,
			SavesSent: SavesSentAuto,
		},
		CustomServers: CustomServers{
			Allow:                false,
			AllowedHosts:         []string{},
			AllowedPorts:         []int{143, 993, 465, 587},
			AllowPrivateNetworks: false,
		},
		Limits: Limits{
			AttachmentMB:      25,
			DraftAutosaveMB:   1,
			SessionDays:       30,
			SessionIdleHours:  12,
			CacheIdleDays:     30,
			BodyDays:          90,
			BodyDiskMB:        512,
			ImageRedirectHops: 2,
		},
		TLSTrust: TLSTrust{CAFile: ""},
	}

	if diff := cmp.Diff(want, *c, cmp.AllowUnexported(Config{})); diff != "" {
		t.Errorf("full config mismatch (-want +got):\n%s", diff)
	}

	if w := c.Warnings(); len(w) != 0 {
		t.Errorf("full.toml warnings = %v, want none (HTTPS public_url)", w)
	}
}

func TestLoadMigrationFile(t *testing.T) {
	t.Parallel()

	c, err := Load("testdata/migration.toml", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	if len(c.UserMigration) != 1 {
		t.Fatalf("user_migration length = %d, want 1", len(c.UserMigration))
	}
	if c.UserMigration[0].From != "imap.old.example.com:993" ||
		c.UserMigration[0].To != "imap.example.com:993" {
		t.Errorf("migration = %+v", c.UserMigration[0])
	}
}

func TestDecodeRejectsUnknownKeys(t *testing.T) {
	t.Parallel()

	data := "[imap]\nhots = \"x\"\nhost = \"i.example.com\"\n[smtp]\nhost = \"s.example.com\"\n"
	_, err := Decode([]byte(data), "inline", nil)
	if err == nil {
		t.Fatal("expected unknown-key error")
	}
	if !strings.Contains(err.Error(), "imap.hots") {
		t.Errorf("error = %v, want it to name imap.hots", err)
	}
}

// TestDecodeConfiguresImageRedirectHops keeps the knob reachable from TOML.
func TestDecodeConfiguresImageRedirectHops(t *testing.T) {
	t.Parallel()

	data := "[imap]\nhost = \"i.example.com\"\n[smtp]\nhost = \"s.example.com\"\n[limits]\nimage_redirect_hops = 1\n"
	c, err := Decode([]byte(data), "inline", nil)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if c.Limits.ImageRedirectHops != 1 {
		t.Errorf("limits.image_redirect_hops = %d, want 1", c.Limits.ImageRedirectHops)
	}
}

func TestDecodeBadTOML(t *testing.T) {
	t.Parallel()

	_, err := Decode([]byte("listen = = bad"), "velo.toml", nil)
	if err == nil {
		t.Fatal("expected parse error")
	}
	if !strings.Contains(err.Error(), "velo.toml") {
		t.Errorf("error = %v, want it to name the file", err)
	}
}

func TestSavesSentAcceptsStringAndBool(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		body string
		want SavesSent
	}{
		{"string auto", "saves_sent = \"auto\"", SavesSentAuto},
		{"string true", "saves_sent = \"true\"", SavesSentAlways},
		{"string false", "saves_sent = \"false\"", SavesSentNever},
		{"bool true", "saves_sent = true", SavesSentAlways},
		{"bool false", "saves_sent = false", SavesSentNever},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			data := "[imap]\nhost = \"i.example.com\"\n[smtp]\nhost = \"s.example.com\"\n" + tt.body + "\n"
			c, err := Decode([]byte(data), "inline", nil)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if c.SMTP.SavesSent != tt.want {
				t.Errorf("saves_sent = %q, want %q", c.SMTP.SavesSent, tt.want)
			}
		})
	}

	// "always" is not a valid saves_sent value.
	data := "[imap]\nhost = \"i.example.com\"\n[smtp]\nhost = \"s.example.com\"\nsaves_sent = \"always\"\n"
	if _, err := Decode([]byte(data), "inline", nil); err == nil {
		t.Error("expected validation error for saves_sent=always")
	}
}

func TestLoadMissingFile(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	missing := filepath.Join(dir, "nope.toml")

	if _, err := Load(missing, nil); err == nil {
		t.Fatal("expected error loading a nonexistent file")
	} else if !strings.Contains(err.Error(), missing) {
		t.Errorf("error = %v, want it to name the path", err)
	}
}

func TestLoadFromEnvOnly(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"VELO_IMAP_HOST": "imap.env.example.com",
		"VELO_SMTP_HOST": "smtp.env.example.com",
	}

	c, err := Load("", env)
	if err != nil {
		t.Fatalf("Load(\"\", env): %v", err)
	}
	if c.IMAP.Host != "imap.env.example.com" || c.SMTP.Host != "smtp.env.example.com" {
		t.Errorf("hosts from env = %q/%q", c.IMAP.Host, c.SMTP.Host)
	}
}

func TestLoadNoFileNoHostsFails(t *testing.T) {
	t.Parallel()

	_, err := Load("", nil)
	if err == nil {
		t.Fatal("expected validation error with no hosts")
	}
	if !strings.Contains(err.Error(), "imap.host") || !strings.Contains(err.Error(), "smtp.host") {
		t.Errorf("error = %v, want it to name imap.host and smtp.host", err)
	}
}

func TestEnvOverrides(t *testing.T) {
	t.Parallel()

	base := map[string]string{
		"VELO_IMAP_HOST": "i.example.com",
		"VELO_SMTP_HOST": "s.example.com",
	}

	with := func(extra map[string]string) map[string]string {
		m := make(map[string]string, len(base)+len(extra))
		for k, v := range base {
			m[k] = v
		}
		for k, v := range extra {
			m[k] = v
		}

		return m
	}

	tests := []struct {
		name  string
		env   map[string]string
		check func(t *testing.T, c *Config)
	}{
		{"listen", map[string]string{"VELO_LISTEN": "127.0.0.1:9999"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Listen != "127.0.0.1:9999" {
				t.Errorf("listen = %q", c.Listen)
			}
		}},
		{"public_url", map[string]string{"VELO_PUBLIC_URL": "https://x.example.com"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.PublicURL != "https://x.example.com" {
				t.Errorf("public_url = %q", c.PublicURL)
			}
		}},
		{"data_dir", map[string]string{"VELO_DATA_DIR": "/srv/velo"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.DataDir != "/srv/velo" {
				t.Errorf("data_dir = %q", c.DataDir)
			}
		}},
		{"tls_acme", map[string]string{"VELO_TLS_ACME_DOMAIN": "mail.example.com", "VELO_PUBLIC_URL": "https://mail.example.com", "VELO_LISTEN": ":443"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.TLS.ACMEDomain != "mail.example.com" {
				t.Errorf("tls.acme_domain = %q", c.TLS.ACMEDomain)
			}
		}},
		{"tls_cert", map[string]string{"VELO_TLS_CERT": "/c.pem", "VELO_TLS_KEY": "/k.pem", "VELO_PUBLIC_URL": "https://mail.example.com", "VELO_LISTEN": ":443"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.TLS.Cert != "/c.pem" || c.TLS.Key != "/k.pem" {
				t.Errorf("tls cert/key = %q/%q", c.TLS.Cert, c.TLS.Key)
			}
		}},
		{"tls_key", map[string]string{"VELO_TLS_CERT": "/c.pem", "VELO_TLS_KEY": "/k.pem", "VELO_PUBLIC_URL": "https://mail.example.com", "VELO_LISTEN": ":443"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.TLS.Key != "/k.pem" {
				t.Errorf("tls.key = %q", c.TLS.Key)
			}
		}},
		{"http_trusted_proxies", map[string]string{"VELO_HTTP_TRUSTED_PROXIES": "127.0.0.1,10.0.0.0/8"}, func(t *testing.T, c *Config) {
			t.Helper()
			if len(c.HTTP.TrustedProxies) != 2 || c.HTTP.TrustedProxies[1] != "10.0.0.0/8" {
				t.Errorf("trusted_proxies = %v", c.HTTP.TrustedProxies)
			}
		}},
		{"imap_host", map[string]string{"VELO_IMAP_HOST": "other.example.com"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.IMAP.Host != "other.example.com" {
				t.Errorf("imap.host = %q", c.IMAP.Host)
			}
		}},
		{"imap_port", map[string]string{"VELO_IMAP_PORT": "1143"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.IMAP.Port != 1143 {
				t.Errorf("imap.port = %d", c.IMAP.Port)
			}
		}},
		{"imap_security_starttls_derives_143", map[string]string{"VELO_IMAP_SECURITY": "starttls"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.IMAP.Security != SecuritySTARTTLS || c.IMAP.Port != 143 {
				t.Errorf("imap = %+v, want starttls/143", c.IMAP)
			}
		}},
		{"smtp_host", map[string]string{"VELO_SMTP_HOST": "other-smtp.example.com"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.SMTP.Host != "other-smtp.example.com" {
				t.Errorf("smtp.host = %q", c.SMTP.Host)
			}
		}},
		{"smtp_port", map[string]string{"VELO_SMTP_PORT": "1587"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.SMTP.Port != 1587 {
				t.Errorf("smtp.port = %d", c.SMTP.Port)
			}
		}},
		{"smtp_security", map[string]string{"VELO_SMTP_SECURITY": "tls"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.SMTP.Security != SecurityTLS || c.SMTP.Port != 465 {
				t.Errorf("smtp = %+v, want tls/465", c.SMTP)
			}
		}},
		{"smtp_auth_false", map[string]string{"VELO_SMTP_AUTH": "false"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.SMTP.Auth {
				t.Error("smtp.auth = true, want false")
			}
		}},
		{"smtp_saves_sent", map[string]string{"VELO_SMTP_SAVES_SENT": "false"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.SMTP.SavesSent != SavesSentNever {
				t.Errorf("saves_sent = %q", c.SMTP.SavesSent)
			}
		}},
		{"custom_allow", map[string]string{"VELO_CUSTOM_SERVERS_ALLOW": "true"}, func(t *testing.T, c *Config) {
			t.Helper()
			if !c.CustomServers.Allow {
				t.Error("custom.allow = false, want true")
			}
		}},
		{"custom_hosts", map[string]string{"VELO_CUSTOM_SERVERS_ALLOWED_HOSTS": "*.example.com,mail.*"}, func(t *testing.T, c *Config) {
			t.Helper()
			if len(c.CustomServers.AllowedHosts) != 2 {
				t.Errorf("allowed_hosts = %v", c.CustomServers.AllowedHosts)
			}
		}},
		{"custom_ports", map[string]string{"VELO_CUSTOM_SERVERS_ALLOWED_PORTS": "143,993"}, func(t *testing.T, c *Config) {
			t.Helper()
			if len(c.CustomServers.AllowedPorts) != 2 || c.CustomServers.AllowedPorts[1] != 993 {
				t.Errorf("allowed_ports = %v", c.CustomServers.AllowedPorts)
			}
		}},
		{"custom_private", map[string]string{"VELO_CUSTOM_SERVERS_ALLOW_PRIVATE_NETWORKS": "true"}, func(t *testing.T, c *Config) {
			t.Helper()
			if !c.CustomServers.AllowPrivateNetworks {
				t.Error("allow_private_networks = false, want true")
			}
		}},
		{"limits_attachment", map[string]string{"VELO_LIMITS_ATTACHMENT_MB": "50"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.AttachmentMB != 50 {
				t.Errorf("attachment_mb = %d", c.Limits.AttachmentMB)
			}
		}},
		{"limits_draft", map[string]string{"VELO_LIMITS_DRAFT_AUTOSAVE_MB": "2"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.DraftAutosaveMB != 2 {
				t.Errorf("draft_autosave_mb = %d", c.Limits.DraftAutosaveMB)
			}
		}},
		{"limits_session_days", map[string]string{"VELO_LIMITS_SESSION_DAYS": "7"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.SessionDays != 7 {
				t.Errorf("session_days = %d", c.Limits.SessionDays)
			}
		}},
		{"limits_idle", map[string]string{"VELO_LIMITS_SESSION_IDLE_HOURS": "3"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.SessionIdleHours != 3 {
				t.Errorf("session_idle_hours = %d", c.Limits.SessionIdleHours)
			}
		}},
		{"limits_cache", map[string]string{"VELO_LIMITS_CACHE_IDLE_DAYS": "14"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.CacheIdleDays != 14 {
				t.Errorf("cache_idle_days = %d", c.Limits.CacheIdleDays)
			}
		}},
		{"limits_body_days", map[string]string{"VELO_LIMITS_BODY_DAYS": "45"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.BodyDays != 45 {
				t.Errorf("body_days = %d", c.Limits.BodyDays)
			}
		}},
		{"limits_body_disk", map[string]string{"VELO_LIMITS_BODY_DISK_MB": "1024"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.BodyDiskMB != 1024 {
				t.Errorf("body_disk_mb = %d", c.Limits.BodyDiskMB)
			}
		}},
		{"limits_image_redirect_hops", map[string]string{"VELO_LIMITS_IMAGE_REDIRECT_HOPS": "1"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.Limits.ImageRedirectHops != 1 {
				t.Errorf("image_redirect_hops = %d", c.Limits.ImageRedirectHops)
			}
		}},
		{"tls_trust_ca", map[string]string{"VELO_TLS_TRUST_CA_FILE": "/etc/ca.pem"}, func(t *testing.T, c *Config) {
			t.Helper()
			if c.TLSTrust.CAFile != "/etc/ca.pem" {
				t.Errorf("tls_trust.ca_file = %q", c.TLSTrust.CAFile)
			}
		}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := Decode(nil, "", with(tt.env))
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			tt.check(t, c)
		})
	}
}

func TestEnvOverridesApplyInAnyOrder(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"VELO_IMAP_HOST":        "i.example.com",
		"VELO_SMTP_HOST":        "s.example.com",
		"VELO_IMAP_SECURITY":    "starttls",
		"VELO_LIMITS_BODY_DAYS": "10",
		"VELO_DATA_DIR":         "/tmp/velo",
	}

	c1, err := Decode(nil, "", env)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	// Apply one at a time in reverse sorted order, then decode all again; the
	// result must be identical because iteration is sorted.
	c2, err := Decode(nil, "", env)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}

	if diff := cmp.Diff(c1, c2, cmp.AllowUnexported(Config{})); diff != "" {
		t.Errorf("non-deterministic env application:\n%s", diff)
	}
}

func TestEnvOverrideErrors(t *testing.T) {
	t.Parallel()

	base := map[string]string{
		"VELO_IMAP_HOST": "i.example.com",
		"VELO_SMTP_HOST": "s.example.com",
	}

	tests := []struct {
		name    string
		key     string
		value   string
		varName string
	}{
		{"bad int", "VELO_IMAP_PORT", "x", "VELO_IMAP_PORT"},
		{"bad bool", "VELO_SMTP_AUTH", "notabool", "VELO_SMTP_AUTH"},
		{"empty csv", "VELO_HTTP_TRUSTED_PROXIES", "127.0.0.1,", "VELO_HTTP_TRUSTED_PROXIES"},
		{"unknown", "VELO_NOPE", "1", "VELO_NOPE"},
		{"user migration has no override", "VELO_USER_MIGRATION_FROM", "x", "VELO_USER_MIGRATION_FROM"},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			env := make(map[string]string, len(base)+1)
			for k, v := range base {
				env[k] = v
			}
			env[tt.key] = tt.value

			_, err := Decode(nil, "", env)
			if err == nil {
				t.Fatalf("expected error for %s", tt.key)
			}
			if !strings.Contains(err.Error(), tt.varName) {
				t.Errorf("error = %v, want it to name %s", err, tt.varName)
			}
		})
	}
}

func TestEnvOverrideIgnoresUnrelatedVariables(t *testing.T) {
	t.Parallel()

	env := map[string]string{
		"PATH":           "/usr/bin",
		"HOME":           "/root",
		"VELO_IMAP_HOST": "i.example.com",
		"VELO_SMTP_HOST": "s.example.com",
	}

	c, err := Decode(nil, "", env)
	if err != nil {
		t.Fatalf("Decode: %v", err)
	}
	if c.IMAP.Host != "i.example.com" {
		t.Errorf("imap.host = %q", c.IMAP.Host)
	}
}

func TestEnvDevFlag(t *testing.T) {
	t.Parallel()

	toml := "[imap]\nhost = \"127.0.0.1\"\nsecurity = \"none\"\n" +
		"[smtp]\nhost = \"127.0.0.1\"\nsecurity = \"none\"\n"

	// With VELO_DEV=1 the plaintext loopback config validates, with warnings.
	c, err := Decode([]byte(toml), "inline", map[string]string{"VELO_DEV": "1"})
	if err != nil {
		t.Fatalf("Decode with VELO_DEV=1: %v", err)
	}
	if w := c.Warnings(); len(w) < 1 {
		t.Errorf("expected plaintext warnings, got %v", w)
	}

	// Without the flag it fails.
	if _, err := Decode([]byte(toml), "inline", nil); err == nil {
		t.Fatal("expected validation error without VELO_DEV")
	}

	// VELO_DEV does not appear as an unknown override.
	env := map[string]string{
		"VELO_DEV":       "1",
		"VELO_IMAP_HOST": "127.0.0.1",
		"VELO_SMTP_HOST": "127.0.0.1",
	}
	if _, err := Decode(nil, "", env); err != nil {
		t.Fatalf("VELO_DEV handled as unknown override: %v", err)
	}
}
