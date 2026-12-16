package search_test

import (
	"testing"

	"velo/internal/search"
)

// TestStringRoundTrip proves Parse(String(q)) is structurally q for a corpus
// that spans every operator, grouping, negation and the hostile cases (plan §5).
func TestStringRoundTrip(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"hello", `"exact phrase"`, "from:ann to:bob cc:carol bcc:dave subject:hi",
		"has:attachment", "filename:pdf", "is:unread is:read is:starred",
		"in:inbox", "in:sent", "in:drafts", "in:spam", "in:trash", "in:anywhere",
		`label:"My Folder"`, "before:2026/01/02", "after:2026-01-02",
		"older_than:7d", "newer_than:2m", "larger:5M", "smaller:200K",
		"rfc822msgid:abc@x", `rfc822msgid:<a@b>`, `rfc822msgid:"a b"`,
		`rfc822msgid:"a(b"`, `rfc822msgid:"a)"`, `rfc822msgid:"a""b"`,
		`-rfc822msgid:"a b"`, `rfc822msgid:"x y" OR z`, `rfc822msgid:"lead "`,
		"a OR b OR c", "a b OR c", "(a OR b) c",
		"-subject:x", `-"hi there"`, "-(has:attachment OR from:ann)",
		"unknown:op", "before:yesterday", "larger:big", "subject:", "from:to:",
		"foo ( bar", `"unterminated`, "a ) b", "OR", "foo OR", "",
		`NEEDLE "'; DROP TABLE x; --`, "in:inbox in:sent", "is:starred from:x OR to:y",
	}

	for _, in := range inputs {
		t.Run(in, func(t *testing.T) {
			t.Parallel()

			q := search.Parse(in, fixedOptions())
			again := search.Parse(q.String(), fixedOptions())

			if got, want := search.DebugString(again.Root), search.DebugString(q.Root); got != want {
				t.Fatalf("%q: String %q re-parsed to\n  %s\nwant\n  %s", in, q.String(), got, want)
			}
		})
	}
}

// TestStringQuotesMessageID pins the one leaf whose value used to be
// concatenated raw: a quoted message-id with a space, a paren or a quote must
// re-parse to the same tree, so a value that needs quoting is quoted in
// String() (review blocker 4).
func TestStringQuotesMessageID(t *testing.T) {
	t.Parallel()

	cases := []struct{ in, want string }{
		{`rfc822msgid:"a b"`, `rfc822msgid:"a b"`},
		{`rfc822msgid:"a(b"`, `rfc822msgid:"a(b"`},
		{`rfc822msgid:"a)b"`, `rfc822msgid:"a)b"`},
		{`rfc822msgid:"a""b"`, `rfc822msgid:"a""b"`},
		{`rfc822msgid:"lead "`, `rfc822msgid:"lead "`},
		{`-rfc822msgid:"a b"`, `-rfc822msgid:"a b"`},
		// Ordinary ids keep their angle brackets and gain no quotes.
		{"rfc822msgid:abc@x", "rfc822msgid:abc@x"},
		{"rfc822msgid:<a@b>", "rfc822msgid:<a@b>"},
	}

	for _, tc := range cases {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			q := search.Parse(tc.in, fixedOptions())
			if got := q.String(); got != tc.want {
				t.Fatalf("String(%q) = %q, want %q", tc.in, got, tc.want)
			}

			again := search.Parse(q.String(), fixedOptions())
			if got, want := search.DebugString(again.Root), search.DebugString(q.Root); got != want {
				t.Fatalf("%q: String %q re-parsed to\n  %s\nwant\n  %s", tc.in, q.String(), got, want)
			}
		})
	}
}
