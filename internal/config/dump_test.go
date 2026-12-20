package config

import (
	"bytes"
	"errors"
	"strings"
	"testing"
)

// dumpFixture is a synthetic struct with secret-named fields so masking can be
// proven without a real Config carrying secrets.
type dumpFixture struct {
	Ordinary     string
	Password     string
	SessionToken string
	DataDir      string
}

// failWriter fails every write, to prove dump surfaces the error.
type failWriter struct{ err error }

func (f failWriter) Write([]byte) (int, error) { return 0, f.err }

func TestPrintStartupMasksSecrets(t *testing.T) {
	t.Parallel()

	var out bytes.Buffer

	fixture := dumpFixture{
		Ordinary:     "ordinary-value",
		Password:     "canary-password-value",
		SessionToken: "canary-token-value",
		DataDir:      "/var/lib/velo",
	}

	if err := dump(&out, "Test configuration", fixture); err != nil {
		t.Fatalf("dump: %v", err)
	}

	text := out.String()
	if strings.Contains(text, "canary-password-value") {
		t.Error("password canary leaked into the dump")
	}
	if strings.Contains(text, "canary-token-value") {
		t.Error("token canary leaked into the dump")
	}
	if !strings.Contains(text, "ordinary-value") {
		t.Errorf("ordinary value missing from dump: %q", text)
	}
	if got := strings.Count(text, "(masked)"); got != 2 {
		t.Errorf("(masked) appears %d times, want 2: %q", got, text)
	}
}

// TestPrintStartupIsPlainMultiLineText proves the dump is a readable block, one
// field per line, with no JSON wrapper around any line (the slog log is a
// separate stream).
func TestPrintStartupIsPlainMultiLineText(t *testing.T) {
	t.Parallel()

	c, err := Load("testdata/minimal.toml", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var out bytes.Buffer
	if err := c.PrintStartup(&out); err != nil {
		t.Fatalf("PrintStartup: %v", err)
	}

	text := out.String()
	if !strings.HasSuffix(text, "\n") {
		t.Errorf("dump does not end with a newline: %q", text)
	}

	lines := strings.Split(strings.TrimSuffix(text, "\n"), "\n")
	if len(lines) < 5 {
		t.Fatalf("dump has %d lines, want a multi-line block: %q", len(lines), text)
	}

	if !strings.HasPrefix(lines[0], "Velo configuration ") {
		t.Errorf("first line = %q, want the label header", lines[0])
	}

	for _, line := range lines {
		if strings.HasPrefix(line, "{") || strings.Contains(line, `"msg"`) || strings.Contains(line, `"level"`) {
			t.Errorf("line looks like a JSON log record: %q", line)
		}
	}
}

func TestPrintStartupShowsEffectiveConfig(t *testing.T) {
	t.Parallel()

	c, err := Load("testdata/minimal.toml", nil)
	if err != nil {
		t.Fatalf("Load: %v", err)
	}

	var out bytes.Buffer
	if err := c.PrintStartup(&out); err != nil {
		t.Fatalf("PrintStartup: %v", err)
	}

	text := out.String()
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

func TestPrintStartupReportsWriteError(t *testing.T) {
	t.Parallel()

	want := errors.New("disk full")

	err := dump(failWriter{err: want}, "Test configuration", dumpFixture{})
	if !errors.Is(err, want) {
		t.Errorf("dump error = %v, want %v", err, want)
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
