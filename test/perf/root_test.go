//go:build perf

package perf

import (
	"path/filepath"
	"runtime"
	"testing"
)

// repoRoot locates the repository root from this file, so web/dist resolves
// regardless of the test's working directory.
func repoRoot(t *testing.T) string {
	t.Helper()

	_, file, _, ok := runtime.Caller(0)
	if !ok {
		t.Fatal("cannot locate perf test file")
	}

	return filepath.Dir(filepath.Dir(filepath.Dir(file)))
}
