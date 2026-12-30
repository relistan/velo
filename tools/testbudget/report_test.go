package main

import (
	"testing"
	"time"
)

func TestSlowestSortsAndLimits(t *testing.T) {
	t.Parallel()

	results := []testResult{
		{name: "b", elapsed: 30 * time.Millisecond},
		{name: "a", elapsed: 30 * time.Millisecond},
		{name: "c", elapsed: 80 * time.Millisecond},
		{name: "d", elapsed: 10 * time.Millisecond},
	}

	got := slowest(results, 3)
	if len(got) != 3 {
		t.Fatalf("slowest(n=3) length = %d, want 3", len(got))
	}
	// Descending by elapsed; ties broken by name ascending.
	if got[0].name != "c" || got[1].name != "a" || got[2].name != "b" {
		t.Errorf("slowest order = %v", []string{got[0].name, got[1].name, got[2].name})
	}
}

func TestSlowestZeroReturnsAll(t *testing.T) {
	t.Parallel()

	results := []testResult{
		{name: "x", elapsed: 1 * time.Millisecond},
		{name: "y", elapsed: 2 * time.Millisecond},
	}

	if got := slowest(results, 0); len(got) != len(results) {
		t.Errorf("slowest(n=0) length = %d, want %d", len(got), len(results))
	}
}

func TestTierTotalFallsBackToPackageElapsed(t *testing.T) {
	t.Parallel()

	a := newAggregate()
	a.pkgElapsed["p1"] = 2 * time.Second
	a.pkgElapsed["p2"] = 3 * time.Second

	if got := a.tierTotal(); got != 5*time.Second {
		t.Errorf("tierTotal fallback = %s, want 5s", got)
	}
}

func TestAggregateIgnoresMissingTimestamps(t *testing.T) {
	t.Parallel()

	a := newAggregate()
	a.add(testEvent{Action: "pass", Package: "p", Test: "T", Elapsed: 0.5})

	if len(a.results) != 1 {
		t.Fatalf("results = %d, want 1", len(a.results))
	}
	if a.tierTotal() == 0 {
		t.Error("tierTotal should fall back to package elapsed, got 0")
	}
}

func TestAggregateBuildOutputAndTimestamps(t *testing.T) {
	t.Parallel()

	a := newAggregate()
	a.add(testEvent{Action: "build-output", Output: "compiler says no"})
	a.add(testEvent{Action: "build-fail", Package: "velo/x"})

	if len(a.buildFails) != 1 || a.buildFails[0] != "velo/x" {
		t.Errorf("buildFails = %v", a.buildFails)
	}
	// An event naming neither package keys its output under "".
	if got := a.buildOutput[""]; got.empty() || got.head[0] != "compiler says no" {
		t.Errorf("buildOutput = %+v", got)
	}
}

func TestAggregateBuildFailUsesImportPath(t *testing.T) {
	t.Parallel()

	a := newAggregate()
	// A real `go test -json` build failure carries ImportPath and no Package.
	a.add(testEvent{Action: "build-fail", ImportPath: "velo/broken"})

	if len(a.buildFails) != 1 || a.buildFails[0] != "velo/broken" {
		t.Errorf("buildFails = %v, want [velo/broken]", a.buildFails)
	}
}

func TestTierTotalUsesTimestamps(t *testing.T) {
	t.Parallel()

	t0 := testStart()
	a := newAggregate()
	a.add(testEvent{Action: "run", Package: "p", Test: "T", Time: t0})
	a.add(testEvent{Action: "pass", Package: "p", Test: "T", Elapsed: 2, Time: t0.Add(2 * time.Second)})

	if got := a.tierTotal(); got != 2*time.Second {
		t.Errorf("tierTotal = %s, want 2s", got)
	}
}
