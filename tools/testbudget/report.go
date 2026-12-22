package main

import (
	"fmt"
	"io"
	"sort"
	"strings"
	"time"
)

// Options are the budget checker's thresholds.
type Options struct {
	Budget time.Duration // whole tier, default 60s
	Slow   time.Duration // report threshold, default 100ms
	Fail   time.Duration // per-test failure threshold, default 1s
	Top    int           // number of slowest tests to report, default 10
}

// testEvent is the subset of a `go test -json` event the checker reads.
type testEvent struct {
	Action     string
	Package    string
	Test       string
	Elapsed    float64
	Time       time.Time
	Output     string
	ImportPath string
}

// testResult is one test's aggregated timing.
type testResult struct {
	name    string
	pkg     string
	elapsed time.Duration
	action  string // pass | fail | skip
}

// aggregate accumulates events into a summary.
type aggregate struct {
	results     []testResult
	failures    []string
	pkgFailures []string
	pkgElapsed  map[string]time.Duration
	buildFails  []string
	buildOutput strings.Builder
	sawEvent    bool
	firstTime   time.Time
	lastTime    time.Time
}

func newAggregate() *aggregate {
	return &aggregate{pkgElapsed: map[string]time.Duration{}}
}

// add folds one decoded event into the aggregate.
func (a *aggregate) add(ev testEvent) {
	a.sawEvent = true

	if !ev.Time.IsZero() {
		if a.firstTime.IsZero() || ev.Time.Before(a.firstTime) {
			a.firstTime = ev.Time
		}
		if ev.Time.After(a.lastTime) {
			a.lastTime = ev.Time
		}
	}

	switch ev.Action {
	case "build-fail":
		// A real `go test -json` build failure keys the package in ImportPath
		// and leaves Package empty; fall back to Package for hand-built streams.
		pkg := ev.ImportPath
		if pkg == "" {
			pkg = ev.Package
		}
		a.buildFails = append(a.buildFails, pkg)
	case "build-output":
		a.buildOutput.WriteString(ev.Output)
	case "pass", "fail", "skip":
		if ev.Test != "" {
			a.results = append(a.results, testResult{
				name:    ev.Test,
				pkg:     ev.Package,
				elapsed: time.Duration(ev.Elapsed * float64(time.Second)),
				action:  ev.Action,
			})
			if ev.Action == "fail" {
				a.failures = append(a.failures, ev.Package+"/"+ev.Test)
			}
		} else {
			if ev.Action == "fail" && ev.Package != "" {
				a.pkgFailures = append(a.pkgFailures, ev.Package)
			}
			if ev.Elapsed > 0 {
				a.pkgElapsed[ev.Package] += time.Duration(ev.Elapsed * float64(time.Second))
			}
		}
	}
}

// failed reports whether any test or package failed. Package-level failures
// arrive without a per-test fail event for timeouts, panics outside a test,
// and TestMain errors, so both signals must be considered.
func (a *aggregate) failed() bool {
	return len(a.failures) > 0 || len(a.pkgFailures) > 0
}

// tierTotal is the wall span of the run (last event time minus first), or the
// sum of the observed elapsed times when no timestamps are present.
func (a *aggregate) tierTotal() time.Duration {
	if !a.firstTime.IsZero() && !a.lastTime.IsZero() {
		return a.lastTime.Sub(a.firstTime)
	}

	var total time.Duration
	for _, d := range a.pkgElapsed {
		total += d
	}
	for _, r := range a.results {
		total += r.elapsed
	}

	return total
}

// slowest returns up to n results sorted by elapsed desc then name asc.
func slowest(results []testResult, n int) []testResult {
	sorted := make([]testResult, len(results))
	copy(sorted, results)

	sort.Slice(sorted, func(i, j int) bool {
		if sorted[i].elapsed != sorted[j].elapsed {
			return sorted[i].elapsed > sorted[j].elapsed
		}

		return sorted[i].name < sorted[j].name
	})

	if n > 0 && n < len(sorted) {
		return sorted[:n]
	}

	return sorted
}

// report writes the human-readable summary.
func report(out io.Writer, opts Options, results []testResult, total time.Duration) {
	packages := map[string]struct{}{}
	for _, r := range results {
		packages[r.pkg] = struct{}{}
	}

	printf(out, "go unit tier: %d tests, %d packages in %s (budget %s)\n",
		len(results), len(packages), roundDuration(total), opts.Budget)

	println(out, "slowest tests:")

	for _, r := range slowest(results, opts.Top) {
		printf(out, "  %s  %s\n", roundDuration(r.elapsed), r.name)
	}

	var flagged int
	for _, r := range results {
		if r.elapsed > opts.Slow {
			flagged++
		}
	}

	printf(out, "flagged slow (>%s): %d\n", opts.Slow, flagged)
}

// printf and println write to w and deliberately ignore the error: the report
// goes to a process stdout/stderr or a test buffer, where a write failure is
// not actionable.
func printf(w io.Writer, format string, args ...any) {
	_, _ = fmt.Fprintf(w, format, args...)
}

func println(w io.Writer, args ...any) {
	_, _ = fmt.Fprintln(w, args...)
}

// roundDuration trims a duration to a clean millisecond display.
func roundDuration(d time.Duration) time.Duration {
	return d.Round(time.Millisecond)
}
