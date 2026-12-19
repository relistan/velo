// Package searchtest provides the golden directory helper for internal/search
// tests, so goldens live under testdata/search next to the other packages'
// (TESTING §6.2).
package searchtest

import (
	"path/filepath"
	"runtime"
)

// GoldensDir returns the search golden directory (testdata/search).
func GoldensDir() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "search")
}
