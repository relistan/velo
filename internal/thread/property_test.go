package thread_test

import (
	"fmt"
	"testing"
	"time"

	"pgregory.net/rapid"

	"velo/internal/thread"
	"velo/internal/thread/threadtest"
)

// generatedMessage is one node of a generated reply DAG: it references an
// earlier node (or nothing) via In-Reply-To, exactly as a real reply chain does.
type generatedMessage struct {
	subject string
	parent  int // index of the referenced earlier message, -1 for a root
}

// genDAG draws a small reply forest with indices in creation order. Each message
// either starts a root or replies to an earlier one, so the set is acyclic.
func genDAG(rt *rapid.T) []generatedMessage {
	count := rapid.IntRange(1, 24).Draw(rt, "count")

	out := make([]generatedMessage, count)
	for i := range out {
		out[i].parent = rapid.IntRange(-1, i-1).Draw(rt, fmt.Sprintf("parent-%d", i))

		// Mostly one topic, occasionally a reply prefix, so normalization and
		// the subject-change split both see traffic.
		subject := "Topic"
		if rapid.Bool().Draw(rt, fmt.Sprintf("prefix-%d", i)) {
			subject = rapid.SampledFrom([]string{"Re: Topic", "Fwd: Topic", "[list] Re: Topic"}).Draw(rt, fmt.Sprintf("subject-%d", i))
		}

		out[i].subject = subject
	}

	return out
}

// TestPropertyReplyDAG checks the invariants that must hold for any generated
// reply DAG assigned in a random order (SPEC §10, plan §3, §5): every message
// is mapped, no live conversation exceeds the cap, and a conversation's key is
// fixed once created. It also checks NormalizeSubject idempotence on the
// generated subjects. rapid prints the seed on failure (TESTING §3.4).
func TestPropertyReplyDAG(t *testing.T) {
	t.Parallel()

	rapid.Check(t, func(rt *rapid.T) {
		dag := genDAG(rt)

		// A random assignment order: a reply may arrive before its parent.
		order := rapid.Permutation(indices(len(dag))).Draw(rt, "order")

		idx := threadtest.New()
		now := time.Date(2026, 1, 5, 12, 0, 0, 0, time.UTC)

		keys := make(map[int64]string)

		for i, at := range order {
			m := dag[at]
			h := thread.Header{
				MessageID: fmt.Sprintf("gen-%d@fixture", at),
				Subject:   m.subject,
				Date:      now.Add(time.Duration(i) * time.Minute),
				From:      senderA,
				To:        []string{senderB},
			}

			if m.parent >= 0 {
				h.InReplyTo = []string{fmt.Sprintf("gen-%d@fixture", m.parent)}
			}

			_, id := idx.Assign(h, now.Add(time.Duration(i)*time.Minute))

			// Every message's own id must be mapped.
			if _, ok := idx.Ref(h.MessageID); !ok {
				rt.Fatalf("message %q unmapped after assignment", h.MessageID)
			}

			got, ok := idx.ThreadByID(id)
			if !ok {
				rt.Fatalf("thread %d missing after assignment", id)
			}

			if prev, seen := keys[id]; seen {
				if got.Key != prev {
					rt.Fatalf("thread %d key changed: %q -> %q", id, prev, got.Key)
				}
			} else {
				keys[id] = got.Key
			}

			if got.MessageCount > thread.MaxMessages {
				rt.Fatalf("thread %d has %d messages, over the cap", id, got.MessageCount)
			}

			// NormalizeSubject must be idempotent on what we feed it.
			norm, _ := thread.NormalizeSubject(h.Subject)

			again, repl := thread.NormalizeSubject(norm)
			if again != norm {
				rt.Fatalf("NormalizeSubject not idempotent: %q -> %q -> %q", h.Subject, norm, again)
			}

			if repl {
				rt.Fatalf("NormalizeSubject reported a reply prefix on normalized %q", norm)
			}
		}
	})
}

func indices(n int) []int {
	out := make([]int, n)
	for i := range out {
		out[i] = i
	}

	return out
}
