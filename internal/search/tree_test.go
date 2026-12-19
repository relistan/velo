package search_test

import (
	"strings"
	"testing"

	"velo/internal/search"
)

// TestNothingNeverMatches pins the node a term with no local source compiles
// to: `bcc:` is not cached (SPEC §12.2), so its SQL predicate is the Nothing
// node, which matches no row and renders as the term it stands for (review note
// 5). The server pass is what finds bcc matches.
func TestNothingNeverMatches(t *testing.T) {
	t.Parallel()

	// bcc: is the one term whose local translation is Nothing.
	clause := search.Parse("bcc:dave", fixedOptions()).SQL()
	if !strings.Contains(clause.SQL, "1=0") {
		t.Fatalf("bcc: SQL = %q, want a never-matching predicate", clause.SQL)
	}

	if len(clause.Args) != 0 {
		t.Fatalf("bcc: bound %v, want none", clause.Args)
	}

	// In a conjunction bcc: narrows to nothing locally, whatever else matches.
	if got := countRowsFromQuery(t, "bcc:dave hello"); got != 0 {
		t.Errorf("bcc:dave hello matched %d rows, want 0", got)
	}

	// The type itself: an empty-style tree holding only Nothing compiles to 1=0
	// and renders canonically so a re-parse is still a tree.
	nothing := &search.Nothing{Reason: "bcc is not cached"}
	if got := nothing.String(); got != "none:bcc is not cached" {
		t.Errorf("Nothing.String() = %q, want %q", got, "none:bcc is not cached")
	}

	if got := search.DebugString(nothing); got != `Nothing("bcc is not cached")` {
		t.Errorf("DebugString(Nothing) = %q", got)
	}

	direct := (&search.Query{Root: nothing}).SQL()
	if !strings.Contains(direct.SQL, "1=0") {
		t.Errorf("Nothing SQL = %q, want a never-matching predicate", direct.SQL)
	}
}

// countRowsFromQuery compiles a query and counts its matches on the fixture.
func countRowsFromQuery(t *testing.T, in string) int {
	t.Helper()

	db := openCacheShape(t)
	t.Cleanup(func() { _ = db.Close() })

	return countRows(t, db, search.Parse(in, fixedOptions()).SQL())
}
