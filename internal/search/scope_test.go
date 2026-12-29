package search_test

import (
	"strings"
	"testing"

	"velo/internal/search"
)

// TestScopeAccessorsAgreeWithIMAP proves the exported display helpers are the
// same tree property IMAP()'s scope uses, so matching and display cannot
// disagree (029 plan-review note 6): for in:spam / in:anywhere / a negated role,
// LiftsJunkTrash agrees with the plan's scope, and HasTextTerm agrees with
// whether any criteria were emitted.
func TestScopeAccessorsAgreeWithIMAP(t *testing.T) {
	t.Parallel()

	cases := []struct {
		query      string
		lifts      bool
		hasText    bool
		spamInPlan bool
	}{
		{query: "in:spam invoice", lifts: true, hasText: true, spamInPlan: true},
		{query: "in:anywhere invoice", lifts: true, hasText: true},
		{query: "-in:spam invoice", lifts: false, hasText: true},
		{query: "invoice", lifts: false, hasText: true},
		{query: "is:unread", lifts: false, hasText: false},
		{query: "larger:1M", lifts: false, hasText: false},
		{query: "has:attachment", lifts: false, hasText: false},
		{query: "from:ann", lifts: false, hasText: true},
		{query: "subject:x OR is:read", lifts: false, hasText: true},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.query, func(t *testing.T) {
			t.Parallel()

			q := search.Parse(tc.query, fixedOptions())

			if got := q.LiftsJunkTrash(); got != tc.lifts {
				t.Errorf("LiftsJunkTrash() = %v, want %v", got, tc.lifts)
			}

			if got := q.HasTextTerm(); got != tc.hasText {
				t.Errorf("HasTextTerm() = %v, want %v", got, tc.hasText)
			}

			plan := q.IMAP()

			if tc.spamInPlan {
				found := false

				for _, r := range plan.Scope.Roles {
					if r == "junk" {
						found = true
					}
				}

				if !found {
					t.Errorf("IMAP scope roles = %v, want junk", plan.Scope.Roles)
				}
			}

			// The two accessors cannot disagree about whether a pass is
			// warranted: a text-ish query that translates soundly carries a
			// TEXT or HEADER key, so the pass the api submits has something to
			// search with.
			if tc.hasText && plan.ServerPass && !strings.Contains(plan.Criteria.String(), `"`) {
				t.Errorf("HasTextTerm true but criteria carries no text value: %s", plan.Criteria.String())
			}
		})
	}
}

// TestScopeAccessorsNilQuery proves the accessors tolerate a nil query, which the
// api's non-search paths may hand them.
func TestScopeAccessorsNilQuery(t *testing.T) {
	t.Parallel()

	var q *search.Query

	if q.LiftsJunkTrash() || q.HasTextTerm() {
		t.Error("nil query should report neither property")
	}
}

// TestScopeLabels proves the label-scope accessor collects the positive folder
// names the display side resolves against folder roles (029 review B2): a
// `label:`/`in:<name>` counts, a role/anywhere scope does not, and a negation
// does not widen reach.
func TestScopeLabels(t *testing.T) {
	t.Parallel()

	cases := []struct {
		query string
		want  []string
	}{
		{query: "label:Junk quokka", want: []string{"Junk"}},
		{query: "in:Archive quokka", want: []string{"Archive"}},
		{query: "label:a label:b", want: []string{"a", "b"}},
		{query: "in:spam quokka", want: nil},
		{query: "in:anywhere quokka", want: nil},
		{query: "label:a OR label:b", want: []string{"a", "b"}},
		{query: "-label:a quokka", want: nil},
		{query: "--label:a quokka", want: []string{"a"}},
		{query: "quokka", want: nil},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.query, func(t *testing.T) {
			t.Parallel()

			q := search.Parse(tc.query, fixedOptions())

			got := q.ScopeLabels()
			if len(got) != len(tc.want) {
				t.Fatalf("ScopeLabels() = %v, want %v", got, tc.want)
			}

			for i := range tc.want {
				if got[i] != tc.want[i] {
					t.Errorf("ScopeLabels() = %v, want %v", got, tc.want)
				}
			}
		})
	}
}

// TestCacheCanAnswer proves only bare words and bcc: require the server.
func TestCacheCanAnswer(t *testing.T) {
	t.Parallel()

	cases := []struct {
		query string
		want  bool
	}{
		{"", true},
		{"from:ann to:bob cc:carol subject:x", true},
		{"has:attachment filename:pdf is:unread larger:1M before:2026/01/02 in:inbox", true},
		{"-from:ann OR subject:x", true},
		{"rfc822msgid:abc@x", true},
		{"invoice", false},
		{`"exact phrase"`, false},
		{"from:ann invoice", false},
		{"-invoice", false},
		{"from:ann OR invoice", false},
		{"bcc:dave", false},
		{"-(subject:x OR bcc:dave)", false},
	}

	for _, tc := range cases {
		t.Run(tc.query, func(t *testing.T) {
			t.Parallel()

			if got := search.Parse(tc.query, fixedOptions()).CacheCanAnswer(); got != tc.want {
				t.Errorf("CacheCanAnswer(%q) = %v, want %v", tc.query, got, tc.want)
			}
		})
	}
}
