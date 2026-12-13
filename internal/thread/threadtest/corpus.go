package threadtest

import (
	"encoding/json"
	"fmt"
	"os"
	"path/filepath"
	"runtime"
	"testing"
	"time"

	"velo/internal/thread"
)

// CorpusCase is one header-set scenario: an ordered batch of messages and what
// the algorithm must make of it.
//
// Partition maps a message name to a thread label. Labels describe the final
// conversation membership after the whole batch: messages sharing a label must
// end up in one conversation and different labels must not (a merge folds the
// earlier threads into one, so a merged message carries the winner's label).
//
// Threads, when set, is the expected number of live conversations at the end.
// Refs maps a Message-ID to the label of the conversation it must resolve to
// after the batch — the first-seen-wins invariant and the merge re-point
// (plan 2.4).
type CorpusCase struct {
	Name         string            `json:"name"`
	Now          string            `json:"now,omitempty"`
	Messages     []CorpusMessage   `json:"messages,omitempty"`
	Chain        *CorpusChain      `json:"chain,omitempty"`
	PostMessages []CorpusMessage   `json:"post_messages,omitempty"`
	Partition    map[string]string `json:"partition,omitempty"`
	Threads      int               `json:"threads,omitempty"`
	Refs         map[string]string `json:"refs,omitempty"`
}

// CorpusMessage is one message in a case. An empty message_id means the
// algorithm synthesizes one. now overrides the case clock for this message, so
// rule 5's window can be crossed within a single case.
type CorpusMessage struct {
	Name       string   `json:"name"`
	MessageID  string   `json:"message_id,omitempty"`
	InReplyTo  []string `json:"in_reply_to,omitempty"`
	References []string `json:"references,omitempty"`
	Subject    string   `json:"subject"`
	Date       string   `json:"date"`
	Now        string   `json:"now,omitempty"`
	From       string   `json:"from"`
	To         []string `json:"to,omitempty"`
	Cc         []string `json:"cc,omitempty"`
}

// CorpusChain generates a linear reply chain, which is how the 100-message cap
// is exercised without hundreds of hand-written messages. The cap is fixed at
// thread.MaxMessages, so the expected partition is one label per 100 messages.
//
// PostMessages run after the generated chain, so a case can pin what happens
// when a message arrives at (or past) the cap without writing 100 rows by hand.
type CorpusChain struct {
	Count       int    `json:"count"`
	Subject     string `json:"subject"`
	From        string `json:"from"`
	Reply       bool   `json:"reply"`
	StepMinutes int    `json:"step_minutes"`
}

// LoadCorpus reads the JSON corpus at path and returns its cases.
func LoadCorpus(path string) ([]CorpusCase, error) {
	raw, err := os.ReadFile(path)
	if err != nil {
		return nil, fmt.Errorf("threadtest: read corpus: %w", err)
	}

	var cases []CorpusCase
	if err := json.Unmarshal(raw, &cases); err != nil {
		return nil, fmt.Errorf("threadtest: parse corpus: %w", err)
	}

	return cases, nil
}

// CorpusPath returns the on-disk corpus location (testdata/thread/corpus.json),
// resolved from this source file so it works regardless of the test's wd.
func CorpusPath() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "thread", "corpus.json")
}

// Backend is one fresh conversation store per corpus case: the in-memory Index
// here, or a store-backed implementation when ingest re-runs the corpus (plan
// 2.7). Assign threads one message and applies it, returning the thread the
// message joined; Ref resolves a Message-ID after the batch; LiveThreads is the
// number of live conversations.
type Backend interface {
	Assign(h thread.Header, now time.Time) (thread.Assignment, int64)
	Ref(id string) (int64, bool)
	LiveThreads() int
}

// NewBackend builds a fresh backend for one case.
type NewBackend func(t *testing.T) Backend

// RunCorpus loads the shared corpus and runs every case against a fresh
// in-memory index. When ingest wires threading in, it re-runs the same corpus
// against the store-backed index with RunCorpusWith.
func RunCorpus(t *testing.T) {
	t.Helper()

	RunCorpusWith(t, func(*testing.T) Backend { return New() })
}

// RunCorpusWith is RunCorpus against a caller-supplied backend. It is the
// load-bearing check that first-wins, merge and cap survive persistence.
//
// Cases run sequentially, not in parallel: a store-backed backend opens its own
// real SQLite database per case, and dozens of concurrent writers to distinct
// temp databases contend on the filesystem and blow the per-test <1s unit budget
// (TESTING §2.1). Sequential keeps every case well under that.
func RunCorpusWith(t *testing.T, newBackend NewBackend) {
	t.Helper()

	cases, err := LoadCorpus(CorpusPath())
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	if len(cases) == 0 {
		t.Fatal("corpus is empty")
	}

	for _, c := range cases {
		t.Run(c.Name, func(t *testing.T) {
			runCase(t, c, newBackend)
		})
	}
}

// RunCorpusCase runs one named corpus case against newBackend, failing when the
// case is missing. It lets a caller put heavy cases in their own top-level test
// so no single test aggregates past the unit budget (TESTING §7).
func RunCorpusCase(t *testing.T, newBackend NewBackend, name string) {
	t.Helper()

	cases, err := LoadCorpus(CorpusPath())
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	for _, c := range cases {
		if c.Name == name {
			runCase(t, c, newBackend)

			return
		}
	}

	t.Fatalf("corpus case %q not found", name)
}

// runCase applies a case's messages in order, then asserts the final partition,
// the live-thread count and each recorded ref's resolution.
func runCase(t *testing.T, c CorpusCase, newBackend NewBackend) {
	t.Helper()

	idx := newBackend(t)
	base := parseTime(t, c.Now)

	messages := c.Messages
	if c.Chain != nil {
		messages = append(append([]CorpusMessage(nil), messages...), c.Chain.messages()...)
	}

	messages = append(messages, c.PostMessages...)

	// ownIDs records each message's own id (real or synthetic) so its final
	// conversation can be read back from the ref map after merges.
	ownIDs := make(map[string]string, len(messages))

	for _, m := range messages {
		now := base
		if m.Now != "" {
			now = parseTime(t, m.Now)
		}

		if _, ok := ownIDs[m.Name]; ok {
			t.Fatalf("message %q appears twice", m.Name)
		}

		h := m.header(t)
		ownIDs[m.Name] = thread.MessageID(h)

		idx.Assign(h, now)
	}

	// finalThread resolves a message to the conversation it ended up in, after
	// every merge has re-pointed refs.
	finalThread := func(name string) int64 {
		id, ok := idx.Ref(ownIDs[name])
		if !ok {
			t.Fatalf("message %q (id %q) is unmapped after the batch", name, ownIDs[name])
		}

		return id
	}

	partition := c.Partition
	if c.Chain != nil {
		partition = chainPartition(c.Chain)

		// An explicit partition adds the labels for post-chain messages and
		// may override a generated one; the chain's own labels stay implicit.
		for name, label := range c.Partition {
			partition[name] = label
		}
	}

	assertPartition(t, finalThread, partition)

	if c.Threads > 0 && idx.LiveThreads() != c.Threads {
		t.Fatalf("%d live threads, want %d", idx.LiveThreads(), c.Threads)
	}

	for ref, label := range c.Refs {
		got, ok := idx.Ref(ref)
		if !ok {
			t.Fatalf("ref %q unmapped, want label %q", ref, label)
		}

		if want, ok := labelThreadID(partition, finalThread, label); ok && want != got {
			t.Fatalf("ref %q resolves to thread %d, want label %q (thread %d)", ref, got, label, want)
		}
	}
}

// assertPartition checks that every label maps to exactly one conversation and
// no two labels share one.
func assertPartition(t *testing.T, finalThread func(string) int64, partition map[string]string) {
	t.Helper()

	labelThread := make(map[string]int64)

	for name, label := range partition {
		id := finalThread(name)
		if other, ok := labelThread[label]; ok && other != id {
			t.Fatalf("label %q spans threads %d and %d", label, other, id)
		}

		labelThread[label] = id
	}

	threadLabel := make(map[int64]string)

	for label, id := range labelThread {
		if other, ok := threadLabel[id]; ok && other != label {
			t.Fatalf("labels %q and %q share thread %d", other, label, id)
		}

		threadLabel[id] = label
	}
}

func labelThreadID(partition map[string]string, finalThread func(string) int64, label string) (int64, bool) {
	for name, l := range partition {
		if l == label {
			return finalThread(name), true
		}
	}

	return 0, false
}

// chainPartition labels each chain message by which 100-message conversation it
// must land in.
func chainPartition(c *CorpusChain) map[string]string {
	out := make(map[string]string, c.Count)

	for i := 0; i < c.Count; i++ {
		out[fmt.Sprintf("c%d", i)] = fmt.Sprintf("g%d", i/thread.MaxMessages)
	}

	return out
}

func (m CorpusMessage) header(t *testing.T) thread.Header {
	t.Helper()

	return thread.Header{
		MessageID:  m.MessageID,
		InReplyTo:  m.InReplyTo,
		References: m.References,
		Subject:    m.Subject,
		Date:       parseTime(t, m.Date),
		From:       m.From,
		To:         m.To,
		Cc:         m.Cc,
	}
}

func (c *CorpusChain) messages() []CorpusMessage {
	step := c.StepMinutes
	if step <= 0 {
		step = 60
	}

	base := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

	out := make([]CorpusMessage, 0, c.Count)

	for i := 0; i < c.Count; i++ {
		subject := c.Subject
		if c.Reply && i > 0 {
			subject = "Re: " + c.Subject
		}

		out = append(out, CorpusMessage{
			Name:      fmt.Sprintf("c%d", i),
			MessageID: fmt.Sprintf("chain-%d@fixture", i),
			Subject:   subject,
			Date:      base.Add(time.Duration(i*step) * time.Minute).Format(time.RFC3339),
			From:      c.From,
		})
	}

	return out
}

func parseTime(t *testing.T, s string) time.Time {
	t.Helper()

	if s == "" {
		return time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	}

	parsed, err := time.Parse(time.RFC3339, s)
	if err != nil {
		t.Fatalf("bad time %q: %v", s, err)
	}

	return parsed
}
