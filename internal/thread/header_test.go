package thread_test

import (
	"fmt"
	"strings"
	"testing"
	"time"

	"velo/internal/thread"
)

func testDate(day, hour int) time.Time {
	return time.Date(2026, 1, day, hour, 0, 0, 0, time.UTC)
}

// TestSyntheticMessageID proves the synthetic id is deterministic, namespaced,
// and distinct across date, sender and subject (plan §5).
func TestSyntheticMessageID(t *testing.T) {
	t.Parallel()

	base := thread.Header{
		Subject: "Hello",
		Date:    testDate(5, 9),
		From:    senderA,
	}

	id := thread.MessageID(base)
	if !strings.HasPrefix(id, "velo-synthetic:") {
		t.Fatalf("synthetic id %q is not namespaced", id)
	}

	if again := thread.MessageID(base); again != id {
		t.Fatalf("synthetic id not stable: %q then %q", id, again)
	}

	variants := map[string]thread.Header{
		"date":    {Subject: "Hello", Date: testDate(6, 9), From: senderA},
		"sender":  {Subject: "Hello", Date: testDate(5, 9), From: senderB},
		"subject": {Subject: "Goodbye", Date: testDate(5, 9), From: senderA},
	}

	for name, h := range variants {
		if other := thread.MessageID(h); other == id {
			t.Errorf("synthetic id did not change with %s: %q", name, other)
		}
	}

	// A real Message-ID always wins, angle brackets stripped.
	realHeader := base
	realHeader.MessageID = " <msg-1@fixture> "

	if got := thread.MessageID(realHeader); got != "msg-1@fixture" {
		t.Errorf("MessageID(real) = %q, want the stripped real id", got)
	}
}

// TestSyntheticMessageIDDistinct proves distinct messages get distinct
// synthetic ids, so they never merge by accident.
func TestSyntheticMessageIDDistinct(t *testing.T) {
	t.Parallel()

	seen := make(map[string]struct{})

	for day := 1; day <= 5; day++ {
		h := thread.Header{Subject: "Hello", Date: testDate(day, 9), From: senderA}

		id := thread.MessageID(h)
		if _, dup := seen[id]; dup {
			t.Fatalf("synthetic id collided for day %d: %q", day, id)
		}

		seen[id] = struct{}{}
	}
}

// TestReferenceSet proves the reference set is own id first, then In-Reply-To,
// then the last 20 of References, de-duplicated and order-stable (plan 2.4).
func TestReferenceSet(t *testing.T) {
	t.Parallel()

	h := thread.Header{
		MessageID: "c",
		InReplyTo: []string{"<b>"},
		References: []string{
			"a", "b", "c", // own id and reply-to duplicate must collapse
			"d",
		},
	}

	got := thread.ReferenceSet(h)
	want := []string{"c", "b", "a", "d"}

	if strings.Join(got, ",") != strings.Join(want, ",") {
		t.Fatalf("ReferenceSet = %v, want %v", got, want)
	}
}

// TestReferenceSetAngleBrackets proves a multi-id header with angle brackets
// and separators parses into bare ids.
func TestReferenceSetAngleBrackets(t *testing.T) {
	t.Parallel()

	h := thread.Header{MessageID: "own", InReplyTo: []string{"<a1>", "<a2>"}}

	got := thread.ReferenceSet(h)
	if strings.Join(got, ",") != "own,a1,a2" {
		t.Fatalf("ReferenceSet = %v, want own,a1,a2", got)
	}
}

// TestReferenceSetCapsAt20 proves only the last 20 References entries are kept.
func TestReferenceSetCapsAt20(t *testing.T) {
	t.Parallel()

	refs := make([]string, 0, 30)
	for i := 0; i < 30; i++ {
		refs = append(refs, fmt.Sprintf("id%02d", i))
	}

	h := thread.Header{MessageID: "own", References: refs}

	got := thread.ReferenceSet(h)

	// own id plus the last 20 references.
	if len(got) != 21 {
		t.Fatalf("ReferenceSet has %d ids, want 21: %v", len(got), got)
	}

	if got[1] != refs[10] {
		t.Errorf("first kept reference = %q, want %q", got[1], refs[10])
	}

	if got[len(got)-1] != refs[29] {
		t.Errorf("last reference = %q, want %q", got[len(got)-1], refs[29])
	}
}

// TestKeyEncoding proves the key is URL-safe, fixed length, stable for one
// root and distinct for distinct roots (plan §5).
func TestKeyEncoding(t *testing.T) {
	t.Parallel()

	k := thread.Key("root-1@fixture")
	if len(k) != 22 {
		t.Errorf("key length = %d, want 22 (16 bytes base64url unpadded)", len(k))
	}

	if strings.ContainsAny(k, "+/=") || k != strings.TrimSpace(k) {
		t.Errorf("key %q is not URL-safe unpadded base64url", k)
	}

	if again := thread.Key("root-1@fixture"); again != k {
		t.Errorf("key not stable: %q then %q", k, again)
	}

	if other := thread.Key("root-2@fixture"); other == k {
		t.Errorf("distinct roots produced the same key %q", k)
	}
}
