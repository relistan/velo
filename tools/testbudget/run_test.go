package main

import (
	"bytes"
	"fmt"
	"strings"
	"testing"
	"time"
)

// testStart returns a fixed base timestamp; no wall clock is read.
func testStart() time.Time {
	return time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
}

type event struct {
	name    string
	elapsed time.Duration
	action  string // "", "pass", "fail", "skip"
}

// events builds a go test -json stream. start is the first timestamp; each test
// contributes a run event then its result event, advancing time by elapsed.
func events(start time.Time, tests []event) string {
	var b strings.Builder

	t := start
	for _, e := range tests {
		action := e.action
		if action == "" {
			action = "pass"
		}

		fmt.Fprintf(&b, `{"Action":"run","Package":"pkg","Test":%q,"Time":%q}`+"\n",
			e.name, t.Format(time.RFC3339Nano))

		t = t.Add(e.elapsed)

		fmt.Fprintf(&b, `{"Action":%q,"Package":"pkg","Test":%q,"Elapsed":%g,"Time":%q}`+"\n",
			action, e.name, e.elapsed.Seconds(), t.Format(time.RFC3339Nano))
	}

	return b.String()
}

func defaultOpts() Options {
	return Options{
		Budget: 60 * time.Second,
		Slow:   100 * time.Millisecond,
		Fail:   time.Second,
		Top:    10,
	}
}

func runStream(t *testing.T, stream string, opts Options) (int, string, string) {
	t.Helper()

	var out, errOut bytes.Buffer

	code := run(strings.NewReader(stream), &out, &errOut, opts)

	return code, out.String(), errOut.String()
}

func TestFastRunPasses(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "A", elapsed: 5 * time.Millisecond},
		{name: "B", elapsed: 6 * time.Millisecond},
		{name: "C", elapsed: 7 * time.Millisecond},
	})

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, out)
	}
	if !strings.Contains(out, "3 tests") {
		t.Errorf("report does not list 3 tests:\n%s", out)
	}
}

func TestSlowestOrdering(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "A30", elapsed: 30 * time.Millisecond},
		{name: "B80", elapsed: 80 * time.Millisecond},
		{name: "C10", elapsed: 10 * time.Millisecond},
	})

	opts := defaultOpts()
	opts.Top = 2

	code, out, _ := runStream(t, stream, opts)
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}

	i80 := strings.Index(out, "B80")
	i30 := strings.Index(out, "A30")
	i10 := strings.Index(out, "C10")

	if i80 < 0 || i30 < 0 {
		t.Fatalf("slowest list missing B80 or A30:\n%s", out)
	}
	if i80 >= i30 {
		t.Errorf("B80 should precede A30:\n%s", out)
	}
	if i10 >= 0 {
		t.Errorf("C10 should be excluded by Top=2:\n%s", out)
	}
}

func TestFlagsSlowBetweenThresholds(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "fast", elapsed: 5 * time.Millisecond},
		{name: "slowish", elapsed: 150 * time.Millisecond},
	})

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != 0 {
		t.Fatalf("exit = %d, want 0 (150ms is slow, not failing)", code)
	}
	if !strings.Contains(out, "flagged slow (>100ms): 1") {
		t.Errorf("expected exactly one flagged slow test:\n%s", out)
	}
}

func TestFailsOverOneSecond(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "VerySlow", elapsed: 1200 * time.Millisecond},
	})

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != exitBudget {
		t.Fatalf("exit = %d, want %d", code, exitBudget)
	}
	if !strings.Contains(out, "VerySlow") {
		t.Errorf("failure does not name the test:\n%s", out)
	}
}

func TestFailsOverTierBudget(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "A", elapsed: 2 * time.Second},
		{name: "B", elapsed: 2 * time.Second},
	})

	opts := defaultOpts()
	opts.Budget = 1 * time.Second
	opts.Fail = time.Hour // isolate the tier-budget rule

	code, out, _ := runStream(t, stream, opts)
	if code != exitBudget {
		t.Fatalf("exit = %d, want %d", code, exitBudget)
	}
	if !strings.Contains(out, "tier exceeded budget") {
		t.Errorf("expected a budget message:\n%s", out)
	}
}

func TestFailsOnFailedTest(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "Broken", elapsed: 5 * time.Millisecond, action: "fail"},
	})

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != exitTestFail {
		t.Fatalf("exit = %d, want %d", code, exitTestFail)
	}
	if !strings.Contains(out, "failing tests") || !strings.Contains(out, "Broken") {
		t.Errorf("failure does not name the failing test:\n%s", out)
	}
}

func TestRealFailureTakesPrecedenceOverBudget(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "BrokenAndSlow", elapsed: 2 * time.Second, action: "fail"},
	})

	opts := defaultOpts()
	opts.Budget = 1 * time.Second

	code, out, _ := runStream(t, stream, opts)
	if code != exitTestFail {
		t.Fatalf("exit = %d, want %d", code, exitTestFail)
	}
	if !strings.Contains(out, "failing tests") || !strings.Contains(out, "BrokenAndSlow") {
		t.Errorf("failure does not name the failing test:\n%s", out)
	}
}

func TestPackageFailureIsRealFailure(t *testing.T) {
	t.Parallel()

	stream := `{"Action":"fail","Package":"pkg","Elapsed":1.0}` + "\n"

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != exitTestFail {
		t.Fatalf("exit = %d, want %d", code, exitTestFail)
	}
	if !strings.Contains(out, "failing packages") || !strings.Contains(out, "pkg") {
		t.Errorf("failure does not name the failing package:\n%s", out)
	}
}

func TestPackageFailureTakesPrecedenceOverBudget(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "Slow", elapsed: 2 * time.Second},
	}) + `{"Action":"fail","Package":"pkg","Elapsed":2.0}` + "\n"

	opts := defaultOpts()
	opts.Budget = 1 * time.Second

	code, out, _ := runStream(t, stream, opts)
	if code != exitTestFail {
		t.Fatalf("exit = %d, want %d", code, exitTestFail)
	}
	if !strings.Contains(out, "failing packages") || !strings.Contains(out, "pkg") {
		t.Errorf("failure does not name the failing package:\n%s", out)
	}
}

func TestNonJSONLineForwarded(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{{name: "A", elapsed: 5 * time.Millisecond}}) +
		"this is not json\n"

	code, out, errOut := runStream(t, stream, defaultOpts())
	if code != 0 {
		t.Fatalf("exit = %d, want 0; output:\n%s", code, out)
	}
	if !strings.Contains(errOut, "this is not json") {
		t.Errorf("non-JSON line not forwarded to stderr: %q", errOut)
	}
}

func TestBuildFailure(t *testing.T) {
	t.Parallel()

	stream := `{"Action":"build-output","ImportPath":"velo/broken","Output":"# velo/broken\n./x.go:3: undefined: y\n"}` + "\n" +
		`{"Action":"build-fail","ImportPath":"velo/broken"}` + "\n"

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != exitTestFail {
		t.Fatalf("exit = %d, want %d", code, exitTestFail)
	}
	if !strings.Contains(out, "build failed in velo/broken") {
		t.Errorf("build-fail line does not name the package:\n%s", out)
	}
	if strings.Contains(out, "build failed in \n") {
		t.Errorf("build-fail line has an empty package name:\n%s", out)
	}
	if !strings.Contains(out, "undefined: y") {
		t.Errorf("compiler output missing:\n%s", out)
	}
}

func TestEmptyInput(t *testing.T) {
	t.Parallel()

	code, out, _ := runStream(t, "", defaultOpts())
	if code != exitNoResults {
		t.Fatalf("exit = %d, want %d", code, exitNoResults)
	}
	if !strings.Contains(out, "no test events") {
		t.Errorf("expected a no-test-events message:\n%s", out)
	}
}

func TestSubtestNames(t *testing.T) {
	t.Parallel()

	stream := events(testStart(), []event{
		{name: "TestParent/sub/case", elapsed: 5 * time.Millisecond},
	})

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != 0 {
		t.Fatalf("exit = %d, want 0", code)
	}
	if !strings.Contains(out, "TestParent/sub/case") {
		t.Errorf("subtest name not reported verbatim:\n%s", out)
	}
}
