package api

import (
	"flag"
	"runtime"
	"strconv"
	"testing"

	"go.uber.org/goleak"
)

// maxParallelTests caps how many of this package's tests run at once. Nearly
// every test here seeds a real SQLite cache and drives requests that open
// read-only handles, and under -race each of those opens (a schema read) and
// ingests is CPU-bound, not waiting on anything. Running one test per core
// (go test's default, GOMAXPROCS) therefore adds no throughput: the whole
// package finishes in the same wall time at 4 as at 14, but every test's own
// elapsed time stretches by the oversubscription (a 100ms test measured over
// 1s once `make test` also runs the other packages and vitest, velo-e49). A
// small cap keeps each test close to its CPU time, so the per-test budget in
// tools/testbudget measures the test and not the machine's load.
const maxParallelTests = 4

func TestMain(m *testing.M) {
	flag.Parse()
	capParallelism()

	goleak.VerifyTestMain(m)
}

// capParallelism lowers go test's -parallel default to maxParallelTests. An
// explicit -parallel on the command line always wins, so a developer can still
// raise or lower it.
func capParallelism() {
	explicit := false

	flag.Visit(func(f *flag.Flag) {
		if f.Name == "test.parallel" {
			explicit = true
		}
	})

	if explicit || runtime.GOMAXPROCS(0) <= maxParallelTests {
		return
	}

	// The flag is registered by the testing package; Set only fails on a
	// malformed value, and ours is a plain integer.
	_ = flag.Set("test.parallel", strconv.Itoa(maxParallelTests))
}
