package compose_test

import (
	"strings"
	"testing"

	"velo/internal/compose"
)

// TestHTMLToTextTable is the normative contract from plan §5: one subtest per
// table row. The rows win over the prose derivation, so this test is the spec
// of HTMLToText.
func TestHTMLToTextTable(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		in   string
		want string
	}{
		{name: "divs", in: "<div>a</div><div>b</div>", want: "a\nb\n"},
		{name: "ps", in: "<p>a</p><p>b</p>", want: "a\n\nb\n"},
		{name: "p_then_div", in: "<p>a</p><div>b</div>", want: "a\n\nb\n"},
		{name: "div_then_p", in: "<div>a</div><p>b</p>", want: "a\nb\n"},
		{name: "p_p_div", in: "<p>a</p><p>b</p><div>c</div>", want: "a\n\nb\n\nc\n"},
		{name: "br_in_div", in: "<div>a<br>b</div>", want: "a\nb\n"},
		{name: "two_br", in: "a<br><br>b", want: "a\n\nb\n"},
		{name: "three_br", in: "a<br><br><br>b", want: "a\n\n\nb\n"},
		{name: "greeting", in: "<p>Hi Ann,</p><p><br></p><p>Thanks.</p>", want: "Hi Ann,\n\nThanks.\n"},
		{name: "empty_div_mid", in: "<div>a</div><div><br></div><div>b</div>", want: "a\n\nb\n"},
		{name: "empty_p_mid", in: "<p>a</p><p></p><p>b</p>", want: "a\n\nb\n"},
		{name: "br_before_in_div", in: "<div><br>a</div>", want: "a\n"},
		{name: "br_after_in_div", in: "<div>a<br></div>", want: "a\n"},
		{name: "nbsp", in: "a&nbsp;b", want: "a b\n"},
		{name: "whitespace_runs", in: "a     b\tc", want: "a b c\n"},
		{name: "span_inline", in: "<div>a<span>b</span>c</div>", want: "abc\n"},
		{name: "address_inline", in: "<div><address>a</address></div>", want: "a\n"},
		{name: "q_inline", in: "<div>a <q>q</q> b</div>", want: "a q b\n"},
		{name: "wbr_inline", in: "<div>x<wbr>y</div>", want: "xy\n"},
		{name: "address_ps", in: "<address><p>a</p><p>b</p></address>", want: "a\n\nb\n"},
		{name: "anchor", in: `see <a href="https://e.com/x">the page</a>`, want: "see the page <https://e.com/x>\n"},
		{name: "script", in: "a<script>SECRET</script>b", want: "ab\n"},
		{name: "style", in: "a<style>.x{}</style>b", want: "ab\n"},
		{name: "escaped_script", in: "see &lt;script&gt;alert(1)&lt;/script&gt; here", want: "see <script>alert(1)</script> here\n"},
		{name: "table_cells", in: "<table><tr><td>a</td><td>b</td></tr></table>", want: "a b\n"},
		{name: "table_cell_p", in: "<table><tr><td>a</td><td><p>b</p></td></tr></table>", want: "a b\n"},
		{name: "table_cells_ps", in: "<table><tr><td><p>a</p></td><td><p>b</p></td></tr></table>", want: "a b\n"},
		{name: "table_cell_multi_p", in: "<table><tr><td><p>a</p><p>c</p></td><td>b</td></tr></table>", want: "a c b\n"},
		{name: "table_th", in: "<table><tr><th>h</th><td>d</td></tr></table>", want: "h d\n"},
		{name: "table_rows", in: "<table><tr><td>a</td><td>b</td></tr><tr><td>c</td><td>d</td></tr></table>", want: "a b\nc d\n"},
		{name: "table_caption", in: "<table><caption>cap</caption><tr><td>a</td></tr></table>", want: "cap\na\n"},
		{name: "nested_table", in: "<table><tr><td><table><tr><td>s1</td></tr><tr><td>s2</td></tr></table></td></tr></table>", want: "s1 s2\n"},
		{name: "ul", in: "<ul><li>one</li><li>two</li></ul>", want: "- one\n- two\n"},
		{name: "ul_nested", in: "<ul><li>two<ul><li>deep</li></ul></li></ul>", want: "- two\n  - deep\n"},
		{name: "ul_br", in: "<ul><li>one<br>two</li></ul>", want: "- one\n  two\n"},
		{name: "ol", in: "<ol><li>a</li><li>b</li></ol>", want: "1. a\n2. b\n"},
		{name: "dl", in: "<dl><dt>t</dt><dd>d</dd></dl>", want: "t\nd\n"},
		{name: "hr", in: "a<hr>b", want: "a\n---\nb\n"},
		{name: "pre", in: "<pre>a\n  b</pre>", want: "a\n  b\n"},
		{name: "center", in: "<center><p>a</p></center>", want: "a\n"},
		{name: "blockquote", in: "<blockquote><p>old</p></blockquote>", want: "> old\n"},
		{name: "sibling_blockquotes", in: "<blockquote>a</blockquote><blockquote>b</blockquote>", want: "> a\n> b\n"},
		{name: "nested_blockquote", in: "<blockquote>a<blockquote>b</blockquote></blockquote>", want: "> a\n> > b\n"},
		{name: "blockquote_ps", in: "<blockquote><p>a</p><p>b</p></blockquote>", want: "> a\n>\n> b\n"},
		{name: "blockquote_br_div", in: "<blockquote><br><div>x</div><br></blockquote>", want: "> x\n"},
		{name: "blockquote_then_p", in: "<blockquote><p>a</p></blockquote><p>b</p>", want: "> a\nb\n"},
		{name: "p_then_blockquote", in: "<p>a</p><blockquote>b</blockquote>", want: "a\n\n> b\n"},
		{name: "deep_blockquote", in: strings.Repeat("<blockquote>", 15) + "x" + strings.Repeat("</blockquote>", 15), want: "> > > > > > > > > > x\n"},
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

// TestHTMLToTextQuoteClasses proves every one of 015's eight quote classes is a
// quote root, so a message from any of those clients gets its history quoted.
func TestHTMLToTextQuoteClasses(t *testing.T) {
	t.Parallel()

	classes := []string{
		"gmail_quote", "gmail_quote_container", "gmail_extra", "yahoo_quoted",
		"zmail_extra", "moz-cite-prefix", "protonmail_quote", "outlook_quote",
	}

	for _, class := range classes {
		t.Run(class, func(t *testing.T) {
			t.Parallel()

			in := `<div class="velo-quote"><div class="` + class + `">old</div></div>`

			if got := compose.HTMLToText(in); got != "> old\n" {
				t.Errorf("HTMLToText(%q) = %q, want %q", in, got, "> old\n")
			}
		})
	}
}
