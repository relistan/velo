//go:build perf

package perf

import (
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strconv"
	"testing"
	"time"
)

// The §15.10 app-shell bundle budget is measured and enforced by the project's
// own Vite plugin (web/tools/bundle-size) on every build. The perf tier reuses
// that measurement rather than reimplementing gzip: it runs a build into a
// throwaway outDir and parses the plugin's report line, so there is exactly one
// gzip implementation and one budget constant (TESTING §2.5 "reuse").

// reportRe matches the plugin's line: "app-shell JS: 42.3 KB gzipped (budget 150 KB)".
var reportRe = regexp.MustCompile(`app-shell JS:\s*([0-9.]+) KB gzipped \(budget ([0-9]+) KB\)`)

// budgetErrorRe matches the plugin's own failure message when the size line is
// over budget. A different Vite failure must stay a real build failure.
var budgetErrorRe = regexp.MustCompile(`app-shell JavaScript is [0-9.]+ KB gzipped, over the [0-9]+ KB budget`)

// TestAppShellBundleBudget builds the SPA into a temp dir and asserts the
// plugin's reported app-shell size is under budget.
func TestAppShellBundleBudget(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	root := repoRoot(t)
	web := filepath.Join(root, "web")

	if _, err := os.Stat(filepath.Join(web, "node_modules")); err != nil {
		t.Skipf("web/node_modules missing (%v); run make web first", err)
	}

	outDir := t.TempDir()

	// A dedicated outDir keeps the real web/dist (and its committed .gitkeep)
	// untouched, so a perf run never mutates the working tree.
	cmd := exec.Command("npx", "vite", "build", "--outDir", outDir, "--emptyOutDir")
	cmd.Dir = web
	cmd.Env = append(os.Environ(), "CI=1") //nolint:forbidigo // passes the caller env to the build subprocess

	done := make(chan struct{})

	var out []byte

	var err error

	go func() {
		out, err = cmd.CombinedOutput()
		close(done)
	}()

	select {
	case <-done:
	case <-time.After(120 * time.Second):
		_ = cmd.Process.Kill()
		t.Fatal("vite build timed out after 120s")
	}

	m := reportRe.FindSubmatch(out)
	if m == nil {
		if err != nil {
			t.Fatalf("vite build: %v\n%s", err, out)
		}

		t.Fatalf("bundle-size report line not found in vite output:\n%s", out)
	}

	totalKB, _ := strconv.ParseFloat(string(m[1]), 64)
	budgetKB, _ := strconv.Atoi(string(m[2]))

	t.Logf("app-shell JS: %.1f KB gzipped (budget %d KB)", totalKB, budgetKB)

	if float64(totalKB) > float64(budgetKB) {
		if err != nil && !budgetErrorRe.Match(out) {
			t.Fatalf("vite build: %v\n%s", err, out)
		}

		recordBudgetBreach(t, "app-shell JS %.1f KB over the %d KB budget", totalKB, budgetKB)

		return
	}

	if err != nil {
		t.Fatalf("vite build: %v\n%s", err, out)
	}
}
