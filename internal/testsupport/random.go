package testsupport

import (
	"hash/fnv"
	"math/rand"
)

// TB is the slice of testing.TB that testsupport needs. Taking the interface
// rather than *testing.T (and not importing "testing") keeps this a plain
// library package: no test-flag registration leaks into anything that imports
// it.
type TB interface {
	Helper()
	Name() string
	Logf(format string, args ...any)
}

// Random returns a *rand.Rand seeded deterministically from the test name, and
// logs the seed so a failure reproduces with -run and the same name.
//
// math/rand is allowed in this package only (TESTING.md §11.5).
func Random(t TB) *rand.Rand {
	t.Helper()

	h := fnv.New64a()
	_, _ = h.Write([]byte(t.Name()))
	seed := int64(h.Sum64()) //nolint:gosec // deterministic per-test seed, not a secret

	t.Logf("testsupport.Random: seed=%d for %q", seed, t.Name())

	return rand.New(rand.NewSource(seed)) //nolint:gosec // deterministic test source
}
