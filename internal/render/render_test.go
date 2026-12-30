package render_test

import (
	"errors"
	"strings"
	"testing"

	"velo/internal/render"
)

// fakeResolver is a deterministic LinkResolver for tests. It rewrites cid: to a
// fixed part path and http(s) to a fixed proxy path, unless hide* is set.
type fakeResolver struct {
	hideImages bool
	hideParts  bool
	partCalls  []string
	imageCalls []string
}

func (f *fakeResolver) PartURL(contentID string) (string, bool) {
	f.partCalls = append(f.partCalls, contentID)
	if f.hideParts {
		return "", false
	}

	return "/api/messages/1/parts/" + contentID, true
}

func (f *fakeResolver) RemoteImage(raw string) (string, bool) {
	f.imageCalls = append(f.imageCalls, raw)
	if f.hideImages {
		return "", false
	}

	return "/api/img?u=" + raw, true
}

// htmlMessage wraps body as a text/html message with an optional charset.
func htmlMessage(body, charset string) []byte {
	ct := "text/html"
	if charset != "" {
		ct += "; charset=" + charset
	}

	return []byte("MIME-Version: 1.0\r\nContent-Type: " + ct + "\r\n\r\n" + body)
}

// plainMessage wraps body as a text/plain message.
func plainMessage(body, params string) []byte {
	ct := "text/plain"
	if params != "" {
		ct += "; " + params
	}

	return []byte("MIME-Version: 1.0\r\nContent-Type: " + ct + "\r\n\r\n" + body)
}

func renderOK(t *testing.T, raw []byte, r render.LinkResolver) render.Result {
	t.Helper()

	out, err := render.Render(raw, render.Options{Resolver: r})
	if err != nil {
		t.Fatalf("Render: %v", err)
	}

	return out
}

// TestPartChoice walks multipart nesting and asserts the html alternative wins
// over plain, and a nested multipart/alternative inside multipart/mixed is
// found (plan §5).
func TestPartChoice(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  string
		kind render.Kind
		want string
	}{
		{
			name: "html_preferred",
			raw: "Content-Type: multipart/alternative; boundary=B\r\n\r\n" +
				"--B\r\nContent-Type: text/plain\r\n\r\nplain body\r\n" +
				"--B\r\nContent-Type: text/html\r\n\r\n<b>html body</b>\r\n--B--\r\n",
			kind: render.KindHTML,
			want: "html body",
		},
		{
			name: "plain_when_no_html",
			raw: "Content-Type: multipart/alternative; boundary=B\r\n\r\n" +
				"--B\r\nContent-Type: text/plain\r\n\r\nonly plain\r\n--B--\r\n",
			kind: render.KindPlain,
			want: "only plain",
		},
		{
			name: "single_html",
			raw:  "Content-Type: text/html\r\n\r\n<p>solo</p>",
			kind: render.KindHTML,
			want: "solo",
		},
		{
			name: "single_plain",
			raw:  "Content-Type: text/plain\r\n\r\nsolo plain",
			kind: render.KindPlain,
			want: "solo plain",
		},
		{
			name: "no_content_type_is_plain",
			raw:  "From: sender@example.com\r\nSubject: bare\r\n\r\nfirst <line>\r\nsecond line\r\n",
			kind: render.KindPlain,
			want: "first &lt;line&gt;<br/>\nsecond line",
		},
		{
			name: "part_without_content_type_is_plain",
			raw: "Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
				"--B\r\n\r\nuntyped part\r\n--B--\r\n",
			kind: render.KindPlain,
			want: "untyped part",
		},
		{
			name: "nested_alternative_in_mixed",
			raw: "Content-Type: multipart/mixed; boundary=OUT\r\n\r\n" +
				"--OUT\r\nContent-Type: multipart/alternative; boundary=IN\r\n\r\n" +
				"--IN\r\nContent-Type: text/plain\r\n\r\nnested plain\r\n" +
				"--IN\r\nContent-Type: text/html\r\n\r\n<i>nested html</i>\r\n--IN--\r\n" +
				"--OUT\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=a.pdf\r\n\r\nPDF\r\n--OUT--\r\n",
			kind: render.KindHTML,
			want: "nested html",
		},
		{
			name: "attachment_only_is_empty",
			raw: "Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
				"--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=a.pdf\r\n\r\nPDF\r\n--B--\r\n",
			kind: render.KindPlain,
			want: "",
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out := renderOK(t, []byte(tc.raw), &fakeResolver{})
			if out.Kind != tc.kind {
				t.Errorf("Kind = %v, want %v", out.Kind, tc.kind)
			}

			empty := tc.want == "" && out.HTML == ""
			if !empty && !strings.Contains(out.HTML, tc.want) {
				t.Errorf("HTML = %q, want substring %q", out.HTML, tc.want)
			}
		})
	}
}

// TestNilResolver proves a nil resolver is refused rather than emitting
// sender-controlled URLs.
func TestNilResolver(t *testing.T) {
	t.Parallel()

	_, err := render.Render(htmlMessage("<p>x</p>", ""), render.Options{})
	if err == nil {
		t.Fatal("Render with nil resolver: want error, got nil")
	}

	var noRes render.ErrNoResolver
	if !errorAs(err, &noRes) {
		t.Errorf("error = %T %v, want ErrNoResolver", err, err)
	}
}

// TestTooLarge proves the 2 MiB cap is enforced before parsing.
func TestTooLarge(t *testing.T) {
	t.Parallel()

	big := make([]byte, (2<<20)+1)
	_, err := render.Render(big, render.Options{Resolver: &fakeResolver{}})
	if err == nil {
		t.Fatal("Render oversized: want error, got nil")
	}

	var large render.ErrTooLarge
	if !errorAs(err, &large) {
		t.Errorf("error = %T %v, want ErrTooLarge", err, err)
	}
}

// TestUnparseable proves a non-MIME body is an error, not a panic or a partial
// string.
func TestUnparseable(t *testing.T) {
	t.Parallel()

	_, err := render.Render([]byte("this is not a message\r\n\r\nno headers"), render.Options{Resolver: &fakeResolver{}})
	if err == nil {
		t.Fatal("Render garbage: want error, got nil")
	}
}

// errorAs is errors.As, kept local so the test file reads plainly.
func errorAs(err error, target any) bool {
	return errors.As(err, target)
}
