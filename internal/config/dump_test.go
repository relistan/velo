package config

import (
	"log/slog"
	"strings"
	"testing"

	"velo/internal/testsupport"
)

// dumpFixture is a synthetic struct with secret-named fields so masking can be
// proven without a real Config carrying secrets.
type dumpFixture struct {
	Ordinary     string
	Password     string
	SessionToken string
	DataDir      string
}

func TestLogStartupMasksSecrets(t *testing.T) {
	t.Parallel()

	h := testsupport.NewRecordingHandler()
	logger := slog.New(h)

	fixture := dumpFixture{
		Ordinary:     "ordinary-value",
		Password:     "canary-password-value",
		SessionToken: "canary-token-value",
		DataDir:      "/var/lib/velo",
	}

	dump(logger, "Test configuration", fixture)

	text := h.Text()
	if strings.Contains(text, "canary-password-value") {
		t.Error("password canary leaked into the log")
	}
	if strings.Contains(text, "canary-token-value") {
		t.Error("token canary leaked into the log")
	}
	if !strings.Contains(text, "ordinary-value") {
		t.Errorf("ordinary value missing from log: %q", text)
	}

	for _, e := range h.Entries() {
		if e.Level != slog.LevelInfo {
			t.Errorf("entry at level %v, want Info", e.Level)
		}
	}
}

func TestLogStartupShowsEffectiveConfig(t *testing.T) {
	t.Parallel()

	c, err := Load("testdata/minimal.toml", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	h := testsupport.NewRecordingHandler()
	c.LogStartup(slog.New(h))

	text := h.Text()
	if !strings.Contains(text, c.DataDir) {
		t.Errorf("dump missing data_dir %q: %q", c.DataDir, text)
	}
	if !strings.Contains(text, c.IMAP.Host) {
		t.Errorf("dump missing imap host %q: %q", c.IMAP.Host, text)
	}
	if strings.Contains(text, "(masked)") {
		t.Errorf("Config has no secret-named fields, so nothing should be masked: %q", text)
	}
}

func TestMaskFunction(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name   string
		field  string
		masked bool
	}{
		{"Password", "Password", true},
		{"SMTPPassword", "SMTPPassword", true},
		{"secret", "secret", true},
		{"SessionToken", "SessionToken", true},
		{"DataDir", "DataDir", false},
		{"Key", "Key", false},
		{"CAFile", "CAFile", false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := mask(tt.field, nil)
			if tt.masked && got == nil {
				t.Errorf("mask(%q) = nil, want masked", tt.field)
			}
			if !tt.masked && got != nil {
				t.Errorf("mask(%q) = %q, want nil", tt.field, *got)
			}
		})
	}
}
