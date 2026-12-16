package search_test

import (
	"testing"
	"time"

	"velo/internal/search"
)

// fixedOptions pins the reference instant and calendar zone so dates and sizes
// translate exactly (TESTING §3.1). It is UTC with a mid-month instant so day
// arithmetic has no boundary surprises.
func fixedOptions() search.Options {
	return search.Options{
		Now:      time.Date(2026, 3, 15, 12, 0, 0, 0, time.UTC),
		Location: time.UTC,
	}
}

// TestParseOperators pins one case per SPEC §11.1 operator: the tree shape and
// the canonical rendering both. A single operator must produce a tree whose
// String() re-parses to the same shape (plan §5).
func TestParseOperators(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string // search.DebugString of the parsed root
	}{
		{"word", "hello", `And(Text("hello",false))`},
		{"phrase", `"exact phrase"`, `And(Text("exact phrase",true))`},
		{"from", "from:ann", `And(Field(0,"ann",false))`},
		{"to", "to:bob", `And(Field(1,"bob",false))`},
		{"cc", "cc:carol", `And(Field(2,"carol",false))`},
		{"bcc", "bcc:dave", `And(Field(3,"dave",false))`},
		{"subject", "subject:report", `And(Field(4,"report",false))`},
		{"has attachment", "has:attachment", `And(HasAttachment())`},
		{"filename", "filename:pdf", `And(Filename("pdf"))`},
		{"is unread", "is:unread", `And(Flag(0))`},
		{"is read", "is:read", `And(Flag(1))`},
		{"is starred", "is:starred", `And(Flag(2))`},
		{"in inbox", "in:inbox", `And(Scope(0,"inbox",""))`},
		{"in sent", "in:sent", `And(Scope(0,"sent",""))`},
		{"in drafts", "in:drafts", `And(Scope(0,"drafts",""))`},
		{"in spam", "in:spam", `And(Scope(0,"junk",""))`},
		{"in trash", "in:trash", `And(Scope(0,"trash",""))`},
		{"in anywhere", "in:anywhere", `And(Scope(2,"",""))`},
		{"in folder name", "in:Projects", `And(Scope(1,"","Projects"))`},
		{"label", "label:Work", `And(Scope(1,"","Work"))`},
		{"before", "before:2026/01/02", `And(Date(0,"2026-01-02T00:00:00Z","0001-01-01T00:00:00Z",0,""))`},
		{"after", "after:2026-01-02", `And(Date(1,"2026-01-02T00:00:00Z","0001-01-01T00:00:00Z",0,""))`},
		{"older_than", "older_than:7d", `And(Date(2,"0001-01-01T00:00:00Z","2026-03-08T12:00:00Z",7,"7d"))`},
		{"newer_than", "newer_than:2m", `And(Date(3,"0001-01-01T00:00:00Z","2026-01-14T12:00:00Z",60,"2m"))`},
		{"larger", "larger:5M", `And(Size(0,5242880,"5M"))`},
		{"smaller", "smaller:200K", `And(Size(1,204800,"200K"))`},
		{"rfc822msgid", "rfc822msgid:abc@x", `And(MessageID("abc@x"))`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			q := search.Parse(tc.in, fixedOptions())
			if got := search.DebugString(q.Root); got != tc.want {
				t.Fatalf("Parse(%q) = %s, want %s", tc.in, got, tc.want)
			}

			// Canonical String() must re-parse to the same tree.
			again := search.Parse(q.String(), fixedOptions())
			if got := search.DebugString(again.Root); got != tc.want {
				t.Fatalf("re-parse of %q (%q) = %s, want %s", q.String(), tc.in, got, tc.want)
			}
		})
	}
}

// TestParseBoolean pins implicit AND, OR binding and grouping: OR is looser than
// the implicit AND, so `a b OR c` is `(a AND b) OR c`.
func TestParseBoolean(t *testing.T) {
	t.Parallel()

	cases := []struct {
		in   string
		want string
	}{
		{"a b", `And(Text("a",false),Text("b",false))`},
		{"a OR b", `And(Or(Text("a",false),Text("b",false)))`},
		{"a OR b OR c", `And(Or(Text("a",false),Text("b",false),Text("c",false)))`},
		{"a b OR c", `And(Or(And(Text("a",false),Text("b",false)),Text("c",false)))`},
		{"(a OR b) c", `And(Or(Text("a",false),Text("b",false)),Text("c",false))`},
		{"-a", `And(Not(Text("a",false)))`},
		{"-subject:x", `And(Not(Field(4,"x",false)))`},
		{"-(a OR b)", `And(Not(Or(Text("a",false),Text("b",false))))`},
		{"a -b", `And(Text("a",false),Not(Text("b",false)))`},
		{"from:ann OR hello", `And(Or(Field(0,"ann",false),Text("hello",false)))`},
	}

	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			q := search.Parse(tc.in, fixedOptions())
			if got := search.DebugString(q.Root); got != tc.want {
				t.Fatalf("Parse(%q) = %s, want %s", tc.in, got, tc.want)
			}

			if got := search.DebugString(search.Parse(q.String(), fixedOptions()).Root); got != tc.want {
				t.Fatalf("re-parse of %q = %s, want %s", q.String(), got, tc.want)
			}
		})
	}
}

// TestParseTotal proves parsing never errors, panics or drops a term for
// malformed input: each case parses to a tree and the whole term survives as
// text (plan §2, §5).
func TestParseTotal(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		in   string
		want string
	}{
		{"empty", "", "And()"},
		{"unknown operator", "unknown:op", `And(Text("unknown:op",false))`},
		{"before yesterday", "before:yesterday", `And(Text("before:yesterday",false))`},
		{"larger big", "larger:big", `And(Text("larger:big",false))`},
		{"lone minus", "-", "And()"},
		{"dangling minus", "foo -", `And(Text("foo",false))`},
		{"empty subject", "subject:", `And(Text("subject:",false))`},
		{"dangling field value", "from:to:", `And(Text("from:to:",false))`},
		{"stray paren", "a ) b", `And(Text("a",false),Text("b",false))`},
		{"unclosed paren", "foo ( bar", `And(Text("foo",false),Text("bar",false))`},
		{"unterminated quote", `"unterminated`, `And(Text("unterminated",true))`},
		{"lone OR", "OR", "And()"},
		{"trailing OR", "foo OR", `And(Text("foo",false))`},
		{"bad date", "after:2026/13/40", `And(Text("after:2026/13/40",false))`},
		{"bad relative", "older_than:3q", `And(Text("older_than:3q",false))`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := search.DebugString(search.Parse(tc.in, fixedOptions()).Root)
			if got != tc.want {
				t.Fatalf("Parse(%q) = %s, want %s", tc.in, got, tc.want)
			}
		})
	}
}

// TestParseCaseAndWhitespace pins case-insensitive operator names and in:/is:
// values while text keeps its case.
func TestParseCaseAndWhitespace(t *testing.T) {
	t.Parallel()

	q := search.Parse("FROM:Ann IS:Unread IN:Spam   hello", fixedOptions())
	want := `And(Field(0,"Ann",false),Flag(0),Scope(0,"junk",""),Text("hello",false))`
	if got := search.DebugString(q.Root); got != want {
		t.Fatalf("Parse = %s, want %s", got, want)
	}
}

// TestParseRelativeUnits pins the day arithmetic of every relative unit against
// the injected Now (plan §2, doc.go).
func TestParseRelativeUnits(t *testing.T) {
	t.Parallel()

	cases := map[string]int{"1d": 1, "2w": 14, "1m": 30, "1y": 365, "0d": 0}
	for in, days := range cases {
		t.Run(in, func(t *testing.T) {
			t.Parallel()

			q := search.Parse("older_than:"+in, fixedOptions())
			d, ok := q.Root.(*search.And).Children[0].(*search.Date)
			if !ok || d.Days != days {
				t.Fatalf("older_than:%s days = %v, want %d", in, d, days)
			}
		})
	}
}

// TestParseAbsoluteDateZone pins absolute dates resolving in Options.Location
// (plan §2, review note 1): before:/after: keep the calendar day the user typed
// in the injected zone, not a UTC-shifted day.
func TestParseAbsoluteDateZone(t *testing.T) {
	t.Parallel()

	berlin, err := time.LoadLocation("Europe/Berlin")
	if err != nil {
		t.Skipf("zone database unavailable: %v", err)
	}

	opts := search.Options{Now: time.Date(2026, 3, 15, 12, 0, 0, 0, berlin), Location: berlin}

	d, ok := search.Parse("before:2026/01/02", opts).Root.(*search.And).Children[0].(*search.Date)
	if !ok {
		t.Fatalf("before: did not parse to a Date")
	}

	if got := d.Time.Format("2006/01/02 15:04 Z07:00"); got != "2026/01/02 00:00 +01:00" {
		t.Errorf("before:2026/01/02 in Berlin = %s, want 2026/01/02 00:00 +01:00", got)
	}

	// The canonical rendering keeps the typed day, and the IMAP criteria too.
	if got := d.String(); got != "before:2026/01/02" {
		t.Errorf("String() = %q, want before:2026/01/02", got)
	}

	plan := search.Parse("before:2026/01/02", opts).IMAP()
	if got := plan.Criteria.String(); got != "BEFORE 02-Jan-2026" {
		t.Errorf("IMAP criteria = %q, want BEFORE 02-Jan-2026", got)
	}
}

// TestParseRelativeBoundaryDay pins the boundary day of a relative age (plan §5,
// review note 2): older_than:7d against Now = 15 Mar 12:00 cuts at 08 Mar 12:00
// locally, while the IMAP day granularity is BEFORE 08-Mar.
func TestParseRelativeBoundaryDay(t *testing.T) {
	t.Parallel()

	opts := fixedOptions()
	q := search.Parse("older_than:7d", opts)

	d, ok := q.Root.(*search.And).Children[0].(*search.Date)
	if !ok {
		t.Fatalf("older_than: did not parse to a Date")
	}

	want := time.Date(2026, 3, 8, 12, 0, 0, 0, time.UTC)
	if !d.Cutoff.Equal(want) {
		t.Fatalf("cutoff = %s, want %s", d.Cutoff, want)
	}

	if got := q.IMAP().Criteria.String(); got != "BEFORE 08-Mar-2026" {
		t.Errorf("IMAP criteria = %q, want BEFORE 08-Mar-2026", got)
	}
}

// TestParseRelativeOverflow proves a huge but syntactically valid relative age
// falls back to text instead of wrapping the day count and the cutoff (review
// note 7).
func TestParseRelativeOverflow(t *testing.T) {
	t.Parallel()

	for _, in := range []string{"older_than:9223372036854775807d", "newer_than:99999999y"} {
		if got := search.DebugString(search.Parse(in, fixedOptions()).Root); got !=
			`And(Text("`+in+`",false))` {
			t.Errorf("Parse(%q) = %s, want the token as text", in, got)
		}
	}
}

// TestParseSizeOverflow proves a huge but syntactically valid size falls back
// to text instead of wrapping the byte total into a negative threshold (review
// note 1).
func TestParseSizeOverflow(t *testing.T) {
	t.Parallel()

	for _, in := range []string{"larger:9223372036854775807G", "smaller:99999999999999999999M"} {
		if got := search.DebugString(search.Parse(in, fixedOptions()).Root); got !=
			`And(Text("`+in+`",false))` {
			t.Errorf("Parse(%q) = %s, want the token as text", in, got)
		}
	}

	// In-range values still parse.
	if got := search.DebugString(search.Parse("larger:5M", fixedOptions()).Root); got !=
		`And(Size(0,5242880,"5M"))` {
		t.Errorf("Parse(\"larger:5M\") = %s, want a size term", got)
	}
}

// TestQueryInput returns the query exactly as the user typed it (review note 5).
func TestQueryInput(t *testing.T) {
	t.Parallel()

	const in = `  from:Ann   "a b" OR -x  `
	if got := search.Parse(in, fixedOptions()).Input(); got != in {
		t.Errorf("Input() = %q, want %q", got, in)
	}

	if got := search.Parse("", fixedOptions()).Input(); got != "" {
		t.Errorf("Input() of the empty query = %q, want empty", got)
	}
}
