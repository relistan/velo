package search_test

import (
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/search"
	"velo/internal/search/searchtest"
)

// imapCases is the query set whose server plan is golden-pinned: expressible
// keys, the dropped-term record and the scope choice (plan §5).
func imapCases() map[string]string {
	return map[string]string{
		"text":             "hello",
		"phrase":           `"exact phrase"`,
		"headers":          "from:ann to:bob cc:carol bcc:dave subject:report",
		"flags":            "is:unread is:read is:starred",
		"dates":            "before:2026/01/02 after:2026/01/02",
		"relative":         "older_than:7d newer_than:2m",
		"sizes":            "larger:5M smaller:200K",
		"messageid":        "rfc822msgid:abc@x",
		"or":               "from:ann OR hello",
		"or_flags":         "is:starred OR is:read",
		"neg":              "-subject:x",
		"in_inbox":         "in:inbox hello",
		"in_union":         "in:inbox in:sent hi",
		"label":            `label:"My Folder" body`,
		"drop_attachment":  "has:attachment from:ann",
		"drop_filename":    "filename:pdf subject:x",
		"refuse_attach_or": "has:attachment OR from:ann",
		"refuse_neg":       "-filename:pdf",
		"refuse_group":     "-(has:attachment OR from:ann)",
		"refuse_neg_scope": "-in:inbox",
		"dup_larger":       "larger:5M larger:1M",
		"dup_smaller":      "smaller:1M smaller:200K",
		"dup_after":        "after:2026/01/02 after:2026/03/02",
		"dup_before":       "before:2026/01/02 before:2026/03/02",
	}
}

// TestIMAPGoldens pins the criteria rendering and the full ServerPlan for each
// case. Regenerate with `go test ./internal/search -update` and review the diff
// (TESTING §6.2).
func TestIMAPGoldens(t *testing.T) {
	t.Parallel()

	for name, in := range imapCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			plan := search.Parse(in, fixedOptions()).IMAP()

			rendered := map[string]string{
				"pass":     boolStr(plan.ServerPass),
				"complete": boolStr(plan.Complete),
				"dropped":  strings.Join(plan.Dropped, ","),
				"scope":    scopeStr(plan.Scope),
				"criteria": plan.Criteria.String(),
			}

			autogold.ExpectFile(t, rendered,
				autogold.Dir(searchtest.GoldensDir()), autogold.Name("imap_"+name))
		})
	}
}

// TestIMAPExpressibility pins the soundness rule (plan §2, §5): an
// unexpressible term is dropped, with Complete false, only in a positive
// top-level conjunction; under OR or a negation the translation refuses.
func TestIMAPExpressibility(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		in       string
		pass     bool
		complete bool
		dropped  int
	}{
		{"plain text", "hello", true, true, 0},
		{"attachment in conjunction", "has:attachment from:ann", true, false, 1},
		{"filename in conjunction", "filename:pdf hello", true, false, 1},
		{"attachment under OR", "has:attachment OR from:ann", false, false, 0},
		{"filename negated", "-filename:pdf", false, false, 0},
		{"attachment in negated group", "-(has:attachment OR from:ann)", false, false, 0},
		{"messageid expressible", "rfc822msgid:abc@x", true, true, 0},
		{"messageid under OR", "rfc822msgid:abc@x OR from:ann", true, true, 0},
		{"negated header expressible", "-from:ann", true, true, 0},
		{"two drops", "has:attachment filename:pdf from:ann", true, false, 2},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			plan := search.Parse(tc.in, fixedOptions()).IMAP()
			if plan.ServerPass != tc.pass {
				t.Errorf("%q ServerPass = %v, want %v", tc.in, plan.ServerPass, tc.pass)
			}

			if plan.Complete != tc.complete {
				t.Errorf("%q Complete = %v, want %v", tc.in, plan.Complete, tc.complete)
			}

			if len(plan.Dropped) != tc.dropped {
				t.Errorf("%q Dropped = %v, want %d", tc.in, plan.Dropped, tc.dropped)
			}

			if !plan.ServerPass && plan.Criteria.String() != "" {
				t.Errorf("%q refused but carried criteria: %s", tc.in, plan.Criteria.String())
			}
		})
	}
}

// TestIMAPDuplicateKeysIntersect pins review B2: two positive date/size terms
// of the same kind are a conjunction, so the server criteria must keep the
// tighter bound (as the SQL side ANDs both), not the last one typed. Both term
// orders must give the same criteria, and SQL and IMAP must agree on which
// rows the tighter bound admits.
func TestIMAPDuplicateKeysIntersect(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		a    string // one term order
		b    string // the same conjunction, terms swapped
		want string // the criteria the tighter bound must produce
		rows int    // the rows the SQL side matches on the fixture (default scope)
	}{
		{"larger", "larger:2M larger:1M", "larger:1M larger:2M", "LARGER 2097152", 1},
		{"smaller", "smaller:200 smaller:1M", "smaller:1M smaller:200", "SMALLER 200", 1},
		{"after", "after:2026/01/05 after:2026/01/01", "after:2026/01/01 after:2026/01/05", "SINCE 05-Jan-2026", 1},
		{"before", "before:2026/01/25 before:2026/01/05", "before:2026/01/05 before:2026/01/25", "BEFORE 05-Jan-2026", 1},
	}

	db := openCacheShape(t)
	t.Cleanup(func() { _ = db.Close() })

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			for _, in := range [2]string{tc.a, tc.b} {
				plan := search.Parse(in, fixedOptions()).IMAP()
				if !plan.ServerPass || !plan.Complete {
					t.Fatalf("%q: ServerPass=%v Complete=%v, want both true",
						in, plan.ServerPass, plan.Complete)
				}

				if got := plan.Criteria.String(); got != tc.want {
					t.Errorf("%q criteria = %q, want %q", in, got, tc.want)
				}
			}

			// The SQL side ANDs both bounds, so it must admit exactly the rows the
			// tighter IMAP bound admits.
			if got := countRows(t, db, search.Parse(tc.a, fixedOptions()).SQL()); got != tc.rows {
				t.Errorf("%q matched %d rows, want %d", tc.a, got, tc.rows)
			}
		})
	}
}

// TestIMAPZeroSizeIsUnexpressible pins review non-blocking 1: a zero size
// threshold cannot be sent (Criteria omits zero-valued keys, so the server would
// return everything), so it behaves like has:attachment — dropped in a positive
// conjunct with Complete false, refused under OR or a negation.
func TestIMAPZeroSizeIsUnexpressible(t *testing.T) {
	t.Parallel()

	drop := search.Parse("larger:0 from:ann", fixedOptions()).IMAP()
	if !drop.ServerPass || drop.Complete {
		t.Errorf("larger:0 conjunct: ServerPass=%v Complete=%v, want true/false",
			drop.ServerPass, drop.Complete)
	}

	if got, want := drop.Criteria.String(), `HEADER From "ann"`; got != want {
		t.Errorf("larger:0 criteria = %q, want only the expressible term %q", got, want)
	}

	if len(drop.Dropped) != 1 || drop.Dropped[0] != "larger:0" {
		t.Errorf("dropped = %v, want [larger:0]", drop.Dropped)
	}

	for _, in := range []string{"larger:0 OR from:ann", "-smaller:0"} {
		plan := search.Parse(in, fixedOptions()).IMAP()
		if plan.ServerPass {
			t.Errorf("%q: ServerPass = true, want a refused pass", in)
		}

		if plan.Criteria.String() != "" {
			t.Errorf("%q refused but carried criteria: %s", in, plan.Criteria.String())
		}
	}
}

// scopeStr renders a ScopeSpec for goldens.
func scopeStr(s search.ScopeSpec) string {
	parts := make([]string, 0, 4)
	if s.Default {
		parts = append(parts, "default")
	}

	if s.Anywhere {
		parts = append(parts, "anywhere")
	}

	if len(s.Roles) > 0 {
		parts = append(parts, "roles="+strings.Join(s.Roles, ","))
	}

	if len(s.Labels) > 0 {
		parts = append(parts, "labels="+strings.Join(s.Labels, ","))
	}

	return strings.Join(parts, " ")
}

// boolStr renders a bool for goldens.
func boolStr(b bool) string {
	if b {
		return "true"
	}

	return "false"
}
