package config

import (
	"strings"
	"testing"
)

// TestSplitHostPort exercises the local host:port splitter directly, including
// bracketed IPv6 and malformed inputs, since net.SplitHostPort is lint-forbidden
// here.
func TestSplitHostPort(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name    string
		addr    string
		host    string
		port    int
		wantErr bool
	}{
		{"ipv4", "127.0.0.1:8080", "127.0.0.1", 8080, false},
		{"empty host", ":8080", "", 8080, false},
		{"bracketed ipv6", "[::1]:8080", "::1", 8080, false},
		{"bracketed ipv6 no port", "[::1]", "", 0, true},
		{"bracketed no colon", "[::1]x", "", 0, true},
		{"missing bracket", "[::1", "", 0, true},
		{"no colon", "127.0.0.1", "", 0, true},
		{"empty", "", "", 0, true},
		{"bad port", "127.0.0.1:abc", "", 0, true},
		{"empty port", "127.0.0.1:", "", 0, true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			host, port, err := splitHostPort(tt.addr)
			if tt.wantErr {
				if err == nil {
					t.Fatalf("splitHostPort(%q) = nil error, want error", tt.addr)
				}

				return
			}
			if err != nil {
				t.Fatalf("splitHostPort(%q) error: %v", tt.addr, err)
			}
			if host != tt.host || port != tt.port {
				t.Errorf("splitHostPort(%q) = (%q, %d), want (%q, %d)",
					tt.addr, host, port, tt.host, tt.port)
			}
		})
	}
}

func TestValidateListenIPv6(t *testing.T) {
	t.Parallel()

	c := valid()
	c.Listen = "[::1]:8080"
	if err := c.Validate(); err != nil {
		t.Errorf("bracketed IPv6 listen should validate: %v", err)
	}
}

func TestValidatePublicURLFragment(t *testing.T) {
	t.Parallel()

	c := valid()
	c.PublicURL = "https://mail.example.com/#frag"

	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "public_url") {
		t.Errorf("expected public_url fragment error, got %v", err)
	}
}

func TestValidateHostWhitespace(t *testing.T) {
	t.Parallel()

	c := valid()
	c.IMAP.Host = "imap example.com"

	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "imap.host") {
		t.Errorf("expected imap.host whitespace error, got %v", err)
	}
}

func TestValidateMigrationMissingHost(t *testing.T) {
	t.Parallel()

	c := valid()
	c.UserMigration = []UserMigration{{From: ":993", To: "imap.example.com:993"}}

	err := c.Validate()
	if err == nil || !strings.Contains(err.Error(), "user_migration") {
		t.Errorf("expected user_migration error, got %v", err)
	}
}

func TestParseIntCSVErrors(t *testing.T) {
	t.Parallel()

	if _, err := parseIntCSV("V", "143,x"); err == nil {
		t.Error("expected an error for a non-integer element")
	}
	if _, err := parseIntCSV("V", "143,"); err == nil {
		t.Error("expected an error for an empty element")
	}
}

func TestSavesSentUnmarshalUnknownType(t *testing.T) {
	t.Parallel()

	var s SavesSent
	if err := s.UnmarshalTOML(42); err != nil {
		t.Fatalf("UnmarshalTOML(42) error: %v", err)
	}
	if s != "" {
		t.Errorf("UnmarshalTOML(42) = %q, want empty", s)
	}
}

func TestCookiesSecureInvalidURL(t *testing.T) {
	t.Parallel()

	c := valid()
	c.PublicURL = "://bad"

	if c.CookiesSecure() {
		t.Error("CookiesSecure() = true for an unparseable URL, want false")
	}
}
