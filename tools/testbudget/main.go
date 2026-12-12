// Command testbudget reads a `go test -json` stream on stdin and enforces the
// unit-tier speed budgets from TESTING.md §11.3: it reports the tier total, the
// slowest tests, flags tests over the slow threshold, and fails the run when a
// test exceeds the per-test failure threshold, the tier exceeds its budget, a
// test failed, or the build failed.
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
