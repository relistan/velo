//go:build perf

// Package perf measures the SPEC §15.10 budgets against a seeded 100k-message
// cache (TESTING §2.5, §6.3). It is the only tier allowed to read the clock, and
// it measures the warmed read path, never cache creation: the generator is timed
// separately and reported, then excluded from every sample.
package perf

import (
	"context"
	"fmt"
	"log/slog"
	"math/rand" //nolint:depguard // seeded, reproducible fixture (TESTING §6.3)
	"os"
	"path/filepath"
	"strconv"
	"sync"
	"testing"
	"time"

	"velo/internal/store"
)

// GeneratorVersion pins the shape of the generated mailbox. A cache or fixture
// built by another version is rejected, so trends from different shapes are
// never compared as if they were the same run (TESTING §6.3).
const GeneratorVersion = "velo-perf-v1"

// MessageCount is the SPEC §15.10 stress size. VELO_PERF_MESSAGES lowers it for
// a quick local smoke run; the default and CI value is the full 100k.
func MessageCount() int {
	if v := os.Getenv("VELO_PERF_MESSAGES"); v != "" { //nolint:forbidigo // perf tier knob
		if n, err := strconv.Atoi(v); err == nil && n > 0 {
			return n
		}
	}

	return 100_000
}

// FolderCount is how many non-inbox folders the generator spreads archived mail
// across, so list/search predicates have real breadth.
const FolderCount = 8

// threadSpan is how many consecutive messages share a conversation.
const threadSpan = 3

// fixture is a generated, immutable cache the measurements read.
type fixture struct {
	paths    store.Paths
	hash     store.UserHash
	version  string
	genTime  time.Duration
	messages int
}

// seedKey is the fixed user identity a perf cache belongs to.
func seedKey() store.UserKey {
	return store.UserKey{IMAPHost: "perf.test", IMAPPort: 993, Username: "perf"}
}

// cacheDir is where the generated cache lives. It is never checked in
// (TESTING §6.3); a CI job caches it by GeneratorVersion.
func cacheDir() string {
	if dir := os.Getenv("VELO_PERF_DIR"); dir != "" { //nolint:forbidigo // perf tier knob
		return dir
	}

	return filepath.Join(os.TempDir(), "velo-perf")
}

// loadOrBuild returns the fixture, building (or rebuilding) the cache when it is
// missing, stale, or built by another generator version. Build time is reported
// and excluded from every measurement.
func loadOrBuild(t *testing.T) *fixture {
	t.Helper()

	path := cacheDir()

	if cacheVersionMatches(path) {
		f := &fixture{paths: store.NewPaths(path), hash: seedKey().Hash(), version: GeneratorVersion}

		if c, err := store.OpenCacheRead(context.Background(), f.paths, f.hash, nil); err == nil {
			n := countMessages(t, c)
			_ = c.Close()

			if n == MessageCount() {
				f.messages = n

				return f
			}
		}
	}

	if err := os.RemoveAll(path); err != nil {
		t.Fatalf("clear stale perf cache: %v", err)
	}

	if err := os.MkdirAll(path, 0o755); err != nil {
		t.Fatalf("create perf dir: %v", err)
	}

	start := time.Now()
	count := MessageCount()
	build(t, store.NewPaths(path), count)

	f := &fixture{
		paths:    store.NewPaths(path),
		hash:     seedKey().Hash(),
		version:  GeneratorVersion,
		genTime:  time.Since(start),
		messages: count,
	}

	if err := os.WriteFile(filepath.Join(path, "generator.version"), []byte(GeneratorVersion+"\n"), 0o600); err != nil {
		t.Fatalf("write generator version: %v", err)
	}

	return f
}

// cacheVersionMatches reports whether path already holds a cache built by the
// current GeneratorVersion (TESTING §6.3). A missing or differing version is a
// rebuild trigger, never a reuse.
func cacheVersionMatches(path string) bool {
	v, err := os.ReadFile(filepath.Join(path, "generator.version"))

	return err == nil && string(v) == GeneratorVersion+"\n"
}

// countMessages returns the total messages in the cache.
func countMessages(t *testing.T, c *store.Cache) int {
	t.Helper()

	folders, err := c.Folders(context.Background())
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	total := 0

	for _, f := range folders {
		msgs, err := c.Messages(context.Background(), f.ID)
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		total += len(msgs)
	}

	return total
}

// build writes MessageCount messages into a fresh cache across an Inbox and
// FolderCount archive folders, with threads, flags, snippets and body text. It
// pre-creates the conversation rows so message writes need no thread upsert.
func build(t *testing.T, paths store.Paths, count int) {
	t.Helper()

	c, err := store.OpenCache(context.Background(), paths, seedKey().Hash(),
		slog.New(slog.DiscardHandler), time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	defer func() { _ = c.Close() }()

	ctx := context.Background()

	inbox, err := c.SaveFolder(ctx, store.CachedFolder{Name: "INBOX", Delim: "/", Role: rolePtr(store.RoleInbox)})
	if err != nil {
		t.Fatalf("SaveFolder INBOX: %v", err)
	}

	folders := []int64{inbox}

	for i := 0; i < FolderCount; i++ {
		id, err := c.SaveFolder(ctx, store.CachedFolder{Name: fmt.Sprintf("Archive/%02d", i), Delim: "/"})
		if err != nil {
			t.Fatalf("SaveFolder archive %d: %v", i, err)
		}

		folders = append(folders, id)
	}

	threads := count/threadSpan + 1

	// Pre-create the conversation rows under one writer so the concurrent message
	// writes below never race a thread upsert.
	for i := 0; i < threads; i++ {
		if _, err := c.SaveThread(ctx, threadFor(i, count)); err != nil {
			t.Fatalf("SaveThread %d: %v", i, err)
		}
	}

	// One writer: the Cache is a single SQLite pool, and concurrent write
	// transactions contend on the database lock (SQLITE_BUSY). Generation time
	// is reported separately and cached, so it never lands in a measurement
	// sample.
	workers := 1

	var wg sync.WaitGroup

	errs := make(chan error, workers)

	// Split [0, count) into contiguous, disjoint ranges so every index is
	// written exactly once even when count is not divisible by workers.
	for w := 0; w < workers; w++ {
		wg.Add(1)

		start := w * count / workers
		end := (w + 1) * count / workers

		go func(start, end int) {
			defer wg.Done()

			for idx := start; idx < end; idx++ {
				if err := ingestOne(ctx, c, idx, folders[idx%len(folders)]); err != nil {
					errs <- err

					return
				}
			}
		}(start, end)
	}

	wg.Wait()
	close(errs)

	for err := range errs {
		t.Fatalf("generate: %v", err)
	}
}

// ingestOne writes one message. Its content is a pure function of its index, so
// the mailbox is identical regardless of goroutine scheduling.
func ingestOne(ctx context.Context, c *store.Cache, idx int, folderID int64) error {
	r := deterministicRand(int64(idx))

	subject := fmt.Sprintf("Message %06d %s", idx, pick(r, subjects))
	from := "sender" + fmt.Sprint(r.Intn(500)) + "@perf.test"
	when := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(idx) * time.Minute)

	messageID := "<[REDACTED_EMAIL]" + fmt.Sprint(idx) + "@perf.test>"
	snippet := fmt.Sprintf("snippet %d %s", idx, pick(r, words))
	threadID := int64(idx/threadSpan + 1)

	flags := []string{}
	if r.Intn(2) == 0 {
		flags = append(flags, "\\Seen")
	}

	if r.Intn(10) == 0 {
		flags = append(flags, "\\Flagged")
	}

	row, err := c.SaveMessage(ctx, store.CachedMessage{
		FolderID:     folderID,
		UID:          uint32(idx + 1),
		MessageID:    messageID,
		ThreadID:     &threadID,
		Subject:      subject,
		FromName:     "Perf Sender",
		FromAddr:     from,
		To:           []store.Address{{Name: "Perf User", Addr: "perf@perf.test"}},
		InternalDate: when,
		Date:         when,
		Flags:        flags,
		Snippet:      snippet,
		Size:         int64(len(subject) + len(snippet) + 200),
		BodyState:    store.BodyStateText,
	})
	if err != nil {
		return err
	}

	// Give half the messages real body text so FTS search has matches.
	if idx%2 == 0 {
		if err := c.PutBody(ctx, row, store.Body{Text: bodyText(idx, r)}); err != nil {
			return err
		}
	}

	return nil
}

// threadFor builds the conversation row for thread i, with a date at its newest
// member so list ordering reflects the true per-thread latest.
func threadFor(i, count int) store.Thread {
	newest := i*threadSpan + threadSpan - 1
	if newest >= count {
		newest = count - 1
	}

	when := time.Date(2024, 1, 1, 0, 0, 0, 0, time.UTC).Add(time.Duration(newest) * time.Minute)

	return store.Thread{
		Key:          fmt.Sprintf("perf-thread-%05d", i),
		SubjectNorm:  fmt.Sprintf("message %06d %s", newest, subjects[newest%len(subjects)]),
		LastDate:     when,
		MessageCount: threadSpan,
	}
}

// deterministicRand is a fixed-seed source, so the same GeneratorVersion builds
// the same logical mailbox every time (TESTING §6.3).
func deterministicRand(seed int64) *rand.Rand {
	return rand.New(rand.NewSource(seed)) //nolint:gosec // fixed seed, reproducible fixture
}

// bodyText builds a deterministic body string for search hits.
func bodyText(idx int, r *rand.Rand) string {
	parts := []string{"please review", "quarterly report", "invoice attached", "meeting notes", "travel plan"}

	return fmt.Sprintf("%s %s %d", pick(r, parts), pick(r, words), idx)
}

// pick returns a deterministic element of xs.
func pick(r *rand.Rand, xs []string) string { return xs[r.Intn(len(xs))] }

// rolePtr returns a *string for a role constant.
func rolePtr(role string) *string { return &role }

//nolint:gochecknoglobals // immutable fixture word tables
var subjects = []string{"Weekly update", "Invoice", "Meeting", "Travel", "Question", "Report"}

//nolint:gochecknoglobals // immutable fixture word tables
var words = []string{"alpha", "beta", "gamma", "delta", "epsilon", "zeta"}
