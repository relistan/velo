//go:build perf

package perf

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// budgetMarkerEnv names the file make test-perf uses to distinguish a
// performance-budget breach (exit 2) from a real test failure (exit 1).
const budgetMarkerEnv = "VELO_PERF_BUDGET_FILE"

// recordBudgetBreach records a performance-budget breach and returns instead of
// failing the test, so make test-perf can report exit 2. A direct `go test
// -tags perf` run has no marker file and no exit-2 channel, so it still fails
// the test.
func recordBudgetBreach(t *testing.T, format string, args ...any) {
	t.Helper()

	msg := fmt.Sprintf(format, args...)
	path := os.Getenv(budgetMarkerEnv) //nolint:forbidigo // perf tier knob
	if path == "" {
		t.Error(msg)

		return
	}

	t.Logf("budget exceeded: %s", msg)

	if err := appendBudgetBreach(path, msg); err != nil {
		t.Fatalf("record budget breach: %v", err)
	}
}

// appendBudgetBreach appends one breach line to path.
func appendBudgetBreach(path, msg string) error {
	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		return err
	}

	defer func() { _ = file.Close() }()

	_, err = fmt.Fprintln(file, msg)

	return err
}

func TestAppendBudgetBreach(t *testing.T) {
	t.Parallel()

	path := filepath.Join(t.TempDir(), "budget")
	if err := appendBudgetBreach(path, "list page p95=100ms budget=50ms"); err != nil {
		t.Fatalf("appendBudgetBreach: %v", err)
	}

	if err := appendBudgetBreach(path, "local search p95=500ms budget=300ms"); err != nil {
		t.Fatalf("appendBudgetBreach: %v", err)
	}

	data, err := os.ReadFile(path)
	if err != nil {
		t.Fatalf("ReadFile: %v", err)
	}

	lines := strings.Split(strings.TrimSpace(string(data)), "\n")
	if len(lines) != 2 {
		t.Fatalf("budget lines = %d, want 2:\n%s", len(lines), data)
	}

	if !strings.Contains(lines[0], "list page") || !strings.Contains(lines[1], "local search") {
		t.Errorf("unexpected budget lines: %q", lines)
	}
}
