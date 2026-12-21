// Package config loads, validates and reports Velo's configuration
// (SPEC.md §4). It reads a TOML file over a set of defaults, applies VELO_*
// overrides supplied as a map, normalizes derived values (ports and public URL)
// and validates the result with actionable errors.
//
// The package performs no I/O except reading the config file named by Load and
// reads no process state: the environment is the caller's map, so tests never
// touch the real environment (TESTING.md §4.3).
package config

import (
	"net/url"
	"strconv"
	"strings"
)

// Config is the effective Velo configuration. It has one unexported field (dev)
// so tests live in this package; callers use Load, Decode or Default and then
// read fields.
type Config struct {
	Listen        string          `toml:"listen"`
	PublicURL     string          `toml:"public_url"`
	DataDir       string          `toml:"data_dir"`
	TLS           TLS             `toml:"tls"`
	HTTP          HTTP            `toml:"http"`
	IMAP          Server          `toml:"imap"`
	SMTP          SMTP            `toml:"smtp"`
	CustomServers CustomServers   `toml:"custom_servers"`
	Limits        Limits          `toml:"limits"`
	TLSTrust      TLSTrust        `toml:"tls_trust"`
	UserMigration []UserMigration `toml:"user_migration"`

	// dev records VELO_DEV=1, captured by Decode. It is never dumped and is
	// only consulted by validation of plaintext connections.
	dev bool
}

// TLS holds the built-in HTTPS settings (§4.1). All-empty means built-in TLS is
// off, the expected arrangement behind a proxy.
type TLS struct {
	ACMEDomain string `toml:"acme_domain"`
	Cert       string `toml:"cert"`
	Key        string `toml:"key"`
}

// HTTP holds the HTTP listener's settings.
type HTTP struct {
	TrustedProxies []string `toml:"trusted_proxies"`
}

// Server is one mail server endpoint (IMAP or SMTP).
type Server struct {
	Host     string       `toml:"host"`
	Port     int          `toml:"port"`
	Security SecurityMode `toml:"security"`
}

// SMTP adds submission-specific settings to a mail server endpoint.
type SMTP struct {
	Host      string       `toml:"host"`
	Port      int          `toml:"port"`
	Security  SecurityMode `toml:"security"`
	Auth      bool         `toml:"auth"`
	SavesSent SavesSent    `toml:"saves_sent"`
}

// CustomServers controls whether users may name their own mail servers (§6.3).
type CustomServers struct {
	Allow                bool     `toml:"allow"`
	AllowedHosts         []string `toml:"allowed_hosts"`
	AllowedPorts         []int    `toml:"allowed_ports"`
	AllowPrivateNetworks bool     `toml:"allow_private_networks"`
}

// Limits holds the size and lifetime limits (§4).
type Limits struct {
	AttachmentMB      int `toml:"attachment_mb"`
	DraftAutosaveMB   int `toml:"draft_autosave_mb"`
	SessionDays       int `toml:"session_days"`
	SessionIdleHours  int `toml:"session_idle_hours"`
	CacheIdleDays     int `toml:"cache_idle_days"`
	BodyDays          int `toml:"body_days"`
	BodyDiskMB        int `toml:"body_disk_mb"`
	ImageRedirectHops int `toml:"image_redirect_hops"`
}

// TLSTrust holds the extra CA bundle for mail servers.
type TLSTrust struct {
	CAFile string `toml:"ca_file"`
}

// UserMigration adopts users from a decommissioned mail server (§9.1).
type UserMigration struct {
	From string `toml:"from"`
	To   string `toml:"to"`
}

// SecurityMode is a mail connection's transport security.
type SecurityMode string

const (
	// SecurityTLS is implicit TLS.
	SecurityTLS SecurityMode = "tls"
	// SecuritySTARTTLS is plaintext upgraded with STARTTLS.
	SecuritySTARTTLS SecurityMode = "starttls"
	// SecurityNone is plaintext, allowed only in dev on a loopback host.
	SecurityNone SecurityMode = "none"
)

// DefaultIMAPPort returns the conventional IMAP port for the security mode:
// 993 for implicit TLS, 143 for STARTTLS and plaintext.
func (m SecurityMode) DefaultIMAPPort() int {
	if m == SecurityTLS {
		return 993
	}

	return 143
}

// DefaultSMTPPort returns the conventional SMTP port for the security mode:
// 465 for implicit TLS, 587 for STARTTLS and plaintext.
func (m SecurityMode) DefaultSMTPPort() int {
	if m == SecurityTLS {
		return 465
	}

	return 587
}

// SavesSent is how sent mail is filed, per §12.4.
type SavesSent string

const (
	// SavesSentAuto files sent mail only when the server does not.
	SavesSentAuto SavesSent = "auto"
	// SavesSentAlways always files sent mail.
	SavesSentAlways SavesSent = "true"
	// SavesSentNever never files sent mail.
	SavesSentNever SavesSent = "false"
)

// UnmarshalTOML accepts both the string form ("true") and the bare boolean the
// SPEC §4 comment invites (saves_sent = true), so an operator who writes the
// documented boolean does not get a type error.
func (s *SavesSent) UnmarshalTOML(v any) error {
	switch value := v.(type) {
	case string:
		*s = SavesSent(value)
	case bool:
		if value {
			*s = SavesSentAlways
		} else {
			*s = SavesSentNever
		}
	default:
		*s = ""
	}

	return nil
}

// Address returns "host:port" for the server.
func (s Server) Address() string {
	return s.Host + ":" + strconv.Itoa(s.Port)
}

// URL parses and returns PublicURL.
func (c Config) URL() (*url.URL, error) {
	return url.Parse(c.PublicURL)
}

// CookiesSecure reports whether cookies should carry the Secure flag, i.e. the
// public URL is HTTPS.
func (c Config) CookiesSecure() bool {
	u, err := c.URL()
	if err != nil {
		return false
	}

	return u.Scheme == "https"
}

// defaults returns the §4 defaults *before* normalization: ports are 0 (meaning
// "derive from the security mode") and public_url is "". Decode must start from
// this, not from Default(), or a file that changes security would keep the
// default's port.
func defaults() Config {
	return Config{
		Listen:    "127.0.0.1:8080",
		PublicURL: "",
		DataDir:   "./data",
		TLS:       TLS{},
		HTTP:      HTTP{TrustedProxies: []string{}},
		IMAP:      Server{Host: "", Port: 0, Security: SecurityTLS},
		SMTP: SMTP{
			Host:      "",
			Port:      0,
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
		TLSTrust: TLSTrust{},
	}
}

// Default returns defaults() with normalize() applied: ports filled in from the
// security modes and public_url derived from listen. This is the complete,
// structural default used by tests and by callers that need a Config without a
// file.
func Default() Config {
	c := defaults()
	c.normalize()

	return c
}

// normalize fills in the port and public URL that depend on other values. It is
// called by Default() and by Decode after the file and the overrides are
// applied, never in between.
func (c *Config) normalize() {
	if c.IMAP.Port == 0 {
		c.IMAP.Port = c.IMAP.Security.DefaultIMAPPort()
	}
	if c.SMTP.Port == 0 {
		c.SMTP.Port = c.SMTP.Security.DefaultSMTPPort()
	}
	if c.PublicURL == "" {
		c.PublicURL = "http://" + c.Listen
	}
	c.PublicURL = strings.TrimSuffix(c.PublicURL, "/")
}
