// Command testbudget reads a `go test -json` stream on stdin and enforces the
// unit-tier speed budgets from TESTING.md §11.3: it reports the tier total, the
// slowest tests, and flags tests over the slow threshold.
//
// Exit codes: 0 green; 1 a failed test, package failure, or build failure; 2 a
// per-test or whole-tier speed-budget breach; 3 no test events seen.
package main

import (
	"flag"
	"os"
	"time"
)

func main() {
	budget := flag.Duration("budget", 60*time.Second, "whole-tier time budget")
	slow := flag.Duration("slow", 100*time.Millisecond, "threshold to flag a slow test")
	fail := flag.Duration("fail", time.Second, "per-test time that fails the run")
	top := flag.Int("top", 10, "number of slowest tests to report")
	flag.Parse()

	opts := Options{Budget: *budget, Slow: *slow, Fail: *fail, Top: *top}
	os.Exit(run(os.Stdin, os.Stdout, os.Stderr, opts))
}
