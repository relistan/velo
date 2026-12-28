package compose_test

import (
	"strings"
	"testing"

	"velo/internal/compose"
)

// spaCarriage mirrors plainCarriage in web/src/compose/plain.ts.
func spaCarriage(text string) string {
	escaped := strings.NewReplacer("&", "&amp;", "<", "&lt;", ">", "&gt;", `"`, "&#34;", "'", "&#39;").Replace(text)

	var b strings.Builder

	for line := range strings.SplitSeq(escaped, "\n") {
		if line == "" {
			line = "<br>"
		}

		b.WriteString("<div>" + line + "</div>")
	}

	return b.String()
}

func TestBuildPlainModeKeepsTypedSpacing(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"repeated spaces":   "a    b  c",
		"indentation":       "code:\n    four\n\ttab",
		"blank line runs":   "a\n\n\n\n\nb",
		"edge blank lines":  "\n\n  lead and trail  \n\n",
		"quote markers":     "> quoted\n>> deeper\n>   spaced\n\nreply",
		"markup as text":    `<script>alert("x")</script> <br> </p> &amp; &lt; 'q'`,
		"non-ASCII":         "né  é  ☃",
		"long line":         strings.Repeat("word  ", 400) + "end",
		"long unbroken run": strings.Repeat("x", 3000),
		"only spaces":       "   ",
	}

	for name, text := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := baseMessage()
			m.Body = compose.Body{HTML: spaCarriage(text), Plain: true}

			built, err := compose.Build(m, baseOptions())
			if err != nil {
				t.Fatal(err)
			}

			for line := range strings.SplitSeq(string(built.Raw), "\r\n") {
				if len(line) > 998 {
					t.Fatalf("line of %d octets", len(line))
				}
			}

			if strings.Contains(string(built.Raw), "text/html") {
				t.Fatal("plain mode sent an HTML part")
			}

			parsed, err := compose.ParseDraft(built.Raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := parsed.Message.Body; !got.Plain || got.Text != text+"\n" {
				t.Fatalf("body = %+v, want plain %q", got, text+"\n")
			}
		})
	}
}

func TestBuildPlainModeOtherHTMLIsDerived(t *testing.T) {
	t.Parallel()

	cases := []string{
		"<p>a    b</p><p>c</p>",
		"<p><strong>a    b</strong></p>",
		"<p>a    <img src=x onerror=alert(1)> b</p>",
		"<p>a    b</p>\n",
		"<p>a  \n  b</p>",
		`<p style="x">a    b</p>`,
		"<div>a    b</div>x",
		"<div><div>a    b</div></div>",
		"<p>a    b</p><div>c</div>",
		"<p>a    <b</p>",
		"<p>",
		"<p>a    b",
		"a    b</p>",
	}

	for _, src := range cases {
		t.Run(src, func(t *testing.T) {
			t.Parallel()

			m := baseMessage()
			m.Body = compose.Body{HTML: src, Plain: true}

			built, err := compose.Build(m, baseOptions())
			if err != nil {
				t.Fatal(err)
			}

			parsed, err := compose.ParseDraft(built.Raw)
			if err != nil {
				t.Fatal(err)
			}
			if got, want := parsed.Message.Body.Text, compose.HTMLToText(src); got != want {
				t.Fatalf("text = %q, want %q", got, want)
			}
		})
	}
}

func TestBuildRichModeStillDerivesCarriage(t *testing.T) {
	t.Parallel()

	src := spaCarriage("a    b\n\n\n\nc")
	m := baseMessage()
	m.Body = compose.Body{HTML: src}

	built, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatal(err)
	}

	raw := strings.ReplaceAll(string(built.Raw), "\r\n", "\n")
	if !strings.Contains(raw, "\n\na b\n\n\n\nc\n") || strings.Contains(raw, "a    b\n") {
		t.Fatalf("rich text/plain changed:\n%s", raw)
	}
}

func TestBuildPlainModeCleansEntityControls(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Body = compose.Body{HTML: "<div>a&#13;&#10;b&#13;c\x00&#x1b;&#127;d</div>", Plain: true}

	built, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatal(err)
	}

	// Quoted-printable would show a surviving control as =XX.
	for _, encoded := range []string{"=00", "=0D", "=1B", "=7F"} {
		if strings.Contains(string(built.Raw), encoded) {
			t.Fatalf("message carries %s:\n%s", encoded, built.Raw)
		}
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatal(err)
	}
	if got, want := parsed.Message.Body.Text, "a\nb\ncd\n"; got != want {
		t.Fatalf("text = %q, want %q", got, want)
	}
}

func TestBuildPlainModeKeepsTextTypedAboveALateQuote(t *testing.T) {
	t.Parallel()

	const (
		reply   = `<div><br></div><div class="gmail_quote"><blockquote>Late   quote</blockquote></div>`
		forward = `<div class="gmail_forward">From: a<br>Subject: b<p></p>body</div>`
	)

	cases := map[string]struct{ html, want string }{
		"reply":   {spaCarriage("one    two \n-- \nSig") + reply, "one    two \n-- \nSig\n\n> Late quote\n"},
		"forward": {spaCarriage("  indented") + forward, "  indented\n\n" + compose.HTMLToText(forward)},
		"trailing blank lines": {
			spaCarriage("a    b\n\n\n") + reply, "a    b\n\n\n\n\n> Late quote\n",
		},
		"typed blank line before a forward": {
			spaCarriage("hi\n") + forward, "hi\n\n\n" + compose.HTMLToText(forward),
		},
		"nothing typed": {"<div><br></div>" + reply, compose.HTMLToText("<div><br></div>" + reply)},
		"rich above":    {"<div><b>a    b</b></div>" + reply, compose.HTMLToText("<div><b>a    b</b></div>" + reply)},
	}

	for name, tc := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := baseMessage()
			m.Body = compose.Body{HTML: tc.html, Plain: true}

			built, err := compose.Build(m, baseOptions())
			if err != nil {
				t.Fatal(err)
			}

			parsed, err := compose.ParseDraft(built.Raw)
			if err != nil {
				t.Fatal(err)
			}
			if got := parsed.Message.Body.Text; got != tc.want {
				t.Fatalf("text = %q, want %q", got, tc.want)
			}
		})
	}
}
