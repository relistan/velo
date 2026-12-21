package config

import (
	"strings"
	"testing"
)

func TestValidateTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		mutate func(*Config)
		want   string // substring the error must mention; "" means valid
	}{
		{
			name:   "empty data_dir",
			mutate: func(c *Config) { c.DataDir = "" },
			want:   "data_dir",
		},
		{
			name:   "listen no port",
			mutate: func(c *Config) { c.Listen = "127.0.0.1" },
			want:   "listen",
		},
		{
			// Port 0 means "pick a free port" (plan §2.5), so it validates.
			name:   "listen port zero passes",
			mutate: func(c *Config) { c.Listen = "127.0.0.1:0" },
			want:   "",
		},
		{
			name:   "listen port negative",
			mutate: func(c *Config) { c.Listen = "127.0.0.1:-1" },
			want:   "listen",
		},
		{
			name:   "listen port too high",
			mutate: func(c *Config) { c.Listen = "127.0.0.1:70000" },
			want:   "listen",
		},
		{
			name:   "public_url relative",
			mutate: func(c *Config) { c.PublicURL = "mail.example.com" },
			want:   "public_url",
		},
		{
			name:   "public_url bad scheme",
			mutate: func(c *Config) { c.PublicURL = "ftp://mail.example.com" },
			want:   "public_url",
		},
		{
			name:   "public_url with query",
			mutate: func(c *Config) { c.PublicURL = "https://mail.example.com/?a=1" },
			want:   "public_url",
		},
		{
			name:   "empty tls with http url passes",
			mutate: func(c *Config) { c.TLS = TLS{} },
			want:   "",
		},
		{
			name:   "cert without key",
			mutate: func(c *Config) { c.TLS = TLS{Cert: "/c.pem"} },
			want:   "tls",
		},
		{
			name:   "acme plus cert",
			mutate: func(c *Config) { c.TLS = TLS{ACMEDomain: "m.example.com", Cert: "/c.pem", Key: "/k.pem"} },
			want:   "tls",
		},
		{
			name: "tls with http public_url",
			mutate: func(c *Config) {
				c.TLS = TLS{ACMEDomain: "m.example.com"}
				c.PublicURL = "http://m.example.com"
			},
			want: "tls",
		},
		{
			name: "tls with mismatched listen port",
			mutate: func(c *Config) {
				c.TLS = TLS{ACMEDomain: "m.example.com"}
				c.PublicURL = "https://m.example.com"
				c.Listen = "127.0.0.1:8080"
			},
			want: "tls",
		},
		{
			name: "tls with matching port passes",
			mutate: func(c *Config) {
				c.TLS = TLS{ACMEDomain: "m.example.com"}
				c.PublicURL = "https://m.example.com"
				c.Listen = ":443"
			},
			want: "",
		},
		{
			// A port-0 listen cannot be compared to public_url's port, so the
			// equality check is skipped for it (plan §2.5).
			name: "tls with port zero listen passes",
			mutate: func(c *Config) {
				c.TLS = TLS{ACMEDomain: "m.example.com"}
				c.PublicURL = "https://m.example.com"
				c.Listen = "127.0.0.1:0"
			},
			want: "",
		},
		{
			name:   "imap host empty",
			mutate: func(c *Config) { c.IMAP.Host = "" },
			want:   "imap.host",
		},
		{
			name:   "imap host with scheme",
			mutate: func(c *Config) { c.IMAP.Host = "imap://i.example.com" },
			want:   "imap.host",
		},
		{
			name:   "imap port zero",
			mutate: func(c *Config) { c.IMAP.Port = 0 },
			want:   "imap.port",
		},
		{
			name:   "imap port too high",
			mutate: func(c *Config) { c.IMAP.Port = 70000 },
			want:   "imap.port",
		},
		{
			name:   "bad imap security",
			mutate: func(c *Config) { c.IMAP.Security = "ssl" },
			want:   "imap.security",
		},
		{
			name: "none security loopback dev ok",
			mutate: func(c *Config) {
				c.dev = true
				c.IMAP.Host = "127.0.0.1"
				c.IMAP.Security = SecurityNone
			},
			want: "",
		},
		{
			name: "none security loopback no dev",
			mutate: func(c *Config) {
				c.IMAP.Host = "127.0.0.1"
				c.IMAP.Security = SecurityNone
			},
			want: "imap.security",
		},
		{
			name: "none security non-loopback dev",
			mutate: func(c *Config) {
				c.dev = true
				c.IMAP.Host = "imap.example.com"
				c.IMAP.Security = SecurityNone
			},
			want: "imap.security",
		},
		{
			name:   "bad saves_sent",
			mutate: func(c *Config) { c.SMTP.SavesSent = "always" },
			want:   "smtp.saves_sent",
		},
		{
			name:   "bad attachment limit",
			mutate: func(c *Config) { c.Limits.AttachmentMB = 0 },
			want:   "limits.attachment_mb",
		},
		{
			name:   "bad body_disk limit",
			mutate: func(c *Config) { c.Limits.BodyDiskMB = -1 },
			want:   "limits.body_disk_mb",
		},
		{
			name:   "negative image redirect hops",
			mutate: func(c *Config) { c.Limits.ImageRedirectHops = -1 },
			want:   "limits.image_redirect_hops",
		},
		{
			name:   "excessive image redirect hops",
			mutate: func(c *Config) { c.Limits.ImageRedirectHops = 11 },
			want:   "limits.image_redirect_hops",
		},
		{
			name:   "trusted proxy hostname",
			mutate: func(c *Config) { c.HTTP.TrustedProxies = []string{"localhost"} },
			want:   "trusted_proxies",
		},
		{
			name:   "bad allowed port",
			mutate: func(c *Config) { c.CustomServers.AllowedPorts = []int{0} },
			want:   "allowed_ports",
		},
		{
			name:   "bad allowed host glob",
			mutate: func(c *Config) { c.CustomServers.AllowedHosts = []string{"[["} },
			want:   "allowed_hosts",
		},
		{
			name: "migration malformed",
			mutate: func(c *Config) {
				c.UserMigration = []UserMigration{{From: "no-port", To: "imap.example.com:993"}}
			},
			want: "user_migration",
		},
		{
			name: "migration from equals to",
			mutate: func(c *Config) {
				c.UserMigration = []UserMigration{{
					From: "imap.example.com:993",
					To:   "imap.example.com:993",
				}}
			},
			want: "user_migration",
		},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			c := valid()
			tt.mutate(&c)

			err := c.Validate()
			if tt.want == "" {
				if err != nil {
					t.Fatalf("Validate() = %v, want nil", err)
				}

				return
			}

			if err == nil {
				t.Fatalf("Validate() = nil, want error mentioning %q", tt.want)
			}
			if !strings.Contains(err.Error(), tt.want) {
				t.Errorf("error = %v, want it to mention %q", err, tt.want)
			}
		})
	}
}

func TestValidateReportsMultipleProblems(t *testing.T) {
	t.Parallel()

	c := valid()
	c.DataDir = ""
	c.IMAP.Host = ""
	c.SMTP.Host = ""

	err := c.Validate()
	if err == nil {
		t.Fatal("expected multiple problems")
	}

	msg := err.Error()
	for _, want := range []string{"data_dir", "imap.host", "smtp.host"} {
		if !strings.Contains(msg, want) {
			t.Errorf("error = %v, want it to include %q", err, want)
		}
	}
}

func TestSecurityModeDefaults(t *testing.T) {
	t.Parallel()

	tests := []struct {
		mode     SecurityMode
		wantIMAP int
		wantSMTP int
	}{
		{SecurityTLS, 993, 465},
		{SecuritySTARTTLS, 143, 587},
		{SecurityNone, 143, 587},
	}

	for _, tt := range tests {
		if got := tt.mode.DefaultIMAPPort(); got != tt.wantIMAP {
			t.Errorf("%s.DefaultIMAPPort() = %d, want %d", tt.mode, got, tt.wantIMAP)
		}
		if got := tt.mode.DefaultSMTPPort(); got != tt.wantSMTP {
			t.Errorf("%s.DefaultSMTPPort() = %d, want %d", tt.mode, got, tt.wantSMTP)
		}
	}
}
