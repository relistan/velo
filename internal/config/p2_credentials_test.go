package config

import (
	"log/slog"
	"strings"
	"testing"

	"velo/internal/testsupport"
)

// TestP2NoCredentialCanaryInConfigLog is the standing P2 test for this package
// (TESTING.md §8.2): a secret planted in a config-shaped struct must never
// appear in the startup dump. Later items (vault 004, sign-in 005) extend this
// same file with their own canaries rather than reinventing the check.
func TestP2NoCredentialCanaryInConfigLog(t *testing.T) {
	t.Parallel()

	const (
		passwordCanary = "P2-CANARY-password-do-not-log"
		tokenCanary    = "P2-CANARY-token-do-not-log"
	)

	type secretShape struct {
		User         string
		Password     string
		APIToken     string
		DataDir      string
		OrdinaryNote string
	}

	h := testsupport.NewRecordingHandler()
	logger := slog.New(h)

	dump(logger, "P2 configuration", secretShape{
		User:         "alice@example.com",
		Password:     passwordCanary,
		APIToken:     tokenCanary,
		DataDir:      "/var/lib/velo",
		OrdinaryNote: "visible",
	})

	text := h.Text()
	if strings.Contains(text, passwordCanary) {
		t.Errorf("P2: password canary present in config log: %q", text)
	}
	if strings.Contains(text, tokenCanary) {
		t.Errorf("P2: token canary present in config log: %q", text)
	}
	if !strings.Contains(text, "visible") {
		t.Errorf("P2: ordinary field missing; masking is over-broad: %q", text)
	}
}
