package threadtest_test

import (
	"testing"
	"time"

	"velo/internal/thread"
	"velo/internal/thread/threadtest"
)

func testNow() time.Time {
	return time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)
}

func header(id, subject string, date time.Time) thread.Header {
	return thread.Header{
		MessageID: id,
		Subject:   subject,
		Date:      date,
		From:      "addr-ann",
		To:        []string{"addr-bob"},
	}
}

// TestIndexByRef proves a message's own id maps to its thread and an unknown id
// does not (thread.Index).
func TestIndexByRef(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	_, id := idx.Assign(header("m-1", "Topic", testNow()), testNow())

	got, ok := idx.ByRef("m-1")
	if !ok || got.ID != id {
		t.Fatalf("ByRef(m-1) = (%+v,%v), want id %d", got, ok, id)
	}

	if _, ok := idx.ByRef("missing"); ok {
		t.Fatal("ByRef(missing) found a thread")
	}
}

// TestIndexNewestBySubjectAndParticipant proves the query returns the newest
// matching thread, honours the since cutoff and requires a shared participant.
func TestIndexNewestBySubjectAndParticipant(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	older := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)
	newer := time.Date(2026, 1, 5, 10, 0, 0, 0, time.UTC)

	idx.Assign(header("q-old", "Topic", older), testNow())
	_, newID := idx.Assign(header("q-new", "Topic", newer), testNow())

	got, ok := idx.NewestBySubjectAndParticipant("topic", []string{"addr-bob"}, older)
	if !ok || got.ID != newID {
		t.Fatalf("newest = (%+v,%v), want newer %d", got, ok, newID)
	}

	// A since after the newest excludes everything.
	tooLate := newer.Add(time.Second)
	if _, ok := idx.NewestBySubjectAndParticipant("topic", []string{"addr-bob"}, tooLate); ok {
		t.Fatal("query matched a thread older than since")
	}

	// No shared participant -> no match.
	if _, ok := idx.NewestBySubjectAndParticipant("topic", []string{"addr-zed"}, older); ok {
		t.Fatal("query matched without a shared participant")
	}
}

// TestIndexApplyFirstSeenWins proves Apply never overwrites an existing mapping,
// while the message's own id is always mapped (plan 2.4).
func TestIndexApplyFirstSeenWins(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()

	a := thread.Header{MessageID: "own-1", Subject: "Alpha", Date: testNow(), From: "addr-ann", To: []string{"addr-bob"}}
	asg := thread.Assign(a, idx, testNow())
	idx.Apply(a, asg)

	// A second assignment claiming "own-1" as an extra ref must not move it.
	b := thread.Header{
		MessageID: "own-2", Subject: "Beta", Date: testNow(), From: "addr-ann", To: []string{"addr-bob"},
		References: []string{"own-1"},
	}
	asg2 := thread.Assign(b, idx, testNow())
	asg2.Refs = []string{"own-1"}
	idx.Apply(b, asg2)

	if _, ok := idx.Ref("own-1"); !ok {
		t.Fatal("own-1 unmapped")
	}

	first, _ := idx.ByRef("own-1")
	if first.Key != thread.Key("own-1") {
		t.Fatalf("own-1 moved to a thread keyed %q, want the original", first.Key)
	}

	if _, ok := idx.Ref("own-2"); !ok {
		t.Fatal("own-2 not mapped")
	}
}

// TestIndexMergeRepointsRefs proves a merge moves the loser's refs and
// participants to the winner and deletes the loser's row.
func TestIndexMergeRepointsRefs(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testNow()

	_, older := idx.Assign(header("mr-old", "Topic", now.Add(-2*time.Hour)), now)
	_, newer := idx.Assign(header("mr-new", "Topic", now.Add(-time.Hour)), now)

	merge := thread.Header{
		MessageID: "mr-merge", Subject: "Re: Topic", Date: now, From: "addr-ann", To: []string{"addr-bob"},
		References: []string{"mr-old", "mr-new"},
	}
	_, winner := idx.Assign(merge, now)

	if winner != older {
		t.Fatalf("merge winner = %d, want older %d", winner, older)
	}

	if _, ok := idx.ThreadByID(newer); ok {
		t.Fatalf("loser thread %d still present", newer)
	}

	for _, ref := range []string{"mr-old", "mr-new"} {
		got, ok := idx.Ref(ref)
		if !ok || got != older {
			t.Errorf("ref %q -> (%d,%v), want winner %d", ref, got, ok, older)
		}
	}

	got, _ := idx.ThreadByID(older)
	if got.MessageCount != 3 {
		t.Errorf("merged thread count = %d, want 3", got.MessageCount)
	}
}

// TestCorpusLoads proves the shipped corpus parses and is non-empty.
func TestCorpusLoads(t *testing.T) {
	t.Parallel()

	cases, err := threadtest.LoadCorpus(threadtest.CorpusPath())
	if err != nil {
		t.Fatalf("LoadCorpus: %v", err)
	}

	if len(cases) == 0 {
		t.Fatal("corpus is empty")
	}
}
