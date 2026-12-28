package compose

import "testing"

// The editor's wire form is one <div> per line; an empty line is
// <div><br></div>. Each must reach text/plain as exactly one line (SPEC §15.5).
func TestHTMLToTextEditorLines(t *testing.T) {
	t.Parallel()

	tests := map[string]struct{ in, want string }{
		"adjacent lines":   {"<div>a</div><div>b</div>", "a\nb\n"},
		"one empty line":   {"<div>a</div><div><br></div><div>b</div>", "a\n\nb\n"},
		"two empty lines":  {"<div>a</div><div><br></div><div><br></div><div>b</div>", "a\n\n\nb\n"},
		"shift enter":      {"<div>a<br><br></div><div>b</div>", "a\n\nb\n"},
		"break in a mark":  {"<div><strong>a<br>b</strong></div>", "a\nb\n"},
		"break in pre":     {"<pre>a<br>b</pre>", "a\nb\n"},
		"mark not in text": {"<div>ab</div>", "ab\n"},
		"quoted blank": {
			"<blockquote><div>a</div><div><br></div><div><br></div><div>b</div></blockquote>",
			"> a\n>\n>\n> b\n",
		},
		"list then line": {"<ul><li><div>x</div></li></ul><div><br></div><div>y</div>", "- x\n\ny\n"},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			if got := HTMLToText(tc.in); got != tc.want {
				t.Fatalf("HTMLToText(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}
