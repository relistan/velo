package main

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
)

// Exit codes are an explicit outcome contract with the Makefile: a real
// failure must never be confused with a performance failure, so CI can allow
// only the latter. Exit code 2 means a speed budget was exceeded; it never
// means a test or build failed.
const (
	exitGreen     = 0
	exitTestFail  = 1 // failed test or build failure
	exitBudget    = 2 // per-test or whole-tier speed budget exceeded
	exitNoResults = 3 // no test events at all (wrong command, empty stream, timeout)
)

// run reads the `go test -json` stream from stdin line by line, writes its
// report to out and diagnostics to errOut, and returns the process exit code.
func run(stdin io.Reader, out, errOut io.Writer, opts Options) int {
	if opts.Top <= 0 {
		opts.Top = 10
	}

	agg := newAggregate()
	scanner := bufio.NewScanner(stdin)
	// Long lines (a build error with a big message) need room.
	scanner.Buffer(make([]byte, 0, 64*1024), 4*1024*1024)

	for scanner.Scan() {
		line := scanner.Bytes()
		if len(strings.TrimSpace(string(line))) == 0 {
			continue
		}

		var ev testEvent
		if err := json.Unmarshal(line, &ev); err != nil {
			// A non-JSON line (a warning, or compiler output) is forwarded to
			// stderr and does not abort the run.
			println(errOut, string(line))

			continue
		}

		agg.add(ev)
	}

	// A build failure or an empty run has no timing worth summarizing.
	if len(agg.buildFails) > 0 || len(agg.results) == 0 {
		if agg.failed() {
			reportFailures(out, agg)

			return exitTestFail
		}

		println(out, "testbudget: no test events seen (wrong command, empty stream, or go test timed out)")

		return exitNoResults
	}

	total := agg.tierTotal()
	report(out, opts, agg.results, total)

	overBudget := total > opts.Budget
	if overBudget {
		printf(out, "tier exceeded budget: %s > %s\n", roundDuration(total), opts.Budget)
	}

	overFail := false
	for _, r := range agg.results {
		if r.elapsed > opts.Fail {
			overFail = true
			printf(out, "test over %s: %s/%s took %s\n", opts.Fail, r.pkg, r.name, roundDuration(r.elapsed))
		}
	}

	reportFailures(out, agg)

	switch {
	case agg.failed():
		return exitTestFail
	case overBudget || overFail:
		return exitBudget
	default:
		return exitGreen
	}
}
