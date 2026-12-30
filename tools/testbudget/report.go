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
	// FailedBuild names the build that failed a package's "fail" event.
	FailedBuild string
}

// testResult is one test's aggregated timing.
type testResult struct {
	name    string
	pkg     string
	elapsed time.Duration
	action  string // pass | fail | skip
}

// testKey identifies a test across packages.
type testKey struct {
	pkg  string
	name string
}

// failedTest is a failed test and its output.
type failedTest struct {
	testKey
	text *excerpt
}

// aggregate accumulates events into a summary.
type aggregate struct {
	results     []testResult
	failures    []failedTest
	pkgFailures []string
	pkgElapsed  map[string]time.Duration
	buildFails  []string
	firstTime   time.Time
	lastTime    time.Time

	// Output is held until its owner passes, and dropped then.
	open           map[testKey]*excerpt // tests with no result yet
	started        []testKey            // the order open tests began in
	pkgOutput      map[string]*excerpt
	buildOutput    map[string]*excerpt
	pkgBuildFailed map[string]bool
}

func newAggregate() *aggregate {
	return &aggregate{
		pkgElapsed:     map[string]time.Duration{},
		open:           map[testKey]*excerpt{},
		pkgOutput:      map[string]*excerpt{},
		buildOutput:    map[string]*excerpt{},
		pkgBuildFailed: map[string]bool{},
	}
}

// add folds one decoded event into the aggregate.
func (a *aggregate) add(ev testEvent) {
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
		a.buildFails = append(a.buildFails, buildKey(ev))
	case "build-output":
		excerptFor(a.buildOutput, buildKey(ev)).add(ev.Output)
	case "run":
		key := testKey{ev.Package, ev.Test}
		a.open[key] = &excerpt{}
		a.started = append(a.started, key)
	case "output":
		a.addOutput(ev)
	case "pass", "fail", "skip":
		if ev.Test != "" {
			a.addResult(ev)
		} else {
			a.addPackageResult(ev)
		}
	}
}

// buildKey names the package of a build event. A real `go test -json` stream
// keys it in ImportPath and leaves Package empty; Package covers hand-built
// streams.
func buildKey(ev testEvent) string {
	if ev.ImportPath != "" {
		return ev.ImportPath
	}

	return ev.Package
}

func excerptFor(m map[string]*excerpt, key string) *excerpt {
	if m[key] == nil {
		m[key] = &excerpt{}
	}

	return m[key]
}

// isProgress reports go test's "=== RUN" lines, which only repeat a test's name.
func isProgress(line string) bool {
	for _, marker := range []string{"=== RUN ", "=== PAUSE ", "=== CONT ", "=== NAME "} {
		if strings.HasPrefix(line, marker) {
			return true
		}
	}

	return false
}

func (a *aggregate) addOutput(ev testEvent) {
	if isProgress(ev.Output) {
		return
	}

	if text := a.open[testKey{ev.Package, ev.Test}]; text != nil {
		text.add(ev.Output)

		return
	}

	excerptFor(a.pkgOutput, ev.Package).add(ev.Output)
}

func (a *aggregate) addResult(ev testEvent) {
	key := testKey{ev.Package, ev.Test}

	a.results = append(a.results, testResult{
		name:    ev.Test,
		pkg:     ev.Package,
		elapsed: time.Duration(ev.Elapsed * float64(time.Second)),
		action:  ev.Action,
	})

	if ev.Action == "fail" {
		a.failures = append(a.failures, failedTest{key, a.open[key]})
	}

	delete(a.open, key)
}

func (a *aggregate) addPackageResult(ev testEvent) {
	if ev.Action != "fail" {
		delete(a.pkgOutput, ev.Package)
	} else if ev.Package != "" {
		a.pkgFailures = append(a.pkgFailures, ev.Package)
		a.pkgBuildFailed[ev.Package] = ev.FailedBuild != ""
	}

	if ev.Elapsed > 0 {
		a.pkgElapsed[ev.Package] += time.Duration(ev.Elapsed * float64(time.Second))
	}
}

// failed reports whether any test or package failed. Package-level failures
// arrive without a per-test fail event for timeouts, panics outside a test,
// and TestMain errors, so both signals must be considered.
func (a *aggregate) failed() bool {
	return len(a.failures) > 0 || len(a.pkgFailures) > 0 || len(a.buildFails) > 0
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
