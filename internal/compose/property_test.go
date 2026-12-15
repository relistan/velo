package compose_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"

	"velo/internal/compose"
)

// TestPropertyHTMLToText proves invariants of the text pass across generated
// HTML: no panic, valid UTF-8, no NUL, a non-empty output ends in exactly one
// newline, and no script/style element text reaches the output. The
// complementary half of the invariant — an escaped mention stays a literal
// `<script>` in the text — is pinned by the `escaped_script` row of
// TestHTMLToTextTable, and the fallback path's skip behaviour by
// TestHTMLToTextPreSkipsScript/deep_fallback.
func TestPropertyHTMLToText(t *testing.T) {
	t.Parallel()

	rapid.Check(t, func(t *rapid.T) {
		src := genHTML().Draw(t, "html")
		out := compose.HTMLToText(src)

		if strings.ContainsRune(out, '\x00') {
			t.Fatalf("output contains NUL: %q", out)
		}

		if !utf8.ValidString(out) {
			t.Fatalf("output is not valid UTF-8: %q", out)
		}

		if out != "" {
			if !strings.HasSuffix(out, "\n") {
				t.Fatalf("non-empty output does not end in a newline: %q", out)
			}

			if strings.HasSuffix(out, "\n\n") {
				t.Fatalf("output ends in more than one newline: %q", out)
			}
		}

		// Neither path may emit the text of a script/style element, whether it
		// sits at the top level or inside a pre block.
		for _, marker := range []string{"SCRIPTLEAK", "STYLELEAK"} {
			if strings.Contains(out, marker) {
				t.Fatalf("skip-element text %q leaked: %q from %q", marker, out, src)
			}
		}
	})
}

// genHTML draws a small, bounded HTML document from a fixed vocabulary of tags
// and text, deep enough to exercise nesting but bounded so a case stays fast.
func genHTML() *rapid.Generator[string] {
	tags := []string{"div", "p", "span", "blockquote", "ul", "li", "table", "tr", "td", "pre", "b", "a", "br"}
	texts := []string{"alpha", "beta", "", " ", "a&nbsp;b", "see &lt;script&gt;x&lt;/script&gt;",
		"<script>SCRIPTLEAK</script>", "<style>STYLELEAK</style>", "line\ntwo", "→"}

	return rapid.Custom(func(t *rapid.T) string {
		return genNodes(t, tags, texts, 0)
	})
}

func genNodes(t *rapid.T, tags, texts []string, depth int) string {
	n := rapid.IntRange(0, 5).Draw(t, "n")

	var b strings.Builder

	for i := 0; i < n; i++ {
		if depth < 4 && rapid.Bool().Draw(t, "elem") {
			tag := tags[rapid.IntRange(0, len(tags)-1).Draw(t, "tag")]
			b.WriteString("<" + tag + ">")
			b.WriteString(genNodes(t, tags, texts, depth+1))
			b.WriteString("</" + tag + ">")

			continue
		}

		b.WriteString(texts[rapid.IntRange(0, len(texts)-1).Draw(t, "text")])
	}

	return b.String()
}
