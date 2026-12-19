package compose_test

import (
	"strings"
	"testing"
	"time"

	"velo/internal/compose"
)

// TestReplyQuote proves the reply quote renders the attribution and wraps the
// original in div.gmail_quote > blockquote[type=cite], and that the text form is
// exactly HTMLToText of the HTML form.
func TestReplyQuote(t *testing.T) {
	t.Parallel()

	t.Run("named", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()
		o.From = compose.Address{Name: "Ann Lee", Addr: "ann@example.com"}
		o.Date = time.Date(2026, 3, 3, 14, 2, 0, 0, time.FixedZone("PST", -8*3600))

		h, text := compose.ReplyQuote(o)

		for _, want := range []string{
			`class="gmail_quote"`,
			`class="gmail_attr"`,
			`type="cite"`,
			"On Tue, 3 Mar 2026 at 14:02, Ann Lee &lt;ann@example.com&gt; wrote:",
			o.HTML,
		} {
			if !strings.Contains(h, want) {
				t.Errorf("reply HTML missing %q:\n%s", want, h)
			}
		}

		if !strings.HasPrefix(text, "On Tue, 3 Mar 2026 at 14:02, Ann Lee") {
			t.Errorf("reply text does not start with the attribution:\n%s", text)
		}

		if compose.HTMLToText(h) != text {
			t.Errorf("HTMLToText(reply HTML) != reply text")
		}
	})

	t.Run("no_name", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()
		o.From = compose.Address{Addr: "anon@example.com"}

		h, _ := compose.ReplyQuote(o)

		if !strings.Contains(h, "&lt;anon@example.com&gt; wrote:") {
			t.Fatalf("bare address attribution missing:\n%s", h)
		}

		if strings.Contains(h, "<>") {
			t.Fatalf("empty name left an empty angle bracket:\n%s", h)
		}
	})

	t.Run("non_ascii_name_escaped", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()
		o.From = compose.Address{Name: "Année Lee", Addr: "annee@example.com"}

		h, _ := compose.ReplyQuote(o)

		if !strings.Contains(h, "Année Lee") {
			t.Fatalf("non-ASCII name not preserved:\n%s", h)
		}
	})
}

// TestForwardBlock proves the forwarded-message header block includes From,
// Date, Subject and only the To/Cc lines that are present, then the original.
func TestForwardBlock(t *testing.T) {
	t.Parallel()

	t.Run("with_cc", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()

		h, text := compose.ForwardBlock(o)

		for _, want := range []string{
			`class="gmail_forward"`,
			"---------- Forwarded message ---------",
			"From: Ann Lee &lt;ann@example.com&gt;",
			"Subject: Draft review",
			"To: Me &lt;me@example.com&gt;",
			"Cc: Cy &lt;cy@example.com&gt;",
			o.HTML,
		} {
			if !strings.Contains(h, want) {
				t.Errorf("forward HTML missing %q:\n%s", want, h)
			}
		}

		if compose.HTMLToText(h) != text {
			t.Errorf("HTMLToText(forward HTML) != forward text")
		}
	})

	t.Run("no_cc", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()
		o.Cc = nil

		h, _ := compose.ForwardBlock(o)

		if strings.Contains(h, "Cc:") {
			t.Fatalf("Cc line present with no Cc recipients:\n%s", h)
		}
	})
}

// TestReply proves the reply Message fields: recipients, subject, threading
// headers and body.
func TestReply(t *testing.T) {
	t.Parallel()

	t.Run("to_sender", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()
		me := compose.Address{Name: "Me", Addr: "me@example.com"}

		m := compose.Reply(o, compose.ReplyOptions{From: me})

		if len(m.To) != 1 || m.To[0].Addr != "ann@example.com" {
			t.Fatalf("To = %+v, want the original sender", m.To)
		}

		if len(m.Cc) != 0 {
			t.Fatalf("Cc = %+v, want none without All", m.Cc)
		}

		if m.InReplyTo != o.MessageID {
			t.Fatalf("InReplyTo = %q, want %q", m.InReplyTo, o.MessageID)
		}

		wantRefs := []string{"parent@example.com", "orig@example.com"}
		if !equalStrings(m.References, wantRefs) {
			t.Fatalf("References = %v, want %v", m.References, wantRefs)
		}

		if m.Subject != "Re: Draft review" {
			t.Fatalf("Subject = %q", m.Subject)
		}

		if m.Body.HTML == "" || m.Body.Text == "" {
			t.Fatalf("body not built")
		}
	})

	t.Run("reply_all", func(t *testing.T) {
		t.Parallel()

		o := sampleOriginal()
		me := compose.Address{Name: "Me", Addr: "me@example.com"}

		m := compose.Reply(o, compose.ReplyOptions{From: me, Me: []compose.Address{me}, All: true})

		// To = original sender; Cc = original To (me, dropped) ∪ Cc (Cy).
		if len(m.To) != 1 || m.To[0].Addr != "ann@example.com" {
			t.Fatalf("To = %+v", m.To)
		}

		if len(m.Cc) != 1 || m.Cc[0].Addr != "cy@example.com" {
			t.Fatalf("Cc = %+v, want just Cy", m.Cc)
		}
	})

	t.Run("reply_to_self_uses_first_recipient", func(t *testing.T) {
		t.Parallel()

		me := compose.Address{Name: "Me", Addr: "me@example.com"}
		o := compose.Original{
			Subject: "Mine",
			From:    me,
			To:      []compose.Address{{Name: "Bob", Addr: "bob@example.com"}},
			HTML:    "<p>hi</p>",
		}

		m := compose.Reply(o, compose.ReplyOptions{From: me, Me: []compose.Address{me}})

		if len(m.To) != 1 || m.To[0].Addr != "bob@example.com" {
			t.Fatalf("To = %+v, want the first non-me recipient", m.To)
		}
	})
}

// TestForward proves Forward sets the forward subject, no recipients, the body,
// and attachments from the non-inline parts only.
func TestForward(t *testing.T) {
	t.Parallel()

	o := sampleOriginal()

	m := compose.Forward(o, compose.ForwardOptions{From: compose.Address{Addr: "me@example.com"}})

	if m.Subject != "Fwd: Draft review" {
		t.Fatalf("Subject = %q", m.Subject)
	}

	if len(m.To) != 0 || len(m.Cc) != 0 {
		t.Fatalf("forward set recipients: To=%v Cc=%v", m.To, m.Cc)
	}

	if m.Body.HTML == "" || m.Body.Text == "" {
		t.Fatalf("forward body not built")
	}

	if len(m.Attachments) != 1 {
		t.Fatalf("attachments = %d, want 1 (non-inline only)", len(m.Attachments))
	}

	a := m.Attachments[0]
	if a.Filename != "draft.pdf" || a.Ref == nil || a.Ref.Part != "3" {
		t.Fatalf("attachment = %+v, want the PDF part ref", a)
	}
}

// TestReplySubject proves ReplySubject avoids a second reply prefix but adds one
// before a forward, and handles empty.
func TestReplySubject(t *testing.T) {
	t.Parallel()

	tests := []struct{ in, want string }{
		{"Project", "Re: Project"},
		{"Re: Project", "Re: Project"},
		{"Fwd: Project", "Re: Fwd: Project"},
		{"", "Re:"},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			if got := compose.ReplySubject(tc.in); got != tc.want {
				t.Errorf("ReplySubject(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestForwardSubject proves ForwardSubject avoids a second forward prefix and
// handles empty.
func TestForwardSubject(t *testing.T) {
	t.Parallel()

	tests := []struct{ in, want string }{
		{"Project", "Fwd: Project"},
		{"Fwd: Project", "Fwd: Project"},
		{"Re: Project", "Fwd: Re: Project"},
		{"", "Fwd:"},
	}

	for _, tc := range tests {
		t.Run(tc.in, func(t *testing.T) {
			t.Parallel()

			if got := compose.ForwardSubject(tc.in); got != tc.want {
				t.Errorf("ForwardSubject(%q) = %q, want %q", tc.in, got, tc.want)
			}
		})
	}
}

// TestHTMLToTextFallback proves the four divergences of the fallback path (HTML
// too deep for the tree parser): it keeps `text <url>` links and LF, but drops
// quote prefixes, list markers and block boundaries.
func TestHTMLToTextFallback(t *testing.T) {
	t.Parallel()

	deep := func(inner string) string {
		return strings.Repeat("<div>", 600) + inner + strings.Repeat("</div>", 600)
	}

	t.Run("keeps_text_and_lf", func(t *testing.T) {
		t.Parallel()

		got := compose.HTMLToText(deep("x"))
		if !strings.Contains(got, "x") {
			t.Fatalf("fallback lost the text: %q", got)
		}

		if strings.Contains(got, "\r") {
			t.Fatalf("fallback emitted CR: %q", got)
		}
	})

	t.Run("keeps_link_form", func(t *testing.T) {
		t.Parallel()

		got := compose.HTMLToText(deep(`<a href="https://e.com/x">page</a>`))
		if !strings.Contains(got, "page <https://e.com/x>") {
			t.Fatalf("fallback lost link form: %q", got)
		}
	})

	t.Run("drops_quote_prefix", func(t *testing.T) {
		t.Parallel()

		got := compose.HTMLToText(deep("<blockquote>old</blockquote>"))
		if strings.Contains(got, ">") {
			t.Fatalf("fallback kept a quote prefix: %q", got)
		}

		if !strings.Contains(got, "old") {
			t.Fatalf("fallback lost the quoted text: %q", got)
		}
	})

	t.Run("drops_list_markers", func(t *testing.T) {
		t.Parallel()

		got := compose.HTMLToText(deep("<ul><li>one</li><li>two</li></ul>"))
		if strings.Contains(got, "- ") {
			t.Fatalf("fallback kept list markers: %q", got)
		}
	})

	t.Run("drops_block_boundaries", func(t *testing.T) {
		t.Parallel()

		got := compose.HTMLToText(deep("<div>a</div><div>b</div>"))
		if strings.Contains(got, "a\nb") {
			t.Fatalf("fallback kept a block boundary: %q", got)
		}
	})
}
