package render_test

import (
	"strings"
	"testing"

	"velo/internal/render"
)

// TestPlainConversion covers escaping, linkify and line breaks (SPEC §13.1).
func TestPlainConversion(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
		want []string // substrings that must appear
		deny []string // substrings that must not
	}{
		{
			name: "escapes_markup",
			body: "a < b & c > d",
			want: []string{"a &lt; b &amp; c &gt; d"},
			deny: []string{"<b>", "<script"},
		},
		{
			name: "keeps_line_breaks",
			body: "line one\nline two",
			want: []string{"line one", "<br", "line two"},
		},
		{
			name: "linkifies_url",
			body: "see http://example.com/x now",
			want: []string{`<a href="http://example.com/x"`, "http://example.com/x", "</a>"},
		},
		{
			name: "trims_trailing_punctuation",
			body: "go to http://example.com/x.",
			want: []string{`href="http://example.com/x"`, "</a>."},
			deny: []string{`href="http://example.com/x."`},
		},
		{
			name: "no_double_escape_of_script",
			body: "<script>alert(1)</script>",
			want: []string{"&lt;script&gt;"},
			deny: []string{"<script>"},
		},
		{
			name: "bare_domain_not_anchored",
			body: "visit example.com now or [REDACTED_EMAIL]",
			want: []string{"visit example.com now or"},
			deny: []string{"<a ", "href=\"example.com\"", "</a>"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out := renderOK(t, plainMessage(tc.body, ""), &fakeResolver{})
			if out.Kind != render.KindPlain {
				t.Fatalf("Kind = %v, want plain", out.Kind)
			}

			for _, w := range tc.want {
				if !strings.Contains(out.HTML, w) {
					t.Errorf("HTML %q missing %q", out.HTML, w)
				}
			}

			for _, d := range tc.deny {
				if strings.Contains(out.HTML, d) {
					t.Errorf("HTML %q contains forbidden %q", out.HTML, d)
				}
			}
		})
	}
}

// TestFlowed covers format=flowed: soft breaks join, hard breaks split, and the
// "-- " signature separator is a hard break (plan §3 off-by-ones).
func TestFlowed(t *testing.T) {
	t.Parallel()

	body := "This is a soft \r\nwrapped line\r\nand a hard break\r\n-- \r\nsig line"
	out := renderOK(t, plainMessage(body, "format=flowed"), &fakeResolver{})

	if !strings.Contains(out.HTML, "This is a soft wrapped line") {
		t.Errorf("soft break not joined: %q", out.HTML)
	}

	if !strings.Contains(out.HTML, "<br") {
		t.Errorf("hard break missing: %q", out.HTML)
	}

	if strings.Contains(out.HTML, "and a hard break--") {
		t.Errorf("signature separator not broken: %q", out.HTML)
	}
}

// TestSpaceStuffing proves a leading space is removed from a flowed line (RFC
// 3676 space-stuffing), so a space-stuffed "From " line displays without the
// extra space.
func TestSpaceStuffing(t *testing.T) {
	t.Parallel()

	out := renderOK(t, plainMessage("stuffed line \r\n From here\r\n", "format=flowed"), &fakeResolver{})
	if !strings.Contains(out.HTML, "From here") {
		t.Errorf("space-stuffed line not un-stuffed: %q", out.HTML)
	}

	if strings.Contains(out.HTML, "  From") {
		t.Errorf("stuffing space not removed: %q", out.HTML)
	}
}
