package config

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// valid returns a Config that passes Validate, for tests that need a base to
// mutate: Default() plus both hosts, which is the smallest legal config. It
// returns a fresh value each call, so a mutating table row cannot affect another
// test even though the rows run in parallel.
func valid() Config {
	c := Default()
	c.IMAP.Host = "imap.example.com"
	c.SMTP.Host = "smtp.example.com"

	return c
}

func cmpConfig(t *testing.T, got, want Config) {
	t.Helper()

	if diff := cmp.Diff(want, got, cmp.AllowUnexported(Config{})); diff != "" {
		t.Errorf("config mismatch (-want +got):\n%s", diff)
	}
}

func TestDefaults(t *testing.T) {
	t.Parallel()

	raw := defaults()

	if raw.IMAP.Port != 0 || raw.SMTP.Port != 0 {
		t.Errorf("defaults() ports = %d/%d, want 0/0", raw.IMAP.Port, raw.SMTP.Port)
	}
	if raw.PublicURL != "" {
		t.Errorf("defaults() public_url = %q, want empty", raw.PublicURL)
	}

	d := Default()

	checks := []struct {
		name string
		got  any
		want any
	}{
		{"listen", d.Listen, "127.0.0.1:8080"},
		{"data_dir", d.DataDir, "./data"},
		{"public_url", d.PublicURL, "http://127.0.0.1:8080"},
		{"imap.port", d.IMAP.Port, 993},
		{"imap.security", d.IMAP.Security, SecurityTLS},
		{"smtp.port", d.SMTP.Port, 587},
		{"smtp.security", d.SMTP.Security, SecuritySTARTTLS},
		{"smtp.auth", d.SMTP.Auth, true},
		{"smtp.saves_sent", d.SMTP.SavesSent, SavesSentAuto},
		{"custom.allow", d.CustomServers.Allow, false},
		{"custom.allow_private", d.CustomServers.AllowPrivateNetworks, false},
		{"limits.attachment_mb", d.Limits.AttachmentMB, 25},
		{"limits.draft_autosave_mb", d.Limits.DraftAutosaveMB, 1},
		{"limits.session_days", d.Limits.SessionDays, 30},
		{"limits.session_idle_hours", d.Limits.SessionIdleHours, 12},
		{"limits.cache_idle_days", d.Limits.CacheIdleDays, 30},
		{"limits.body_days", d.Limits.BodyDays, 90},
		{"limits.body_disk_mb", d.Limits.BodyDiskMB, 512},
		{"limits.image_redirect_hops", d.Limits.ImageRedirectHops, 2},
		{"tls.acme_domain", d.TLS.ACMEDomain, ""},
		{"tls_trust.ca_file", d.TLSTrust.CAFile, ""},
	}

	for _, c := range checks {
		if c.got != c.want {
			t.Errorf("%s = %v, want %v", c.name, c.got, c.want)
		}
	}

	if len(d.CustomServers.AllowedPorts) != 4 ||
		d.CustomServers.AllowedPorts[0] != 143 ||
		d.CustomServers.AllowedPorts[3] != 587 {
		t.Errorf("custom_servers.allowed_ports = %v, want [143 993 465 587]", d.CustomServers.AllowedPorts)
	}

	// Warnings are stable across calls and report exactly the non-HTTPS URL.
	w1 := d.Warnings()
	w2 := d.Warnings()
	if len(w1) != 1 {
		t.Fatalf("Default().Warnings() = %v, want exactly one", w1)
	}
	if len(w1) != len(w2) || w1[0] != w2[0] {
		t.Errorf("Warnings() not stable: %v vs %v", w1, w2)
	}

	// Default() is structurally complete but not valid: hosts are required.
	if err := d.Validate(); err == nil {
		t.Fatal("Default().Validate() = nil, want imap.host and smtp.host errors")
	}

	v := valid()
	if err := v.Validate(); err != nil {
		t.Fatalf("valid().Validate() = %v, want nil", err)
	}
}

func TestSecurityModeDrivesPort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		toml    string
		wantIM  int
		wantSMT int
	}{
		{
			name:    "imap starttls derives 143",
			toml:    "[imap]\nhost = \"i.example.com\"\nsecurity = \"starttls\"\n[smtp]\nhost = \"s.example.com\"\n",
			wantIM:  143,
			wantSMT: 587,
		},
		{
			name:    "smtp tls derives 465",
			toml:    "[imap]\nhost = \"i.example.com\"\n[smtp]\nhost = \"s.example.com\"\nsecurity = \"tls\"\n",
			wantIM:  993,
			wantSMT: 465,
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c, err := Decode([]byte(tt.toml), "inline", nil)
			if err != nil {
				t.Fatalf("Decode: %v", err)
			}
			if c.IMAP.Port != tt.wantIM {
				t.Errorf("imap.port = %d, want %d", c.IMAP.Port, tt.wantIM)
			}
			if c.SMTP.Port != tt.wantSMT {
				t.Errorf("smtp.port = %d, want %d", c.SMTP.Port, tt.wantSMT)
			}
		})
	}
}

func TestPublicURLNormalization(t *testing.T) {
	t.Parallel()

	c := valid()
	c.PublicURL = "https://mail.example.com/"
	c.normalize()

	if c.PublicURL != "https://mail.example.com" {
		t.Errorf("trailing slash not trimmed: %q", c.PublicURL)
	}

	u, err := c.URL()
	if err != nil {
		t.Fatalf("URL: %v", err)
	}
	if u.Scheme != "https" || u.Host != "mail.example.com" {
		t.Errorf("URL() = %v", u)
	}

	if !c.CookiesSecure() {
		t.Error("CookiesSecure() = false for https URL")
	}

	c.PublicURL = "http://mail.example.com"
	if c.CookiesSecure() {
		t.Error("CookiesSecure() = true for http URL")
	}
}

func TestServerAddress(t *testing.T) {
	t.Parallel()

	s := Server{Host: "imap.example.com", Port: 993}
	if got := s.Address(); got != "imap.example.com:993" {
		t.Errorf("Address() = %q", got)
	}
}

func TestValidateIsPure(t *testing.T) {
	t.Parallel()

	c := valid()
	before := c

	_ = c.Validate()
	_ = c.Validate()

	cmpConfig(t, c, before)

	w1 := c.Warnings()
	w2 := c.Warnings()
	if len(w1) != len(w2) {
		t.Fatalf("Warnings() lengths differ: %d vs %d", len(w1), len(w2))
	}
	for i := range w1 {
		if w1[i] != w2[i] {
			t.Errorf("Warnings()[%d] differ: %q vs %q", i, w1[i], w2[i])
		}
	}
}
