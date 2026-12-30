package main

import (
	"io"
	"slices"
	"strings"
)

// Bounds on what a failing run prints, so a log flood or a goroutine dump
// cannot bury the report.
const (
	headLines    = 60
	tailLines    = 20
	crashContext = 10  // lines kept ahead of a panic or leak report
	lineBytes    = 500 // longest single output line kept
	blockLimit   = 10  // output blocks printed per kind of failure
)

// excerpt is a bounded copy of one source's output: its first lines and its
// last ones, restarting at the first crash report so that it survives a long
// log ahead of it.
type excerpt struct {
	head    []string
	tail    []string
	skipped int // lines dropped before head
	omitted int // lines dropped between head and tail
	crashed bool
}

func (e *excerpt) add(line string) {
	if len(line) > lineBytes {
		line = line[:lineBytes] + "...\n"
	}

	if !e.crashed && isCrash(line) {
		e.crashed = true
		e.restart()
	}

	if len(e.head) < headLines {
		e.head = append(e.head, line)

		return
	}

	e.tail = append(e.tail, line)
	if len(e.tail) > tailLines {
		e.tail = e.tail[1:]
		e.omitted++
	}
}

// restart keeps only the last few lines seen, as context for a crash report.
func (e *excerpt) restart() {
	kept := slices.Concat(e.head, e.tail)
	drop := max(len(kept)-crashContext, 0)

	e.skipped += e.omitted + drop
	e.omitted = 0
	e.head = kept[drop:]
	e.tail = nil
}

func isCrash(line string) bool {
	for _, marker := range []string{"panic:", "fatal error:", "goleak:", "WARNING: DATA RACE"} {
		if strings.HasPrefix(line, marker) {
			return true
		}
	}

	return false
}

func (e *excerpt) empty() bool {
	return e == nil || len(e.head) == 0
}

func (e *excerpt) write(out io.Writer) {
	if e.empty() {
		return
	}

	if e.skipped > 0 {
		printf(out, "... %d lines omitted ...\n", e.skipped)
	}

	writeLines(out, e.head)

	if e.omitted > 0 {
		printf(out, "... %d lines omitted ...\n", e.omitted)
	}

	writeLines(out, e.tail)

	last := e.head[len(e.head)-1]
	if len(e.tail) > 0 {
		last = e.tail[len(e.tail)-1]
	}

	if !strings.HasSuffix(last, "\n") {
		println(out)
	}
}

func writeLines(out io.Writer, lines []string) {
	for _, line := range lines {
		_, _ = io.WriteString(out, line)
	}
}

// block is one titled excerpt in the failure report.
type block struct {
	title string
	text  *excerpt
}

func writeBlocks(out io.Writer, blocks []block) {
	for i, b := range blocks {
		if i == blockLimit {
			printf(out, "... output of %d more omitted ...\n", len(blocks)-blockLimit)

			return
		}

		printf(out, "=== output: %s\n", b.title)
		b.text.write(out)
	}
}

// reportFailures writes the output behind every failure, then the lines naming
// what failed, last so they are easy to find.
func reportFailures(out io.Writer, agg *aggregate) {
	writeBlocks(out, buildBlocks(agg))

	for _, pkg := range agg.buildFails {
		printf(out, "build failed in %s\n", pkg)
	}

	var failed, unfinished, packages []block

	var names, unfinishedNames []string

	for _, t := range agg.failures {
		names = append(names, t.pkg+"/"+t.name)
		failed = append(failed, block{t.pkg + " " + t.name, t.text})
	}

	// A panic, timeout or os.Exit ends the package without a result for the
	// tests then running, and their output holds the cause.
	for _, key := range agg.started {
		text, open := agg.open[key]
		if !open || !slices.Contains(agg.pkgFailures, key.pkg) {
			continue
		}

		unfinishedNames = append(unfinishedNames, key.pkg+"/"+key.name)

		if !text.empty() {
			unfinished = append(unfinished, block{key.pkg + " " + key.name + " (unfinished)", text})
		}
	}

	// Crash reports go first so the block limit cannot drop them.
	slices.SortStableFunc(unfinished, func(a, b block) int {
		switch {
		case a.text.crashed == b.text.crashed:
			return 0
		case a.text.crashed:
			return -1
		default:
			return 1
		}
	})

	// TestMain errors, leak checks and init panics report no test at all.
	for _, pkg := range agg.pkgFailures {
		if text := agg.pkgOutput[pkg]; !agg.pkgBuildFailed[pkg] && !text.empty() {
			packages = append(packages, block{pkg + " (package)", text})
		}
	}

	writeBlocks(out, failed)
	writeBlocks(out, unfinished)
	writeBlocks(out, packages)

	if len(names) > 0 {
		printf(out, "failing tests: %s\n", strings.Join(names, ", "))
	}
	if len(unfinishedNames) > 0 {
		printf(out, "unfinished tests: %s\n", strings.Join(unfinishedNames, ", "))
	}
	if len(agg.pkgFailures) > 0 {
		printf(out, "failing packages: %s\n", strings.Join(agg.pkgFailures, ", "))
	}
}

func buildBlocks(agg *aggregate) []block {
	var blocks []block

	for _, pkg := range agg.buildFails {
		if text := agg.buildOutput[pkg]; !text.empty() {
			blocks = append(blocks, block{pkg + " (build)", text})
		}
	}

	return blocks
}
