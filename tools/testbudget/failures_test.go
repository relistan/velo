package main

import (
	"encoding/json"
	"fmt"
	"strconv"
	"strings"
	"testing"
	"unicode/utf8"
)

// The streams below follow the event shapes `go test -json` emits for each kind
// of failure.

func line(ev testEvent) string {
	b, err := json.Marshal(ev)
	if err != nil {
		panic(err)
	}

	return string(b) + "\n"
}

func act(action, pkg, test string) string {
	return line(testEvent{Action: action, Package: pkg, Test: test})
}

func says(pkg, test string, lines ...string) string {
	var b strings.Builder

	for _, l := range lines {
		b.WriteString(line(testEvent{Action: "output", Package: pkg, Test: test, Output: l + "\n"}))
	}

	return b.String()
}

func passing(pkg, test string, lines ...string) string {
	return act("run", pkg, test) + says(pkg, test, lines...) + act("pass", pkg, test)
}

func wantAll(t *testing.T, out string, wants ...string) {
	t.Helper()

	for _, want := range wants {
		if !strings.Contains(out, want) {
			t.Errorf("output lacks %q:\n%s", want, out)
		}
	}
}

func wantNone(t *testing.T, out string, unwanted ...string) {
	t.Helper()

	for _, s := range unwanted {
		if strings.Contains(out, s) {
			t.Errorf("output should not contain %q:\n%s", s, out)
		}
	}
}

func wantFailed(t *testing.T, stream string) string {
	t.Helper()

	code, out, _ := runStream(t, stream, defaultOpts())
	if code != exitTestFail {
		t.Fatalf("exit = %d, want %d; output:\n%s", code, exitTestFail, out)
	}

	return out
}

func TestFailedTestOutputIsShown(t *testing.T) {
	t.Parallel()

	stream := passing("p", "TestQuiet", "    quiet log") +
		act("run", "p", "TestParent") +
		says("p", "TestParent", "=== RUN   TestParent", "    parent log") +
		act("run", "p", "TestParent/child") +
		says("p", "TestParent/child", "    child broke", "--- FAIL: TestParent/child (0.00s)") +
		act("fail", "p", "TestParent/child") +
		act("fail", "p", "TestParent") +
		says("p", "", "FAIL") + act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "parent log", "child broke", "failing tests: p/TestParent/child, p/TestParent")
	wantNone(t, out, "quiet log", "=== RUN", "unfinished")
}

func TestLeakCheckFailureOutputIsShown(t *testing.T) {
	t.Parallel()

	stream := passing("p", "TestA") +
		says("p", "", "PASS", "goleak: Errors on successful test run: found unexpected goroutines:",
			"[Goroutine 152 in state syscall]") +
		act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "goleak: Errors", "Goroutine 152", "failing packages: p")
}

func TestPanicSurvivesTheBlockLimit(t *testing.T) {
	t.Parallel()

	var stream strings.Builder
	for i := range blockLimit + 1 {
		name := "TestOrdinary" + strconv.Itoa(i)
		stream.WriteString(act("run", "p", name) + says("p", name, "    wrong") + act("fail", "p", name))
	}

	stream.WriteString(act("run", "p", "TestBoom") + says("p", "TestBoom", "panic: boom-late") +
		act("fail", "p", "TestBoom") + act("fail", "p", ""))

	wantAll(t, wantFailed(t, stream.String()), "boom-late")
}

func TestTimeoutDumpKeepsFramesDeepInIt(t *testing.T) {
	t.Parallel()

	lines := []string{"panic: test timed out after 1m30s"}
	for i := range 150 {
		lines = append(lines, "goroutine "+strconv.Itoa(i)+" [chan receive]:")
	}

	lines = append(lines, "velo/p.theStuckFunction()")
	for range 100 {
		lines = append(lines, "more frames")
	}

	stream := act("run", "p", "TestHang") + says("p", "TestHang", lines...) + act("fail", "p", "")

	wantAll(t, wantFailed(t, stream), "theStuckFunction")
}

func TestLongLineKeepsBothEnds(t *testing.T) {
	t.Parallel()

	long := "got " + strings.Repeat("é", lineBytes) + ", want EXPECTED"
	stream := act("run", "p", "TestLong") + says("p", "TestLong", long) + act("fail", "p", "TestLong") +
		act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "got é", "want EXPECTED")

	if !utf8.ValidString(out) {
		t.Errorf("report is not valid UTF-8:\n%q", out)
	}
}

func TestOutputResemblingProgressIsKept(t *testing.T) {
	t.Parallel()

	stream := act("run", "p", "TestDump") + says("p", "TestDump", "=== conn 3: LOGIN refused") +
		act("fail", "p", "TestDump") + act("fail", "p", "")

	wantAll(t, wantFailed(t, stream), "conn 3: LOGIN refused")
}

func TestInitPanicWithNoTestsIsShown(t *testing.T) {
	t.Parallel()

	stream := act("start", "p", "") + says("p", "", "panic: boom-init", "goroutine 1 [running]:") +
		act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "boom-init", "goroutine 1", "failing packages: p")
}

func TestPanicInTestIsShown(t *testing.T) {
	t.Parallel()

	stream := passing("p", "TestA") + act("run", "p", "TestBoom") +
		says("p", "TestBoom", "--- FAIL: TestBoom (0.00s)", "panic: boom-test [recovered]", "p.TestBoom()") +
		act("fail", "p", "TestBoom") + act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "boom-test", "p.TestBoom()", "failing tests: p/TestBoom")
}

// A background panic, a timeout and os.Exit all leave the running test with no
// result event.
func TestUnfinishedTestOutputIsShown(t *testing.T) {
	t.Parallel()

	cases := map[string][]string{
		"background panic": {"panic: boom-bg", "goroutine 21 [running]:"},
		"timeout":          {"panic: test timed out after 1m30s", "\trunning tests:"},
		"exit":             {"    x_test.go:3: leaving"},
	}

	for name, lines := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			stream := passing("p", "TestA") + act("run", "p", "TestStuck") +
				says("p", "TestStuck", lines...) + says("p", "", "FAIL\tp\t0.3s") + act("fail", "p", "")

			out := wantFailed(t, stream)
			wantAll(t, out, append(lines, "unfinished tests: p/TestStuck", "failing packages: p")...)
		})
	}
}

func TestCrashReportOutlivesTheBlockLimit(t *testing.T) {
	t.Parallel()

	var stream strings.Builder

	for i := range blockLimit + 3 {
		name := fmt.Sprintf("TestPaused%d", i)
		stream.WriteString(act("run", "p", name) + says("p", name, "    waiting"))
	}

	stream.WriteString(act("run", "p", "TestLast") + says("p", "TestLast", "panic: test timed out"))
	stream.WriteString(act("fail", "p", ""))

	out := wantFailed(t, stream.String())
	wantAll(t, out, "panic: test timed out", "output of 4 more omitted", "p/TestPaused12")
}

func TestBuildFailureDoesNotHideOtherFailures(t *testing.T) {
	t.Parallel()

	stream := line(testEvent{Action: "build-output", ImportPath: "warns", Output: "ld: warning\n"}) +
		line(testEvent{Action: "build-output", ImportPath: "broken", Output: "x.go:3: undefined: y\n"}) +
		line(testEvent{Action: "build-fail", ImportPath: "broken"}) +
		says("broken", "", "FAIL\tbroken [build failed]") +
		line(testEvent{Action: "fail", Package: "broken", FailedBuild: "broken"}) +
		act("run", "p", "TestBroken") + says("p", "TestBroken", "    assertion message") +
		act("fail", "p", "TestBroken") + act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "undefined: y", "build failed in broken", "assertion message",
		"failing tests: p/TestBroken", "failing packages: broken, p")
	wantNone(t, out, "ld: warning", "broken (package)")
}

func TestBuildFailureAloneFails(t *testing.T) {
	t.Parallel()

	stream := passing("p", "TestA") + line(testEvent{Action: "build-fail", ImportPath: "broken"})

	out := wantFailed(t, stream)
	wantAll(t, out, "build failed in broken")
}

func TestPassingPackageOutputIsNotShown(t *testing.T) {
	t.Parallel()

	stream := passing("ok", "TestA", "    passing log") + says("ok", "", "ok package chatter") +
		act("pass", "ok", "") + says("p", "", "goleak: found") + act("fail", "p", "")

	// The only results are from the passing package.
	out := wantFailed(t, stream)
	wantAll(t, out, "goleak: found")
	wantNone(t, out, "passing log", "chatter")
}

func TestLateOutputGoesToThePackage(t *testing.T) {
	t.Parallel()

	stream := passing("p", "TestA") + says("p", "TestA", "late goroutine log") + act("fail", "p", "")

	out := wantFailed(t, stream)
	wantAll(t, out, "late goroutine log", "p (package)")
}

func TestExcerptKeepsHeadAndTail(t *testing.T) {
	t.Parallel()

	var e excerpt

	for i := range 1000 {
		e.add(fmt.Sprintf("log %04d\n", i))
	}

	var b strings.Builder

	e.write(&b)

	out := b.String()
	wantAll(t, out, "log 0000", "log 0999", "920 lines omitted")
	wantNone(t, out, "log 0500")
}

func TestExcerptKeepsACrashBuriedInLogs(t *testing.T) {
	t.Parallel()

	var e excerpt

	for i := range 500 {
		e.add(fmt.Sprintf("log %04d\n", i))
	}

	e.add("panic: buried\n")
	e.add("top frame\n")

	for i := range 500 {
		e.add(fmt.Sprintf("frame %04d\n", i))
	}

	var b strings.Builder

	e.write(&b)

	out := b.String()
	wantAll(t, out, "log 0499", "panic: buried", "top frame", "frame 0499", "490 lines omitted")
	wantNone(t, out, "log 0000")
}

func TestExcerptTruncatesLongLines(t *testing.T) {
	t.Parallel()

	var e excerpt

	e.add(strings.Repeat("a", 10*lineBytes))

	var b strings.Builder

	e.write(&b)

	if got := b.Len(); got > lineBytes+10 {
		t.Errorf("wrote %d bytes, want about %d", got, lineBytes)
	}

	wantAll(t, b.String(), "a...a")
}

func TestExcerptEndsAPartialLine(t *testing.T) {
	t.Parallel()

	var e excerpt

	e.add("no newline")

	var b strings.Builder

	e.write(&b)

	if got := b.String(); got != "no newline\n" {
		t.Errorf("wrote %q", got)
	}
}
