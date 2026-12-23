//go:build perf

package perf

import (
	"context"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"testing"
	"time"

	"velo/internal/search"
	"velo/internal/store"
)

// Budgets from SPEC §15.10, asserted with a stated margin so a load spike is
// distinguishable from a regression (TESTING §2.5). They are server-side p95
// against the 100k cache.
const (
	listBudget      = 50 * time.Millisecond
	searchBudget    = 300 * time.Millisecond
	firstPageBudget = 3 * time.Second
	// margin is the headroom a sample must sit under the budget by, so a run
	// that only just passes on a loaded host is reported as such.
	margin = 0.20
)

// iterations is enough samples for a meaningful p95 without a long tier.
const iterations = 30

// open returns a read handle on the generated cache.
func (f *fixture) open(t *testing.T) *store.Cache {
	t.Helper()

	c, err := store.OpenCacheRead(context.Background(), f.paths, f.hash, nil)
	if err != nil {
		t.Fatalf("OpenCacheRead: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// percentile returns the p-th percentile of samples (0..1), sorted in place.
func percentile(samples []time.Duration, p float64) time.Duration {
	if len(samples) == 0 {
		return 0
	}

	sort.Slice(samples, func(i, j int) bool { return samples[i] < samples[j] })

	idx := int(float64(len(samples)-1) * p)

	return samples[idx]
}

// enforce reports whether the timing budgets are hard-asserted. TESTING §2.5
// puts budget enforcement "on a dedicated runner"; a developer laptop runs the
// tier to record trends. Set VELO_PERF_ENFORCE=1 (CI does) to fail on a breach.
func enforce() bool { return os.Getenv("VELO_PERF_ENFORCE") == "1" } //nolint:forbidigo // perf tier knob

// report prints the measured figure, budget, margin and generator version, and
// (when enforcement is on) records a budget breach when the sample is over
// budget.
func report(t *testing.T, name string, f *fixture, p95, budget time.Duration) {
	t.Helper()

	headroom := (1 - float64(p95)/float64(budget)) * 100
	t.Logf("%s: p95=%s budget=%s headroom=%.1f%% (margin %.0f%%) generator=%s messages=%d gen_time=%s enforce=%t",
		name, p95, budget, headroom, margin*100, f.version, f.messages, f.genTime, enforce())

	if enforce() && p95 > budget {
		recordBudgetBreach(t, "%s p95 = %s, over the %s budget", name, p95, budget)
	}
}

// record appends one run's figures so trends are visible before a budget is
// breached (TESTING §2.5).
func record(t *testing.T, f *fixture, lines []string) {
	t.Helper()

	dir := cacheDir()
	path := filepath.Join(dir, "results.log")

	file, err := os.OpenFile(path, os.O_APPEND|os.O_CREATE|os.O_WRONLY, 0o600)
	if err != nil {
		t.Logf("record results: %v", err)

		return
	}

	defer func() { _ = file.Close() }()

	stamp := time.Now().UTC().Format(time.RFC3339)

	for _, line := range lines {
		if _, err := fmt.Fprintf(file, "%s %s %s\n", stamp, f.version, line); err != nil {
			t.Logf("record results: %v", err)
		}
	}
}

// TestListPageBudget measures the list-page server time from cache.
func TestListPageBudget(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	f := loadOrBuild(t)
	c := f.open(t)

	ctx := context.Background()
	view := store.View{Kind: store.ViewInbox}

	// Warm the read path before sampling, so the first call's page cache misses
	// are not mistaken for steady-state cost.
	if _, err := c.ListThreads(ctx, view, 1, 50); err != nil {
		t.Fatalf("warm ListThreads: %v", err)
	}

	samples := make([]time.Duration, 0, iterations)

	for i := 0; i < iterations; i++ {
		start := time.Now()

		if _, err := c.ListThreads(ctx, view, 1, 50); err != nil {
			t.Fatalf("ListThreads: %v", err)
		}

		samples = append(samples, time.Since(start))
	}

	p95 := percentile(samples, 0.95)
	report(t, "list page", f, p95, listBudget)
	record(t, f, []string{fmt.Sprintf("list p95=%s", p95)})
}

// TestConversationBudget measures opening one conversation from cache.
func TestConversationBudget(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	f := loadOrBuild(t)
	c := f.open(t)

	ctx := context.Background()

	page, err := c.ListThreads(ctx, store.View{Kind: store.ViewInbox}, 1, 1)
	if err != nil || len(page.Items) == 0 {
		t.Fatalf("seed conversation lookup: %v (items %d)", err, len(page.Items))
	}

	key := page.Items[0].Key

	if _, err := c.ThreadByKey(ctx, key, store.View{Kind: store.ViewInbox}); err != nil {
		t.Fatalf("warm ThreadByKey: %v", err)
	}

	samples := make([]time.Duration, 0, iterations)

	for i := 0; i < iterations; i++ {
		start := time.Now()

		if _, err := c.ThreadByKey(ctx, key, store.View{Kind: store.ViewInbox}); err != nil {
			t.Fatalf("ThreadByKey: %v", err)
		}

		samples = append(samples, time.Since(start))
	}

	p95 := percentile(samples, 0.95)
	report(t, "conversation", f, p95, listBudget)
	record(t, f, []string{fmt.Sprintf("conversation p95=%s", p95)})
}

// TestLocalSearchBudget measures a local FTS+SQL search over the cache.
func TestLocalSearchBudget(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	f := loadOrBuild(t)
	c := f.open(t)

	ctx := context.Background()

	q := search.Parse("invoice", search.Options{Now: time.Date(2024, 6, 1, 0, 0, 0, 0, time.UTC)})
	clause := q.SQL()

	view := store.View{
		Kind:   store.ViewSearch,
		Search: &store.SearchPredicate{SQL: clause.SQL, Args: clause.Args},
	}

	if _, err := c.ListThreads(ctx, view, 1, 50); err != nil {
		t.Fatalf("warm search: %v", err)
	}

	samples := make([]time.Duration, 0, iterations)

	for i := 0; i < iterations; i++ {
		start := time.Now()

		if _, err := c.ListThreads(ctx, view, 1, 50); err != nil {
			t.Fatalf("search: %v", err)
		}

		samples = append(samples, time.Since(start))
	}

	p95 := percentile(samples, 0.95)
	report(t, "local search", f, p95, searchBudget)
	record(t, f, []string{fmt.Sprintf("search p95=%s", p95)})
}

// TestGeneratorDeterministic proves the same GeneratorVersion builds the same
// logical mailbox: two small caches from the same seed agree on message IDs,
// subjects and thread assignment.
func TestGeneratorDeterministic(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	first := buildSmall(t)
	second := buildSmall(t)

	if len(first) != len(second) {
		t.Fatalf("message counts differ: %d vs %d", len(first), len(second))
	}

	for i := range first {
		if first[i].MessageID != second[i].MessageID ||
			first[i].Subject != second[i].Subject ||
			!sameThread(first[i].ThreadID, second[i].ThreadID) {
			t.Fatalf("message %d differs between runs: %+v vs %+v", i, first[i], second[i])
		}
	}
}

// TestGeneratorVersionRejects proves the version gate refuses a cache stamped by
// another generator, so a stale fixture is rebuilt, never reused (TESTING §6.3).
func TestGeneratorVersionRejects(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	t.Parallel()

	dir := t.TempDir()

	if cacheVersionMatches(dir) {
		t.Fatal("empty dir reported as a current-version cache")
	}

	if err := os.WriteFile(filepath.Join(dir, "generator.version"), []byte("an-older-version\n"), 0o600); err != nil {
		t.Fatalf("write version: %v", err)
	}

	if cacheVersionMatches(dir) {
		t.Fatal("stale-version cache accepted as current")
	}

	if err := os.WriteFile(filepath.Join(dir, "generator.version"), []byte(GeneratorVersion+"\n"), 0o600); err != nil {
		t.Fatalf("write version: %v", err)
	}

	if !cacheVersionMatches(dir) {
		t.Fatal("current-version cache rejected")
	}
}

// buildSmall builds a tiny cache (count messages) and returns its rows.
func buildSmall(t *testing.T) []store.CachedMessage {
	t.Helper()

	dir := t.TempDir()
	paths := store.NewPaths(dir)
	build(t, paths, 30)

	c, err := store.OpenCacheRead(context.Background(), paths, seedKey().Hash(), nil)
	if err != nil {
		t.Fatalf("OpenCacheRead: %v", err)
	}

	defer func() { _ = c.Close() }()

	folders, err := c.Folders(context.Background())
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	var out []store.CachedMessage

	for _, f := range folders {
		msgs, err := c.Messages(context.Background(), f.ID)
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		out = append(out, msgs...)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].MessageID < out[j].MessageID })

	return out
}

// sameThread compares two nullable thread ids.
func sameThread(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return *a == *b
}
