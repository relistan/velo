package thread_test

import (
	"strconv"
	"testing"
	"time"

	"velo/internal/thread"
	"velo/internal/thread/threadtest"
)

// assign applies one message to the index and returns the assignment and the
// resulting thread id.
func assign(idx *threadtest.Index, h thread.Header, now time.Time) (thread.Assignment, int64) {
	return idx.Assign(h, now)
}

const (
	senderA = "addr-ann"
	senderB = "addr-bob"
	senderC = "addr-cyd"
)

func msg(id, subject string, date time.Time) thread.Header {
	return thread.Header{
		MessageID: id,
		Subject:   subject,
		Date:      date,
		From:      senderA,
		To:        []string{senderB},
	}
}

func reply(subject string, date time.Time) thread.Header {
	return thread.Header{
		Subject: subject,
		Date:    date,
		From:    senderB,
		To:      []string{senderA},
	}
}

func mustThread(t *testing.T, idx *threadtest.Index, id int64) thread.Thread {
	t.Helper()

	th, ok := idx.ThreadByID(id)
	if !ok {
		t.Fatalf("thread %d missing", id)
	}

	return th
}

func fixtureID(prefix string, i int) string {
	return prefix + "-" + strconv.Itoa(i) + "@fixture"
}

// TestAssignCreatesThenJoinsByReference covers rules 1 and 3: a first message
// creates a thread, its reply joins it.
func TestAssignCreatesThenJoinsByReference(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	first, id := assign(idx, msg("root-id", "Hello", testDate(5, 9)), now)
	if !first.IsNew || first.RootID != "root-id" {
		t.Fatalf("first assignment = %+v, want a new thread rooted at the message", first)
	}

	if first.Thread.Key != thread.Key("root-id") {
		t.Errorf("new key = %q, want Key(rootID)", first.Thread.Key)
	}

	rep := msg("reply-id", "Re: Hello", testDate(5, 10))
	rep.InReplyTo = []string{"root-id"}

	second, got := assign(idx, rep, now)
	if second.IsNew {
		t.Fatalf("reply created a new thread, want a join")
	}

	if got != id {
		t.Fatalf("reply landed in thread %d, want %d", got, id)
	}
}

// TestAssignSubjectMismatchStartsNew covers rule 3's subject-change split.
func TestAssignSubjectMismatchStartsNew(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, first := assign(idx, msg("sub-1", "Hello", testDate(5, 9)), now)

	changed := msg("sub-2", "Re: Goodbye", testDate(5, 10))
	changed.InReplyTo = []string{"sub-1"}

	a, id := assign(idx, changed, now)
	if !a.IsNew || id == first {
		t.Fatalf("subject-changed reply joined thread %d, want a new thread", first)
	}
}

// TestAssignMergesIntoOlderThread covers rule 4: two referenced threads with the
// same subject merge into the older one (smaller id).
func TestAssignMergesIntoOlderThread(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, older := assign(idx, msg("mg-old", "Topic", testDate(5, 8)), now)
	_, newer := assign(idx, msg("mg-new", "Topic", testDate(5, 9)), now)

	if older >= newer {
		t.Fatalf("fixture order wrong: older %d newer %d", older, newer)
	}

	merge := msg("mg-reply", "Re: Topic", testDate(5, 10))
	merge.InReplyTo = []string{"mg-old", "mg-new"}

	a, winner := assign(idx, merge, now)
	if winner != older {
		t.Fatalf("merge winner = %d, want older %d", winner, older)
	}

	if len(a.Merge) != 1 || a.Merge[0] != newer {
		t.Fatalf("merge losers = %v, want [%d]", a.Merge, newer)
	}

	// Both roots resolve to the winner after the merge.
	for _, root := range []string{"mg-old", "mg-new"} {
		got, ok := idx.Ref(root)
		if !ok || got != older {
			t.Errorf("ref %q -> (%d,%v), want older %d", root, got, ok, older)
		}
	}
}

// TestAssignMergeWinsByOlderRegardlessOfRefOrder proves the winner is the older
// thread even when references list the newer one first.
func TestAssignMergeWinsByOlderRegardlessOfRefOrder(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, older := assign(idx, msg("ro-old", "Topic", testDate(5, 8)), now)
	_, newer := assign(idx, msg("ro-new", "Topic", testDate(5, 9)), now)

	merge := msg("ro-reply", "Re: Topic", testDate(5, 10))
	merge.References = []string{"ro-new", "ro-old"}

	_, winner := assign(idx, merge, now)
	if winner != older {
		t.Fatalf("merge winner = %d, want older %d (newer was %d)", winner, older, newer)
	}
}

// TestRuleFiveJoinsAndWindow covers rule 5: a reference-less reply joins the
// newest thread with the same subject and a shared participant inside the
// window, and starts a new one outside it.
func TestRuleFiveJoinsAndWindow(t *testing.T) {
	t.Parallel()

	// Inside the window: a reference-less reply joins.
	idx := threadtest.New()

	_, original := assign(idx, msg("win-base", "Topic", testDate(3, 9)), testDate(20, 12))

	inside := testDate(15, 12) // 5 days before now, inside 14d
	a, id := assign(idx, reply("Re: Topic", testDate(15, 10)), inside)
	if a.IsNew || id != original {
		t.Fatalf("inside-window reply landed in %d (new=%v), want original %d", id, a.IsNew, original)
	}

	// Outside the window: a fresh index with only the original thread.
	idx = threadtest.New()

	_, original = assign(idx, msg("win-base", "Topic", testDate(3, 9)), testDate(20, 12))

	outside := testDate(21, 12) // more than 14d after the thread's last date
	b, id := assign(idx, reply("Re: Topic", testDate(21, 10)), outside)
	if !b.IsNew || id == original {
		t.Fatalf("outside-window reply landed in thread %d, want a new thread", id)
	}
}

// TestRuleFiveRequiresSharedParticipant proves a stranger's reference-less reply
// does not join (rule 5's participant condition).
func TestRuleFiveRequiresSharedParticipant(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, original := assign(idx, msg("part-base", "Topic", testDate(5, 9)), now)

	stranger := reply("Re: Topic", testDate(5, 10))
	stranger.From = senderC
	stranger.To = []string{senderC}

	a, id := assign(idx, stranger, now)
	if !a.IsNew || id == original {
		t.Fatalf("stranger joined thread %d, want a new thread", original)
	}
}

// TestRuleFiveForwardDoesNotJoin proves a forward-only reply prefix is not
// enough to join by subject (plan 2.5, review note 1).
func TestRuleFiveForwardDoesNotJoin(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, original := assign(idx, msg("fwd-base", "Topic", testDate(5, 9)), now)

	forward := reply("Fwd: Topic", testDate(5, 10))

	a, id := assign(idx, forward, now)
	if !a.IsNew || id == original {
		t.Fatalf("forward joined thread %d, want a new thread", original)
	}
}

// TestRuleSixCapSplitsAtHundred proves the cap precedes a join: the 101st
// message starts a new conversation, same normalized subject.
func TestRuleSixCapSplitsAtHundred(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	var first int64

	for i := 0; i < thread.MaxMessages; i++ {
		h := msg(fixtureID("cap", i), "Topic", testDate(5, 9))
		if i > 0 {
			h.InReplyTo = []string{fixtureID("cap", i-1)}
		}

		_, id := assign(idx, h, now)
		if i == 0 {
			first = id
		} else if id != first {
			t.Fatalf("message %d landed in %d, want %d", i, id, first)
		}
	}

	// The 101st references the 100th but must start a new thread.
	overflow := msg(fixtureID("cap", thread.MaxMessages), "Re: Topic", testDate(5, 10))
	overflow.InReplyTo = []string{fixtureID("cap", thread.MaxMessages-1)}

	a, id := assign(idx, overflow, now)
	if !a.IsNew || id == first {
		t.Fatalf("101st message joined the full thread %d, want a new thread", first)
	}
}

// TestMergeMayCrossCap proves a merge (identity repair) is not blocked by the
// cap even when both sides are full (plan 2.5).
func TestMergeMayCrossCap(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	older := fullThread(t, idx, "fulla", now)
	newer := fullThread(t, idx, "fullb", now)

	merge := msg("merge-msg", "Re: Topic", testDate(5, 11))
	merge.References = []string{fixtureID("fulla", 0), fixtureID("fullb", 0)}

	a, winner := assign(idx, merge, now)
	if a.IsNew {
		t.Fatalf("merge created a new thread, want a merge")
	}

	if winner != older {
		t.Fatalf("merge winner = %d, want older %d (newer %d)", winner, older, newer)
	}

	if len(a.Merge) != 1 || a.Merge[0] != newer {
		t.Fatalf("merge losers = %v, want [%d]", a.Merge, newer)
	}

	got, _ := idx.ThreadByID(winner)
	if got.MessageCount <= thread.MaxMessages {
		t.Fatalf("merged thread has %d messages, want it past the cap", got.MessageCount)
	}
}

// fullThread builds a full (MaxMessages) conversation and returns its id.
func fullThread(t *testing.T, idx *threadtest.Index, prefix string, now time.Time) int64 {
	t.Helper()

	var id int64

	for i := 0; i < thread.MaxMessages; i++ {
		h := msg(fixtureID(prefix, i), "Topic", testDate(5, 9))
		if i > 0 {
			h.InReplyTo = []string{fixtureID(prefix, i-1)}
		}

		_, got := assign(idx, h, now)
		id = got
	}

	return id
}

// TestKeysStableAcrossMergeAndLateParent proves a thread key is fixed at
// creation: a late older parent and a merge never change an existing key, and
// the merged-away root still resolves to the winner whose key is the older
// thread's (plan §5).
func TestKeysStableAcrossMergeAndLateParent(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(10, 12)

	_, child := assign(idx, msg("late-child", "Topic", testDate(5, 9)), now)
	childKey := mustThread(t, idx, child).Key

	// A late parent arrives (older date) with no references; it must not
	// retroactively re-root the existing thread.
	lateParent := msg("late-parent", "Topic", testDate(1, 9))
	a, parentID := assign(idx, lateParent, now)
	if !a.IsNew || parentID == child {
		t.Fatalf("late parent joined or re-rooted the child thread")
	}

	if got := mustThread(t, idx, child).Key; got != childKey {
		t.Fatalf("child key changed after late parent: %q -> %q", childKey, got)
	}

	// A later reply merges the two; the older thread (by id) wins, its key
	// stays; the loser's root resolves to the winner.
	older := child
	if parentID < child {
		older = parentID
	}

	olderKey := mustThread(t, idx, older).Key

	merge := msg("late-merge", "Re: Topic", testDate(11, 9))
	merge.References = []string{"late-child", "late-parent"}

	_, winner := assign(idx, merge, now)
	if winner != older {
		t.Fatalf("merge winner = %d, want older %d", winner, older)
	}

	if got := mustThread(t, idx, winner).Key; got != olderKey {
		t.Fatalf("winner key changed after merge: %q -> %q", olderKey, got)
	}

	for _, root := range []string{"late-child", "late-parent"} {
		if got, ok := idx.Ref(root); !ok || got != winner {
			t.Errorf("root %q -> (%d,%v), want winner %d", root, got, ok, winner)
		}
	}
}

// TestRefsFirstSeenWins proves a later message never overwrites an id an
// earlier message owns (plan 2.4).
func TestRefsFirstSeenWins(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, first := assign(idx, msg("seen-1", "Alpha", testDate(5, 9)), now)

	// A second message whose References include the first's id but whose
	// subject differs must not steal the mapping.
	second := msg("seen-2", "Beta", testDate(5, 10))
	second.References = []string{"seen-1"}

	_, secondID := assign(idx, second, now)
	if secondID == first {
		t.Fatalf("subject-mismatched message joined thread %d", first)
	}

	if got, ok := idx.Ref("seen-1"); !ok || got != first {
		t.Fatalf("ref stolen: seen-1 -> (%d,%v), want %d", got, ok, first)
	}
}

// TestSplitDoesNotStealParent proves a parent's own id still resolves to its
// thread after a 100-message split (plan §5).
func TestSplitDoesNotStealParent(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	var root int64

	for i := 0; i < thread.MaxMessages; i++ {
		h := msg(fixtureID("split", i), "Topic", testDate(5, 9))
		if i > 0 {
			h.InReplyTo = []string{fixtureID("split", i-1)}
		}

		_, id := assign(idx, h, now)
		if i == 0 {
			root = id
		}
	}

	// The 101st references the 100th, starting a new thread; the parent's id
	// must still resolve to the original conversation.
	overflow := msg(fixtureID("split", thread.MaxMessages), "Re: Topic", testDate(5, 10))
	overflow.InReplyTo = []string{fixtureID("split", thread.MaxMessages-1)}

	_, split := assign(idx, overflow, now)
	if split == root {
		t.Fatalf("101st did not split")
	}

	if got, ok := idx.Ref(fixtureID("split", thread.MaxMessages-1)); !ok || got != root {
		t.Fatalf("parent id -> (%d,%v), want root %d", got, ok, root)
	}
}

// TestDuplicateMessageIDInFoldersJoins proves a duplicate copy of one Message-ID
// joins the existing thread with its own mapping unchanged (plan 2.4).
func TestDuplicateMessageIDInFoldersJoins(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, first := assign(idx, msg("dup-id", "Hello", testDate(5, 9)), now)

	a, id := assign(idx, msg("dup-id", "Hello", testDate(5, 9)), now)
	if a.IsNew || id != first {
		t.Fatalf("duplicate copy created a thread or moved: id %d (new=%v), want %d", id, a.IsNew, first)
	}
}

// TestAssignIsDeterministic proves Assign depends only on its inputs: the same
// batch in the same order yields identical thread ids and keys (plan §3).
func TestAssignIsDeterministic(t *testing.T) {
	t.Parallel()

	run := func() []string {
		idx := threadtest.New()
		now := testDate(5, 12)

		var keys []string

		batch := []thread.Header{
			msg("det-1", "Topic", testDate(5, 8)),
			msg("det-2", "Re: Topic", testDate(5, 9)),
			msg("det-3", "Topic", testDate(5, 9)),
		}
		batch[1].InReplyTo = []string{"det-1"}

		merge := msg("det-4", "Re: Topic", testDate(5, 10))
		merge.References = []string{"det-1", "det-3"}
		batch = append(batch, merge)

		for _, h := range batch {
			_, id := assign(idx, h, now)

			keys = append(keys, mustThread(t, idx, id).Key)
		}

		return keys
	}

	first := run()
	second := run()

	if len(first) != len(second) {
		t.Fatalf("run lengths differ")
	}

	for i := range first {
		if first[i] != second[i] {
			t.Fatalf("run %d differs at %d: %q vs %q", 0, i, first[i], second[i])
		}
	}
}

// TestDuplicateCopyJoinsAtCap proves a duplicate copy of a message whose
// conversation is at the cap joins it instead of creating a phantom thread
// (review B1, plan 2.4): a copy is the same message in another folder, not the
// 101st message. Both a copy of the root (whose key would collide) and of a
// mid-thread message are covered.
func TestDuplicateCopyJoinsAtCap(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	original := fullThread(t, idx, "fullcopy", now)
	originalKey := mustThread(t, idx, original).Key

	for _, at := range []int{0, thread.MaxMessages / 2} {
		copyID := fixtureID("fullcopy", at)

		h := msg(copyID, "Re: Topic", testDate(5, 11))
		h.InReplyTo = []string{fixtureID("fullcopy", at)}

		a, id := assign(idx, h, now)
		if a.IsNew || id != original {
			t.Fatalf("copy of message %d created thread %d (new=%v), want join of %d", at, id, a.IsNew, original)
		}

		if a.Thread.Key != originalKey {
			t.Errorf("copy of message %d reported key %q, want %q", at, a.Thread.Key, originalKey)
		}

		if got, ok := idx.Ref(copyID); !ok || got != original {
			t.Errorf("copy %d own id -> (%d,%v), want %d", at, got, ok, original)
		}
	}

	if got := idx.LiveThreads(); got != 1 {
		t.Fatalf("%d live threads after copies, want 1", got)
	}

	if got := mustThread(t, idx, original).Key; got != originalKey {
		t.Fatalf("thread key changed after copies: %q -> %q", originalKey, got)
	}
}

// TestDuplicateCopyIsNotCounted proves a copy does not inflate MessageCount: a
// conversation at 99 messages with a duplicate copy still takes the next new
// message, rather than splitting one message early (review B1 nuance).
func TestDuplicateCopyIsNotCounted(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	var first int64

	for i := 0; i < thread.MaxMessages-1; i++ {
		h := msg(fixtureID("count", i), "Topic", testDate(5, 9))
		if i > 0 {
			h.InReplyTo = []string{fixtureID("count", i-1)}
		}

		_, id := assign(idx, h, now)
		if i == 0 {
			first = id
		}
	}

	// A duplicate copy of an early message must not count.
	dup := msg(fixtureID("count", 0), "Topic", testDate(5, 9))
	if _, id := assign(idx, dup, now); id != first {
		t.Fatalf("duplicate copy landed in %d, want %d", id, first)
	}

	if got := mustThread(t, idx, first).MessageCount; got != thread.MaxMessages-1 {
		t.Fatalf("count = %d after duplicate, want %d", got, thread.MaxMessages-1)
	}

	// The genuine 100th message still joins; the 101st splits.
	last := msg(fixtureID("count", thread.MaxMessages-1), "Re: Topic", testDate(5, 9))
	last.InReplyTo = []string{fixtureID("count", thread.MaxMessages-2)}

	if a, id := assign(idx, last, now); a.IsNew || id != first {
		t.Fatalf("100th message landed in %d (new=%v), want %d", id, a.IsNew, first)
	}

	overflow := msg(fixtureID("count", thread.MaxMessages), "Re: Topic", testDate(5, 10))
	overflow.InReplyTo = []string{fixtureID("count", thread.MaxMessages-1)}

	if a, id := assign(idx, overflow, now); !a.IsNew || id == first {
		t.Fatalf("101st message joined %d, want a new thread", first)
	}
}

// TestDuplicateCopyJoinsRegardlessOfSubject proves the duplicate rule precedes
// the subject-match rule: a copy of a message carries the same threading
// identity even if a folder stored a different Subject header, so it joins the
// thread its own id already maps to instead of forking one (plan 2.4).
func TestDuplicateCopyJoinsRegardlessOfSubject(t *testing.T) {
	t.Parallel()

	idx := threadtest.New()
	now := testDate(5, 12)

	_, first := assign(idx, msg("dup-subj", "Hello", testDate(5, 9)), now)

	a, id := assign(idx, msg("dup-subj", "Re: Something else", testDate(5, 10)), now)
	if a.IsNew || id != first {
		t.Fatalf("subject-differing copy landed in %d (new=%v), want %d", id, a.IsNew, first)
	}

	if got := idx.LiveThreads(); got != 1 {
		t.Fatalf("%d live threads after copy, want 1", got)
	}
}
