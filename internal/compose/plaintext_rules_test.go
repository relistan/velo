package compose_test

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"velo/internal/compose"
)

// TestHTMLToTextHardBreak pins the <br> rule: one <br> is one newline; two and
// three collapse to a single blank line.
func TestHTMLToTextHardBreak(t *testing.T) {
	t.Parallel()

	tests := []struct{ in, want string }{
		{"a<br>b", "a\nb\n"},
		{"a<br><br>b", "a\n\nb\n"},
		{"a<br><br><br>b", "a\n\n\nb\n"},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			if got := compose.HTMLToText(tc.in); got != tc.want {
				t.Errorf("HTMLToText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestHTMLToTextPreSkipsScript proves a pre block never leaks the text of a
// skip element (script, style, noscript, title, template): those elements emit
// nothing on every path, including inside verbatim text.
func TestHTMLToTextPreSkipsScript(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, in, want string }{
		{"script", "<pre>a<script>SECRET</script>b</pre>", "ab\n"},
		{"style", "<pre>a<style>.x{}</style>b</pre>", "ab\n"},
		{"noscript", "<pre>a<noscript>N</noscript>b</pre>", "ab\n"},
		{"title", "<pre>a<title>T</title>b</pre>", "ab\n"},
		{"template", "<pre>a<template>X</template>b</pre>", "ab\n"},
		{"nested", "<pre><div>keep<script>drop</script></div></pre>", "keep\n"},
		// The fallback path (HTML too deep for the tree parser) must also
		// drop script/style text; html2text does that itself.
		{"deep_fallback_script", strings.Repeat("<div>", 600) + "keep<script>SECRET</script>" + strings.Repeat("</div>", 600), "keep\n"},
		{"deep_fallback_style", strings.Repeat("<div>", 600) + "keep<style>.x{}</style>" + strings.Repeat("</div>", 600), "keep\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := compose.HTMLToText(tc.in); got != tc.want {
				t.Errorf("HTMLToText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestHTMLToTextBlankLines pins the whitespace rules: insignificant whitespace
// emits nothing, no blank line appears at either edge, and a quote region
// starts and ends with its text.
func TestHTMLToTextBlankLines(t *testing.T) {
	t.Parallel()

	tests := []struct{ name, in, want string }{
		{"leading_whitespace", "   <div>a</div>", "a\n"},
		{"trailing_whitespace", "<div>a</div>   ", "a\n"},
		{"empty_first", "<div><br></div><div>a</div>", "a\n"},
		{"quote_edge_trim", "<blockquote><br><div>x</div><br></blockquote>", "> x\n"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := compose.HTMLToText(tc.in); got != tc.want {
				t.Errorf("HTMLToText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestHTMLToTextQuoteDepth pins quote depth: siblings are each depth one and
// adjacent, real nesting adds a level, and depth caps at ten.
func TestHTMLToTextQuoteDepth(t *testing.T) {
	t.Parallel()

	t.Run("siblings", func(t *testing.T) {
		t.Parallel()

		if got := compose.HTMLToText("<blockquote>a</blockquote><blockquote>b</blockquote>"); got != "> a\n> b\n" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("nesting", func(t *testing.T) {
		t.Parallel()

		if got := compose.HTMLToText("<blockquote>a<blockquote>b</blockquote></blockquote>"); got != "> a\n> > b\n" {
			t.Errorf("got %q", got)
		}
	})

	t.Run("cap", func(t *testing.T) {
		t.Parallel()

		in := strings.Repeat("<blockquote>", 15) + "x" + strings.Repeat("</blockquote>", 15)
		if got := compose.HTMLToText(in); got != strings.Repeat("> ", 10)+"x\n" {
			t.Errorf("got %q", got)
		}
	})
}

// TestHTMLToTextGoldens proves the two 015 sanitize goldens reduce to the text
// the plan pins, so the text pass and the sanitizer agree on real mail.
const annAddr = "ann@example.com"

func TestHTMLToTextGoldens(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		want string
	}{
		{
			name: "reply-quoted",
			want: "Thanks for the update — sounds good to me.\n\nI will review the draft on Friday.\n\n" +
				"On Tue, 3 Mar 2026 at 09:12, Ann Lee <" + annAddr + "> wrote:\n\n" +
				"> Could you take a look at the attached draft?\n",
		},
		{
			name: "newsletter",
			want: "The Weekly Dispatch\n" +
				"Layout survival: a hero cell with a background image and inline CSS.\n" +
				"Story one Story two with a kept link <http://news.example.com/story>\n" +
				"Unsubscribe <http://news.example.com/unsubscribe>\n",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			raw, err := os.ReadFile(filepath.Join("..", "..", "testdata", "sanitize", "golden", tc.name+".golden"))
			if err != nil {
				t.Fatalf("read golden: %v", err)
			}

			if got := compose.HTMLToText(string(raw)); got != tc.want {
				t.Errorf("HTMLToText(%s.golden):\n got %q\nwant %q", tc.name, got, tc.want)
			}
		})
	}
}
