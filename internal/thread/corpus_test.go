package thread_test

import (
	"testing"

	"velo/internal/thread/threadtest"
)

// TestCorpus runs the shared fixture corpus. Each case asserts the partition
// (which messages share a conversation) and, where it matters, that a
// referenced id still resolves to the expected conversation — never a literal
// key (TESTING §4.2, plan §5).
func TestCorpus(t *testing.T) {
	t.Parallel()

	threadtest.RunCorpus(t)
}

// TestCorpusIsCapped proves the fixture set stays near the plan's ~100-case cap
// (SPEC §19: "capped at about 100 cases") and is not empty, so it cannot grow
// without bound or silently disappear.
func TestCorpusIsCapped(t *testing.T) {
	t.Parallel()

	cases, err := threadtest.LoadCorpus(threadtest.CorpusPath())
	if err != nil {
		t.Fatalf("load corpus: %v", err)
	}

	if len(cases) == 0 {
		t.Fatal("corpus is empty")
	}

	if len(cases) > 100 {
		t.Fatalf("corpus has %d cases, want at most 100", len(cases))
	}
}
