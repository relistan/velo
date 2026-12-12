package main

import (
	"bufio"
	"encoding/json"
	"io"
	"strings"
)

// run reads the `go test -json` stream from stdin line by line, writes its
// report to out and diagnostics to errOut, and returns the process exit code.
//
// Exit codes: 0 green; 1 a slow test, over-budget tier, failed test or build
// failure; 2 no test events at all (wrong command, empty stream, or go test
// killed by its own -timeout).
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

	// Build failures are reported before anything else: there are no test
	// events to summarize.
	if len(agg.buildFails) > 0 {
		_, _ = io.WriteString(out, agg.buildOutput.String())
		for _, pkg := range agg.buildFails {
			printf(out, "build failed in %s\n", pkg)
		}

		return 1
	}

	if !agg.sawEvent || len(agg.results) == 0 {
		println(out, "testbudget: no test events seen (wrong command, empty stream, or go test timed out)")

		return 2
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

	if len(agg.failures) > 0 {
		printf(out, "failing tests: %s\n", strings.Join(agg.failures, ", "))

		return 1
	}

	if overBudget || overFail {
		return 1
	}

	return 0
}
