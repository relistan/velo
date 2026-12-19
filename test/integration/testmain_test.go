//go:build integration

package integration

import (
	"fmt"
	"os"
	"os/exec"
	"path/filepath"
	"runtime"
	"sync"
	"testing"

	"go.uber.org/goleak"
)

func TestMain(m *testing.M) {
	code := m.Run()

	if veloBuild.dir != "" {
		_ = os.RemoveAll(veloBuild.dir)
	}

	// Listener accept loops and per-connection handlers are all joined in the
	// servers' Close, so a lingering goroutine here is a real leak. goleak.Find
	// is VerifyTestMain's check without its internal os.Exit, so the temp build
	// dir can be cleaned first.
	if err := goleak.Find(); err != nil {
		fmt.Fprintln(os.Stderr, err)
		os.Exit(1)
	}

	os.Exit(code)
}

// veloBuild holds the child binary built once for the whole-process serve tests
// (plan-review note 2). `go build` of cmd/velo can exceed a single test's 5 s
// budget on a cold cache, so it is built exactly once and shared read-only.
type veloBuildType struct {
	once sync.Once
	dir  string
	path string
	err  error
}

//nolint:gochecknoglobals // built once, shared immutably by the serve tests
var veloBuild veloBuildType

// repoRoot returns the repository root from this file's location, so the
// overlay's repo-root-relative Replace keys resolve (plan-review note 1).
func repoRoot(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("repoRoot: cannot locate test file")
	}

	// file is <root>/test/integration/testmain_test.go.
	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}

// buildVelo builds cmd/velo once with an overlay that maps committed fixtures
// under testdata/serve/ over web/dist/*. `go:embed` honours overlay Replace, so
// the child serves the fixtures without a built web/dist and without mutating
// the working tree (plan §5).
func buildVelo(t *testing.T) string {
	t.Helper()

	veloBuild.once.Do(func() {
		dir, err := os.MkdirTemp("", "velo-serve-build-")
		if err != nil {
			veloBuild.err = err

			return
		}

		veloBuild.dir = dir
		veloBuild.path = filepath.Join(dir, "velo")

		overlayPath := filepath.Join(dir, "overlay.json")
		overlay := `{
  "Replace": {
    "web/dist/index.html": "testdata/serve/index.html",
    "web/dist/assets/fixture.js": "testdata/serve/fixture.js"
  }
}`
		if err := os.WriteFile(overlayPath, []byte(overlay), 0o600); err != nil {
			veloBuild.err = err

			return
		}

		cmd := exec.Command("go", "build", "-overlay", overlayPath, "-o", veloBuild.path, "./cmd/velo")
		cmd.Dir = repoRoot(t)

		out, err := cmd.CombinedOutput()
		if err != nil {
			veloBuild.err = fmt.Errorf("go build: %w\n%s", err, out)

			return
		}
	})

	if veloBuild.err != nil {
		t.Fatalf("build velo: %v", veloBuild.err)
	}

	return veloBuild.path
}
