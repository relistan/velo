package render_test

import (
	"encoding/base64"
	"strings"
	"testing"
	"unicode/utf8"

	"pgregory.net/rapid"

	"velo/internal/render"
)

const (
	plainType = "text/plain"
	htmlType  = "text/html"
)

func TestPartText(t *testing.T) {
	t.Parallel()

	b64 := func(s string) string { return base64.StdEncoding.EncodeToString([]byte(s)) }

	tests := []struct {
		name      string
		data      string
		part      render.TextPart
		truncated bool
		want      string
	}{
		{"collapses whitespace", "  Hello,\r\n\r\n\tworld \u00a0 again\r\n", render.TextPart{MediaType: plainType}, false, "Hello, world again"},
		{
			"keeps quoted text and angle brackets", "> a < b\r\nyes",
			render.TextPart{MediaType: plainType}, false, "> a < b yes",
		},
		{"base64 cut mid group", b64("Hello world")[:9], render.TextPart{MediaType: plainType, Encoding: "BASE64"}, true, "Hello"},
		{"base64 over lines", "SGVs\r\nbG8g\r\nd29ybGQ=\r\n", render.TextPart{MediaType: plainType, Encoding: "base64"}, false, "Hello world"},
		{"base64 cut mid character", b64("aé")[:3], render.TextPart{MediaType: plainType, Encoding: "base64"}, true, "a"},
		{
			"quoted-printable soft breaks", "caf=C3=A9 au=\r\n lait =\nnow",
			render.TextPart{MediaType: plainType, Encoding: "quoted-printable"}, false, "café au lait now",
		},
		{"quoted-printable cut after equals", "abc=", render.TextPart{MediaType: plainType, Encoding: "quoted-printable"}, true, "abc"},
		{"quoted-printable cut mid escape", "abc=C", render.TextPart{MediaType: plainType, Encoding: "quoted-printable"}, true, "abc"},
		{"quoted-printable cut mid character", "abc=C3", render.TextPart{MediaType: plainType, Encoding: "quoted-printable"}, true, "abc"},
		{"quoted-printable stray equals", "a = b =zz c", render.TextPart{MediaType: plainType, Encoding: "quoted-printable"}, false, "a = b =zz c"},
		{"utf-8 cut mid character", "ab\xe2\x82", render.TextPart{MediaType: plainType, Charset: "UTF-8"}, true, "ab"},
		{"latin-1", "caf\xe9", render.TextPart{MediaType: plainType, Charset: "ISO-8859-1"}, false, "café"},
		{"gbk cut mid character", "\xc4\xe3\xba", render.TextPart{MediaType: plainType, Charset: "gbk"}, true, "你"},
		{"iso-2022-jp", "\x1b$B$3$s\x1b(B", render.TextPart{MediaType: plainType, Charset: "iso-2022-jp"}, false, "こん"},
		{"unknown charset", "plain words", render.TextPart{MediaType: plainType, Charset: "x-nonsense"}, false, "plain words"},
		{"unknown transfer encoding", "begin 644 x", render.TextPart{MediaType: plainType, Encoding: "x-uuencode"}, false, ""},
		{
			"flowed delsp", "one wo \r\nrd\r\nnext",
			render.TextPart{MediaType: plainType, Flowed: true, DelSp: true}, false, "one word next",
		},
		{
			"html without markup, style or script",
			"<!DOCTYPE html><html><head><title>T</title><style>p{color:red}</style></head>" +
				"<body><!-- c --><script>var a = '<p>x</p>';</script><p>Hel<b>lo</b></p><div>Fish &amp; chips</div>" +
				"<table><tr><td>a</td><td>b</td></tr></table><svg><text>s</text></svg><template>t</template></body></html>",
			render.TextPart{MediaType: htmlType}, false, "Hello Fish & chips a b",
		},
		{"html cut inside a style block", "<style>.a{color:red}\n.b{", render.TextPart{MediaType: htmlType}, true, ""},
		{"html cut inside a comment", "<p>hi</p><!-- <p>secret", render.TextPart{MediaType: htmlType}, true, "hi"},
		{"html cut inside a tag", "<p>hi</p><div class=\"fo", render.TextPart{MediaType: htmlType}, true, "hi"},
		{"html cut inside a quoted attribute", `<p>hi</p><a title="x>y`, render.TextPart{MediaType: htmlType}, true, "hi"},
		{"html cut inside an entity", "<p>a &nbs", render.TextPart{MediaType: htmlType}, true, "a"},
		{"self-closed style still hides", "<style/>.a{}</style>ok", render.TextPart{MediaType: htmlType}, false, "ok"},
		{
			"preview padding", "<div>Sale&#847;&zwnj;&nbsp;&#847;&zwnj;&nbsp;&#8203;&#xFEFF;&shy;now</div>",
			render.TextPart{MediaType: htmlType}, false, "Sale now",
		},
		{"joiners inside emoji stay", "👩\u200d💻 می\u200cخوام", render.TextPart{MediaType: plainType}, false, "👩\u200d💻 می\u200cخوام"},
		{"bidi overrides go", "a\u202egpj.exe", render.TextPart{MediaType: plainType}, false, "agpj.exe"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := render.PartText([]byte(tc.data), tc.part, tc.truncated, render.SnippetLength)
			if got != tc.want {
				t.Fatalf("PartText(%q) = %q, want %q", tc.data, got, tc.want)
			}
		})
	}
}

func TestPartTextIsBounded(t *testing.T) {
	t.Parallel()

	got := render.PartText([]byte(strings.Repeat("é ", 5000)), render.TextPart{MediaType: plainType}, false, 7)
	if got != "é é é é" {
		t.Fatalf("PartText = %q, want 7 characters", got)
	}

	deep := strings.Repeat("<template>", 2000) + "hidden"
	if got := render.PartText([]byte(deep), render.TextPart{MediaType: htmlType}, false, 100); got != "" {
		t.Fatalf("PartText(nested templates) = %q, want empty", got)
	}
}

func TestPartTextNeverBreaksOnAnyPrefix(t *testing.T) {
	t.Parallel()

	rapid.Check(t, func(t *rapid.T) {
		part := render.TextPart{
			MediaType: rapid.SampledFrom([]string{plainType, htmlType}).Draw(t, "type"),
			Encoding:  rapid.SampledFrom([]string{"", "base64", "quoted-printable"}).Draw(t, "encoding"),
			Charset:   rapid.SampledFrom([]string{"", "utf-8", "iso-8859-1", "shift_jis", "utf-16"}).Draw(t, "charset"),
		}

		data := rapid.SliceOfN(rapid.Byte(), 0, 200).Draw(t, "data")
		limit := rapid.IntRange(1, 40).Draw(t, "limit")

		got := render.PartText(data, part, true, limit)
		if !utf8.ValidString(got) || utf8.RuneCountInString(got) > limit {
			t.Fatalf("PartText = %q, want valid text of at most %d characters", got, limit)
		}
	})
}

func TestMessageText(t *testing.T) {
	t.Parallel()

	alternative := "Content-Type: multipart/alternative; boundary=A\r\n\r\n" +
		"--A\r\nContent-Type: text/plain\r\n\r\nthe plain one\r\n" +
		"--A\r\nContent-Type: text/html\r\n\r\n<p>the html one</p>\r\n--A--\r\n"

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"single plain part", "Subject: s\r\n\r\njust text\r\n", "just text"},
		{"alternative reads once", alternative, "the plain one"},
		{
			"empty plain alternative falls back to html",
			strings.Replace(alternative, "the plain one", "  ", 1), "the html one",
		},
		{
			"mixed reads inline text and no attachment",
			"Content-Type: multipart/mixed; boundary=M\r\n\r\n" +
				"--M\r\nContent-Type: text/plain\r\nContent-Disposition: attachment\r\n\r\nattached\r\n" +
				"--M\r\nContent-Type: text/plain; name=a.txt\r\n\r\nnamed\r\n" +
				"--M\r\nContent-Type: text/html; charset=iso-8859-1\r\nContent-Transfer-Encoding: quoted-printable\r\n\r\n" +
				"<p>caf=E9</p>\r\n" +
				"--M\r\nContent-Type: text/plain\r\n\r\nfooter\r\n--M--\r\n",
			"café footer",
		},
		{"no text", "Content-Type: image/png\r\n\r\n\x89PNG", ""},
		{"not a message", "\x00", ""},
		{"unknown encoding", "Content-Transfer-Encoding: x-odd\r\n\r\nzzz", ""},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := render.MessageText([]byte(tc.raw), 1000); got != tc.want {
				t.Fatalf("MessageText = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestMessageTextBoundsNesting(t *testing.T) {
	t.Parallel()

	raw := "deepest"
	for range 40 {
		raw = "Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\n" + raw + "\r\n--b--\r\n"
	}

	if got := render.MessageText([]byte(raw), 100); got != "" {
		t.Fatalf("MessageText(40 deep) = %q, want nothing past the depth bound", got)
	}
}

func TestSearchText(t *testing.T) {
	t.Parallel()

	alternative := "Content-Type: multipart/alternative; boundary=A\r\n\r\n" +
		"--A\r\nContent-Type: text/plain\r\n\r\nthe plain one\r\n" +
		"--A\r\nContent-Type: text/html\r\n\r\n<p>the html one</p>\r\n--A--\r\n"
	forwarded := func(header string) string {
		return "Content-Type: multipart/mixed; boundary=M\r\n\r\n" +
			"--M\r\nContent-Type: text/plain\r\n\r\nsee below\r\n" +
			"--M\r\n" + header + "\r\n\r\nSubject: old\r\n" + alternative + "\r\n--M--\r\n"
	}

	tests := []struct {
		name string
		raw  string
		want string
	}{
		{"both alternatives", alternative, "the plain one the html one"},
		{
			"alternatives that read the same are kept once",
			strings.Replace(alternative, "the plain one", "the html one", 1), "the html one",
		},
		{"inline forward", forwarded("Content-Type: message/rfc822"), "see below the plain one the html one"},
		{
			"forward as attachment",
			forwarded("Content-Type: message/rfc822\r\nContent-Disposition: attachment; filename=old.eml"),
			"see below the plain one the html one",
		},
		{
			"no attachments",
			"Content-Type: multipart/mixed; boundary=M\r\n\r\n" +
				"--M\r\nContent-Type: text/plain\r\nContent-Disposition: attachment\r\n\r\nattached\r\n" +
				"--M\r\nContent-Type: text/plain\r\n\r\nbody\r\n--M--\r\n",
			"body",
		},
		{"unknown encoding", "Content-Transfer-Encoding: x-odd\r\n\r\nzzz", ""},
		{"forward with an unknown encoding", forwarded("Content-Type: message/rfc822\r\nContent-Transfer-Encoding: x-odd"), "see below"},
	}

	for _, tc := range tests {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			if got := render.SearchText([]byte(tc.raw), 1000); got != tc.want {
				t.Fatalf("SearchText = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestSearchTextIsBounded(t *testing.T) {
	t.Parallel()

	raw := "Content-Type: multipart/alternative; boundary=A\r\n\r\n" +
		"--A\r\nContent-Type: text/plain\r\n\r\nabcde\r\n" +
		"--A\r\nContent-Type: text/html\r\n\r\nfghij\r\n--A--\r\n"

	for limit := 1; limit <= 11; limit++ {
		if got := render.SearchText([]byte(raw), limit); utf8.RuneCountInString(got) > limit {
			t.Errorf("SearchText(limit %d) = %q", limit, got)
		}
	}

	deep := "deepest"
	for range 40 {
		deep = "Content-Type: message/rfc822\r\n\r\n" + deep
	}

	if got := render.SearchText([]byte(deep), 100); got != "" {
		t.Errorf("SearchText(40 forwards deep) = %q, want nothing past the depth bound", got)
	}
}
