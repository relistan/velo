package thread_test

import (
	"testing"

	"velo/internal/thread"
)

// TestNormalizeSubject covers the fixed, closed prefix list, list tags,
// whitespace, case and the reply-prefix flag (plan §5).
func TestNormalizeSubject(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name     string
		in       string
		want     string
		wantRepl bool
	}{
		{name: "plain", in: "Project status", want: "project status"},
		{name: "re", in: "Re: Project status", want: "project status", wantRepl: true},
		{name: "fwd", in: "Fwd: Project status", want: "project status"},
		{name: "fw", in: "FW: Project status", want: "project status"},
		{name: "aw", in: "AW: Project status", want: "project status", wantRepl: true},
		{name: "wg", in: "Wg: Project status", want: "project status", wantRepl: true},
		{name: "sv", in: "Sv: Project status", want: "project status", wantRepl: true},
		{name: "vs", in: "VS: Project status", want: "project status", wantRepl: true},
		{name: "antw", in: "Antw: Project status", want: "project status", wantRepl: true},
		{name: "ref", in: "Réf: Project status", want: "project status", wantRepl: true},
		{name: "chinese", in: "回复: Project status", want: "project status", wantRepl: true},
		{name: "repeated", in: "Re: RE: [list] Fwd: Project status", want: "project status", wantRepl: true},
		{name: "list tag", in: "[velo-dev] Project status", want: "project status"},
		{name: "list tag then reply", in: "[velo-dev] Re: Project status", want: "project status", wantRepl: true},
		{name: "inner bracket is text", in: "Project [beta] status", want: "project [beta] status"},
		{name: "unclosed bracket untouched", in: "[oops Project status", want: "[oops project status"},
		{name: "unknown prefix untouched", in: "Was: Project status", want: "was: project status"},
		{name: "really is not re", in: "Really: Project status", want: "really: project status"},
		{name: "whitespace collapsed", in: "  Project \t  status  ", want: "project status"},
		{name: "reply with tight colon", in: "Re:Project status", want: "project status", wantRepl: true},
		{name: "forward of a reply keeps reply flag", in: "Fwd: Re: Project status", want: "project status", wantRepl: true},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, gotRepl := thread.NormalizeSubject(tc.in)
			if got != tc.want {
				t.Errorf("NormalizeSubject(%q) = %q, want %q", tc.in, got, tc.want)
			}

			if gotRepl != tc.wantRepl {
				t.Errorf("NormalizeSubject(%q) reply flag = %v, want %v", tc.in, gotRepl, tc.wantRepl)
			}
		})
	}
}

// TestNormalizeSubjectIdempotent proves applying normalization twice changes
// nothing and never newly reports a reply prefix (plan §5, §3).
func TestNormalizeSubjectIdempotent(t *testing.T) {
	t.Parallel()

	inputs := []string{
		"Re: [list] Fwd: Hello",
		"[velo] Re: RE: Antw: Hi there",
		"Plain subject",
		"回复: 你好  世界",
	}

	for _, in := range inputs {
		once, _ := thread.NormalizeSubject(in)

		twice, repl := thread.NormalizeSubject(once)
		if twice != once {
			t.Errorf("NormalizeSubject not idempotent for %q: %q then %q", in, once, twice)
		}

		if repl {
			t.Errorf("NormalizeSubject(%q) already-normalized form reported a reply prefix", once)
		}
	}
}

// TestLeadingPrefix pins the leading-token detection the compose builders use
// to avoid stacking a second prefix (plan §3 subject prefixes). Only the first
// token counts; a bracketed list tag may precede it.
func TestLeadingPrefix(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want thread.Prefix
	}{
		{name: "reply", in: "Re: Project", want: thread.PrefixReply},
		{name: "reply tight colon", in: "Re:Project", want: thread.PrefixReply},
		{name: "forward", in: "Fwd: Project", want: thread.PrefixForward},
		{name: "forward short", in: "FW: Project", want: thread.PrefixForward},
		{name: "list tag then reply", in: "[velo-dev] Re: Project", want: thread.PrefixReply},
		{name: "list tag then forward", in: "[velo-dev] Fwd: Project", want: thread.PrefixForward},
		{name: "none", in: "Project status", want: thread.PrefixNone},
		{name: "reply after forward is forward-led", in: "Fwd: Re: Project", want: thread.PrefixForward},
		{name: "forward after reply is reply-led", in: "Re: Fwd: Project", want: thread.PrefixReply},
		{name: "empty", in: "", want: thread.PrefixNone},
		{name: "unknown prefix", in: "Was: Project", want: thread.PrefixNone},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := thread.LeadingPrefix(tc.in); got != tc.want {
				t.Errorf("LeadingPrefix(%q) = %v, want %v", tc.in, got, tc.want)
			}
		})
	}
}
