package config

import (
	"fmt"
	"net/netip"
	"path/filepath"
	"strconv"
	"strings"
)

// maxImageRedirectHops caps the redirect budget: enough for CDN chains, not
// enough to turn the proxy into an open relay.
const maxImageRedirectHops = 10

// Validate reports every problem at once (never just the first). It does not
// mutate the Config; non-fatal warnings are recomputed by Warnings().
func (c Config) Validate() error {
	var errs []error

	errs = append(errs, c.validateDataDir())
	errs = append(errs, c.validateListen())
	errs = append(errs, c.validatePublicURL())
	errs = append(errs, c.validateTLS())
	errs = append(errs, c.validateServers())
	errs = append(errs, c.validateLimits())
	errs = append(errs, c.validateImageRedirectHops())
	errs = append(errs, c.validateTrustedProxies())
	errs = append(errs, c.validateCustomServers())
	errs = append(errs, c.validateMigration())

	return joinValidationErrors(errs)
}

func (c Config) validateDataDir() error {
	if strings.TrimSpace(c.DataDir) == "" {
		return fmt.Errorf("data_dir: must not be empty")
	}

	return nil
}

func (c Config) validateListen() error {
	_, port, err := splitHostPort(c.Listen)
	if err != nil {
		return fmt.Errorf("listen: %w", err)
	}
	// Port 0 means "pick a free port" (integration tests and ephemeral
	// deployments); any other port must be in range (plan §2.5).
	if port < 0 || port > 65535 {
		return fmt.Errorf("listen: port %d out of range 0-65535", port)
	}

	return nil
}

func (c Config) validatePublicURL() error {
	u, err := c.URL()
	if err != nil {
		return fmt.Errorf("public_url: %w", err)
	}
	if !u.IsAbs() {
		return fmt.Errorf("public_url: must be absolute")
	}
	if u.Scheme != "http" && u.Scheme != "https" {
		return fmt.Errorf("public_url: scheme must be http or https")
	}
	if u.Host == "" {
		return fmt.Errorf("public_url: must have a host")
	}
	if u.RawQuery != "" {
		return fmt.Errorf("public_url: must not have a query")
	}
	if u.Fragment != "" {
		return fmt.Errorf("public_url: must not have a fragment")
	}

	return nil
}

func (c Config) validateTLS() error {
	acme := c.TLS.ACMEDomain
	cert := c.TLS.Cert
	key := c.TLS.Key

	// Built-in TLS is off entirely when every field is empty (the expected
	// proxy arrangement).
	if acme == "" && cert == "" && key == "" {
		return nil
	}

	var errs []error

	if acme != "" && (cert != "" || key != "") {
		errs = append(errs, fmt.Errorf("tls: set either acme_domain or cert+key, not both"))
	}
	if acme == "" && (cert == "" || key == "") {
		errs = append(errs, fmt.Errorf("tls: cert and key must be set together"))
	}

	u, err := c.URL()
	if err == nil {
		if u.Scheme != "https" {
			errs = append(errs, fmt.Errorf("tls: public_url must be https when built-in TLS is on"))
		}

		publicPort := 443
		if p := u.Port(); p != "" {
			pv, convErr := strconv.Atoi(p)
			if convErr == nil {
				publicPort = pv
			}
		}

		_, listenPort, splitErr := splitHostPort(c.Listen)
		// A listen port of 0 means "pick a free port", so it cannot be
		// compared against public_url's port at startup (plan §2.5). §4.1's
		// equality still holds for every real deployment.
		if splitErr == nil && listenPort != 0 && listenPort != publicPort {
			errs = append(errs, fmt.Errorf(
				"tls: listen port %d must equal public_url port %d", listenPort, publicPort))
		}
	}

	return joinValidationErrors(errs)
}

func (c Config) validateServers() error {
	var errs []error

	errs = append(errs, validateServerHost("imap.host", c.IMAP.Host))
	errs = append(errs, validateServerHost("smtp.host", c.SMTP.Host))
	errs = append(errs, validatePort("imap.port", c.IMAP.Port))
	errs = append(errs, validatePort("smtp.port", c.SMTP.Port))

	errs = append(errs, c.validateSecurity("imap.security", c.IMAP.Security, c.IMAP.Host))
	errs = append(errs, c.validateSecurity("smtp.security", c.SMTP.Security, c.SMTP.Host))

	switch c.SMTP.SavesSent {
	case SavesSentAuto, SavesSentAlways, SavesSentNever:
	default:
		errs = append(errs, fmt.Errorf(
			"smtp.saves_sent: must be \"auto\", \"true\" or \"false\""))
	}

	return joinValidationErrors(errs)
}

func validateServerHost(path, host string) error {
	if strings.TrimSpace(host) == "" {
		return fmt.Errorf("%s: must not be empty", path)
	}
	if strings.ContainsAny(host, "/ \t") {
		return fmt.Errorf("%s: %q is a host name, not a URL", path, host)
	}
	if strings.Contains(host, "://") {
		return fmt.Errorf("%s: %q is a host name, not a URL", path, host)
	}

	return nil
}

func validatePort(path string, port int) error {
	if port < 1 || port > 65535 {
		return fmt.Errorf("%s: port %d out of range 1-65535", path, port)
	}

	return nil
}

// validateSecurity accepts tls and starttls anywhere, and "none" only when the
// host is loopback and the resolved dev flag is set (§4).
func (c Config) validateSecurity(path string, mode SecurityMode, host string) error {
	switch mode {
	case SecurityTLS, SecuritySTARTTLS:
		return nil
	case SecurityNone:
		if c.dev && isLoopback(host) {
			return nil
		}

		return fmt.Errorf("%s: plaintext is not offered; use \"tls\" or \"starttls\"", path)
	default:
		return fmt.Errorf("%s: must be \"tls\" or \"starttls\"", path)
	}
}

func (c Config) validateLimits() error {
	var errs []error

	fields := []struct {
		path  string
		value int
	}{
		{"limits.attachment_mb", c.Limits.AttachmentMB},
		{"limits.draft_autosave_mb", c.Limits.DraftAutosaveMB},
		{"limits.session_days", c.Limits.SessionDays},
		{"limits.session_idle_hours", c.Limits.SessionIdleHours},
		{"limits.cache_idle_days", c.Limits.CacheIdleDays},
		{"limits.body_days", c.Limits.BodyDays},
		{"limits.body_disk_mb", c.Limits.BodyDiskMB},
	}

	for _, f := range fields {
		if f.value <= 0 {
			errs = append(errs, fmt.Errorf("%s: must be positive", f.path))
		}
	}

	return joinValidationErrors(errs)
}

func (c Config) validateImageRedirectHops() error {
	switch {
	case c.Limits.ImageRedirectHops < 0:
		return fmt.Errorf("limits.image_redirect_hops: must not be negative")
	case c.Limits.ImageRedirectHops > maxImageRedirectHops:
		return fmt.Errorf("limits.image_redirect_hops: must not exceed %d", maxImageRedirectHops)
	}

	return nil
}

func (c Config) validateTrustedProxies() error {
	var errs []error

	for _, p := range c.HTTP.TrustedProxies {
		if _, err := netip.ParseAddr(p); err == nil {
			continue
		}
		if _, err := netip.ParsePrefix(p); err == nil {
			continue
		}

		errs = append(errs, fmt.Errorf(
			"http.trusted_proxies: %q is not an IP or CIDR (write 127.0.0.1 for localhost)", p))
	}

	return joinValidationErrors(errs)
}

func (c Config) validateCustomServers() error {
	var errs []error

	for _, port := range c.CustomServers.AllowedPorts {
		if port < 1 || port > 65535 {
			errs = append(errs, fmt.Errorf(
				"custom_servers.allowed_ports: port %d out of range 1-65535", port))
		}
	}

	for _, host := range c.CustomServers.AllowedHosts {
		if _, err := filepath.Match(host, ""); err != nil {
			errs = append(errs, fmt.Errorf(
				"custom_servers.allowed_hosts: %q is not a valid glob", host))
		}
	}

	return joinValidationErrors(errs)
}

func (c Config) validateMigration() error {
	var errs []error

	for i, m := range c.UserMigration {
		if err := validateHostPort("user_migration.from", m.From); err != nil {
			errs = append(errs, fmt.Errorf("entry %d: %w", i, err))
		}
		if err := validateHostPort("user_migration.to", m.To); err != nil {
			errs = append(errs, fmt.Errorf("entry %d: %w", i, err))
		}
		if m.From != "" && m.From == m.To {
			errs = append(errs, fmt.Errorf(
				"user_migration: entry %d has from == to (%q)", i, m.From))
		}
	}

	return joinValidationErrors(errs)
}

func validateHostPort(path, addr string) error {
	host, port, err := splitHostPort(addr)
	if err != nil {
		return fmt.Errorf("%s: %w", path, err)
	}
	if host == "" {
		return fmt.Errorf("%s: missing host", path)
	}
	if port < 1 || port > 65535 {
		return fmt.Errorf("%s: port %d out of range 1-65535", path, port)
	}

	return nil
}

// Warnings recomputes the non-fatal warnings: a non-HTTPS public URL, and a
// plaintext mail connection accepted in dev mode. It is pure, so calling it
// twice is cheap and idempotent; Validate and Warnings share the same
// predicates so they cannot disagree.
func (c Config) Warnings() []string {
	var warnings []string

	if u, err := c.URL(); err == nil && u.Scheme != "https" {
		warnings = append(warnings, "public_url is not HTTPS; production requires HTTPS behind a proxy")
	}

	if c.dev {
		if c.IMAP.Security == SecurityNone {
			warnings = append(warnings, "imap.security is none: plaintext connection (dev only)")
		}
		if c.SMTP.Security == SecurityNone {
			warnings = append(warnings, "smtp.security is none: plaintext connection (dev only)")
		}
	}

	return warnings
}

// isLoopback reports whether host is a loopback IP or "localhost".
func isLoopback(host string) bool {
	if host == "localhost" {
		return true
	}

	addr, err := netip.ParseAddr(host)
	if err != nil {
		return false
	}

	return addr.IsLoopback()
}

// splitHostPort splits "host:port" or ":port", accepting bracketed IPv6. It
// avoids net.SplitHostPort because the net import is lint-forbidden here.
func splitHostPort(addr string) (string, int, error) {
	if addr == "" {
		return "", 0, fmt.Errorf("must not be empty")
	}

	var host, portStr string

	if strings.HasPrefix(addr, "[") {
		// Bracketed IPv6 literal: [::1]:8080 or [::1].
		end := strings.Index(addr, "]")
		if end < 0 {
			return "", 0, fmt.Errorf("%q is not host:port", addr)
		}
		host = addr[1:end]
		rest := addr[end+1:]
		if rest == "" {
			return "", 0, fmt.Errorf("%q has no port", addr)
		}
		if !strings.HasPrefix(rest, ":") {
			return "", 0, fmt.Errorf("%q is not host:port", addr)
		}
		portStr = rest[1:]
	} else {
		idx := strings.LastIndex(addr, ":")
		if idx < 0 {
			return "", 0, fmt.Errorf("%q is not host:port", addr)
		}
		host = addr[:idx]
		portStr = addr[idx+1:]
	}

	if portStr == "" {
		return "", 0, fmt.Errorf("%q has no port", addr)
	}

	port, err := strconv.Atoi(portStr)
	if err != nil {
		return "", 0, fmt.Errorf("%q has an invalid port", addr)
	}

	return host, port, nil
}
