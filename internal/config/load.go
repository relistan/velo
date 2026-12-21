package config

import (
	"errors"
	"fmt"
	"os"
	"sort"
	"strconv"
	"strings"

	"github.com/BurntSushi/toml"
)

// Load reads the TOML file at path (an empty path means "no file"), decodes it
// over defaults(), applies VELO_* overrides from env, normalizes, then
// validates.
//
// It performs no I/O besides reading path and reads no process state: env is
// the caller's map, so tests never touch the real environment (TESTING.md
// §4.3).
func Load(path string, env map[string]string) (*Config, error) {
	var data []byte

	if path != "" {
		var err error

		data, err = os.ReadFile(path)
		if err != nil {
			return nil, fmt.Errorf("read config %s: %w", path, err)
		}
	}

	return Decode(data, path, env)
}

// Decode is the pure core of Load (no I/O at all), for tests and for cmd/velo's
// future use. filename is used only in parse-error messages.
func Decode(data []byte, filename string, env map[string]string) (*Config, error) {
	c := defaults()

	md, err := toml.Decode(string(data), &c)
	if err != nil {
		return nil, fmt.Errorf("%s: %w", filename, err)
	}

	if undecoded := md.Undecoded(); len(undecoded) > 0 {
		keys := make([]string, len(undecoded))
		for i, key := range undecoded {
			keys[i] = key.String()
		}
		sort.Strings(keys)
		return nil, fmt.Errorf("unknown configuration key(s): %s", strings.Join(keys, ", "))
	}

	c.dev = env["VELO_DEV"] == "1"

	if err := applyEnv(&c, env); err != nil {
		return nil, err
	}

	c.normalize()

	if err := c.Validate(); err != nil {
		return nil, err
	}

	return &c, nil
}

// applyEnv applies the VELO_* overrides in env, iterating its keys in sorted
// order so the result (and any error order) is deterministic.
func applyEnv(c *Config, env map[string]string) error {
	keys := make([]string, 0, len(env))
	for k := range env {
		keys = append(keys, k)
	}
	sort.Strings(keys)

	for _, name := range keys {
		if name == "VELO_DEV" {
			continue
		}
		if !strings.HasPrefix(name, "VELO_") {
			continue
		}
		if err := setEnv(c, name, env[name]); err != nil {
			return err
		}
	}

	return nil
}

// setEnv applies one override, or returns an error naming the variable. The
// switch's case labels are the supported-overrides list; supportedEnv returns
// the same names for the unknown-variable error message.
func setEnv(c *Config, name, value string) error {
	switch name {
	case "VELO_LISTEN":
		c.Listen = value
	case "VELO_PUBLIC_URL":
		c.PublicURL = value
	case "VELO_DATA_DIR":
		c.DataDir = value
	case "VELO_TLS_ACME_DOMAIN":
		c.TLS.ACMEDomain = value
	case "VELO_TLS_CERT":
		c.TLS.Cert = value
	case "VELO_TLS_KEY":
		c.TLS.Key = value
	case "VELO_HTTP_TRUSTED_PROXIES":
		v, err := parseCSV(name, value)
		if err != nil {
			return err
		}
		c.HTTP.TrustedProxies = v
	case "VELO_IMAP_HOST":
		c.IMAP.Host = value
	case "VELO_IMAP_PORT":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.IMAP.Port = v
	case "VELO_IMAP_SECURITY":
		c.IMAP.Security = SecurityMode(value)
	case "VELO_SMTP_HOST":
		c.SMTP.Host = value
	case "VELO_SMTP_PORT":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.SMTP.Port = v
	case "VELO_SMTP_SECURITY":
		c.SMTP.Security = SecurityMode(value)
	case "VELO_SMTP_AUTH":
		v, err := parseBool(name, value)
		if err != nil {
			return err
		}
		c.SMTP.Auth = v
	case "VELO_SMTP_SAVES_SENT":
		c.SMTP.SavesSent = SavesSent(value)
	case "VELO_CUSTOM_SERVERS_ALLOW":
		v, err := parseBool(name, value)
		if err != nil {
			return err
		}
		c.CustomServers.Allow = v
	case "VELO_CUSTOM_SERVERS_ALLOWED_HOSTS":
		v, err := parseCSV(name, value)
		if err != nil {
			return err
		}
		c.CustomServers.AllowedHosts = v
	case "VELO_CUSTOM_SERVERS_ALLOWED_PORTS":
		v, err := parseIntCSV(name, value)
		if err != nil {
			return err
		}
		c.CustomServers.AllowedPorts = v
	case "VELO_CUSTOM_SERVERS_ALLOW_PRIVATE_NETWORKS":
		v, err := parseBool(name, value)
		if err != nil {
			return err
		}
		c.CustomServers.AllowPrivateNetworks = v
	case "VELO_LIMITS_ATTACHMENT_MB":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.AttachmentMB = v
	case "VELO_LIMITS_DRAFT_AUTOSAVE_MB":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.DraftAutosaveMB = v
	case "VELO_LIMITS_SESSION_DAYS":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.SessionDays = v
	case "VELO_LIMITS_SESSION_IDLE_HOURS":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.SessionIdleHours = v
	case "VELO_LIMITS_CACHE_IDLE_DAYS":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.CacheIdleDays = v
	case "VELO_LIMITS_BODY_DAYS":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.BodyDays = v
	case "VELO_LIMITS_BODY_DISK_MB":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.BodyDiskMB = v
	case "VELO_LIMITS_IMAGE_REDIRECT_HOPS":
		v, err := parseInt(name, value)
		if err != nil {
			return err
		}
		c.Limits.ImageRedirectHops = v
	case "VELO_TLS_TRUST_CA_FILE":
		c.TLSTrust.CAFile = value
	default:
		return fmt.Errorf("unknown environment override %s (supported: %s)", name, strings.Join(supportedEnv(), ", "))
	}

	return nil
}

// supportedEnv returns every accepted VELO_* override name, in the same set as
// setEnv's switch. It is a function, not a package-level table, to satisfy
// gochecknoglobals.
func supportedEnv() []string {
	return []string{
		"VELO_LISTEN",
		"VELO_PUBLIC_URL",
		"VELO_DATA_DIR",
		"VELO_TLS_ACME_DOMAIN",
		"VELO_TLS_CERT",
		"VELO_TLS_KEY",
		"VELO_HTTP_TRUSTED_PROXIES",
		"VELO_IMAP_HOST",
		"VELO_IMAP_PORT",
		"VELO_IMAP_SECURITY",
		"VELO_SMTP_HOST",
		"VELO_SMTP_PORT",
		"VELO_SMTP_SECURITY",
		"VELO_SMTP_AUTH",
		"VELO_SMTP_SAVES_SENT",
		"VELO_CUSTOM_SERVERS_ALLOW",
		"VELO_CUSTOM_SERVERS_ALLOWED_HOSTS",
		"VELO_CUSTOM_SERVERS_ALLOWED_PORTS",
		"VELO_CUSTOM_SERVERS_ALLOW_PRIVATE_NETWORKS",
		"VELO_LIMITS_ATTACHMENT_MB",
		"VELO_LIMITS_DRAFT_AUTOSAVE_MB",
		"VELO_LIMITS_SESSION_DAYS",
		"VELO_LIMITS_SESSION_IDLE_HOURS",
		"VELO_LIMITS_CACHE_IDLE_DAYS",
		"VELO_LIMITS_BODY_DAYS",
		"VELO_LIMITS_BODY_DISK_MB",
		"VELO_LIMITS_IMAGE_REDIRECT_HOPS",
		"VELO_TLS_TRUST_CA_FILE",
	}
}

func parseInt(name, value string) (int, error) {
	v, err := strconv.Atoi(value)
	if err != nil {
		return 0, fmt.Errorf("%s: invalid integer %q", name, value)
	}

	return v, nil
}

func parseBool(name, value string) (bool, error) {
	v, err := strconv.ParseBool(value)
	if err != nil {
		return false, fmt.Errorf("%s: invalid boolean %q", name, value)
	}

	return v, nil
}

// parseCSV splits a comma-separated value, rejecting empty elements.
func parseCSV(name, value string) ([]string, error) {
	parts := strings.Split(value, ",")
	out := make([]string, 0, len(parts))

	for _, p := range parts {
		trimmed := strings.TrimSpace(p)
		if trimmed == "" {
			return nil, fmt.Errorf("%s: empty element in %q", name, value)
		}
		out = append(out, trimmed)
	}

	return out, nil
}

// parseIntCSV splits a comma-separated list of integers, rejecting empty or
// malformed elements.
func parseIntCSV(name, value string) ([]int, error) {
	parts, err := parseCSV(name, value)
	if err != nil {
		return nil, err
	}

	out := make([]int, 0, len(parts))
	for _, p := range parts {
		v, convErr := strconv.Atoi(p)
		if convErr != nil {
			return nil, fmt.Errorf("%s: invalid integer %q", name, p)
		}
		out = append(out, v)
	}

	return out, nil
}

// joinValidationErrors joins validation problems into one error, preserving
// order. It exists so validate.go reads clearly.
func joinValidationErrors(errs []error) error {
	if len(errs) == 0 {
		return nil
	}

	return errors.Join(errs...)
}
