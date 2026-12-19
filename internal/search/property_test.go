package search_test

import (
	"strings"
	"testing"

	"pgregory.net/rapid"

	"velo/internal/search"
)

// genQueryDraws a random query as a token soup: operator words, quoted phrases,
// parentheses, minus signs, OR, hostile characters and whitespace. It is
// deliberately unstructured so it exercises the total-parse path (plan §5).
//
// Half the draws are prefixed with a real operator (including `rfc822msgid:`,
// whose 14-character name random soup can never spell) so the round-trip
// invariant is exercised through the field-value path, quoted values and all.
func genQueryDraws(t *rapid.T) string {
	soup := rapid.StringMatching(`[A-Za-z0-9:"()\-*'_@/.\x20]{0,40}`).Draw(t, "query")
	if !rapid.Bool().Draw(t, "prefixed") {
		return soup
	}

	prefix := rapid.SampledFrom([]string{
		"rfc822msgid:", "subject:", "from:", "to:", "cc:", "bcc:", "filename:",
		"label:", "in:", "is:", "has:", "larger:", "smaller:", "before:",
		"after:", "older_than:", "newer_than:", "-",
	}).Draw(t, "prefix")

	if rapid.Bool().Draw(t, "quoted") {
		return prefix + `"` + soup + `"`
	}

	return prefix + soup
}

// TestPropertyTotalParseAndInvariants checks what must hold for any input
// (plan §5, TESTING §3.4): Parse never panics, the SQL placeholder count always
// equals the argument count, String() re-parses to the same tree, and the IMAP
// plan never claims a server pass with empty criteria when it refuses.
func TestPropertyTotalParseAndInvariants(t *testing.T) {
	t.Parallel()

	rapid.Check(t, func(rt *rapid.T) {
		in := genQueryDraws(rt)

		q := search.Parse(in, fixedOptions())

		clause := q.SQL()
		if got, want := strings.Count(clause.SQL, "?"), len(clause.Args); got != want {
			rt.Fatalf("query %q: %d placeholders, %d args (SQL %s)", in, got, want, clause.SQL)
		}

		// Canonical String() re-parses to the same structure.
		again := search.Parse(q.String(), fixedOptions())
		if search.DebugString(again.Root) != search.DebugString(q.Root) {
			rt.Fatalf("query %q: String %q re-parsed to\n  %s\nwant\n  %s",
				in, q.String(), search.DebugString(again.Root), search.DebugString(q.Root))
		}

		plan := q.IMAP()
		if !plan.ServerPass && plan.Criteria.String() != "" {
			rt.Fatalf("query %q: refused pass but carried criteria %q", in, plan.Criteria.String())
		}
	})
}
