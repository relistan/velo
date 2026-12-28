package compose_test

import (
	"bytes"
	"io"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-message"
	gomail "github.com/emersion/go-message/mail"

	"velo/internal/compose"
	"velo/internal/compose/composetest"
)

// fixedNow is the injected clock every build test uses, so Date is stable.
func fixedNow() time.Time { return time.Date(2026, 3, 3, 14, 2, 0, 0, time.UTC) }

// baseMessage is a minimal valid Message the tests tweak.
func baseMessage() compose.Message {
	return compose.Message{
		From:    compose.Address{Name: "Ann Lee", Addr: "ann@example.com"},
		To:      []compose.Address{{Name: "Bob", Addr: "bob@example.com"}},
		Subject: "Project status",
		Body:    compose.Body{HTML: "<p>Hello</p>"},
	}
}

// baseOptions is a valid Options with the injected clock and a fresh IDSource.
func baseOptions() compose.Options {
	return compose.Options{Now: fixedNow(), IDs: composetest.NewIDs()}
}

// topEntity parses raw into a message.Entity.
func topEntity(t *testing.T, raw []byte) *message.Entity {
	t.Helper()

	e, err := message.Read(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse message: %v", err)
	}

	return e
}

// TestBuildNewMessageStructure proves the MIME nesting: a plain reply is a lone
// multipart/alternative of [text/plain, text/html], and an attachment makes it
// multipart/mixed of [alternative, attachment]. It also cross-checks the flat
// mail.CreateReader view.
func TestBuildNewMessageStructure(t *testing.T) {
	t.Parallel()

	t.Run("alternative_only", func(t *testing.T) {
		t.Parallel()

		b, err := compose.Build(baseMessage(), baseOptions())
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		e := topEntity(t, b.Raw)

		mt, _, err := e.Header.ContentType()
		if err != nil {
			t.Fatalf("content type: %v", err)
		}

		if mt != "multipart/alternative" {
			t.Fatalf("top type = %q, want multipart/alternative", mt)
		}

		var types []string

		mr := e.MultipartReader()
		for {
			p, perr := mr.NextPart()
			if perr == io.EOF {
				break
			}

			if perr != nil {
				t.Fatalf("next part: %v", perr)
			}

			pt, _, _ := p.Header.ContentType()
			types = append(types, pt)
		}

		if want := []string{"text/plain", "text/html"}; !equalStrings(types, want) {
			t.Fatalf("alternative parts = %v, want %v", types, want)
		}
	})

	t.Run("mixed_with_attachment", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.Attachments = []compose.Attachment{
			{Filename: "notes.txt", ContentType: "text/plain", Data: []byte("attached")},
		}

		b, err := compose.Build(m, baseOptions())
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		e := topEntity(t, b.Raw)

		mt, _, _ := e.Header.ContentType()
		if mt != "multipart/mixed" {
			t.Fatalf("top type = %q, want multipart/mixed", mt)
		}

		mr := e.MultipartReader()

		first, err := mr.NextPart()
		if err != nil {
			t.Fatalf("next part: %v", err)
		}

		ft, _, _ := first.Header.ContentType()
		if ft != "multipart/alternative" {
			t.Fatalf("first part = %q, want multipart/alternative", ft)
		}

		amr := first.MultipartReader()
		var alt []string

		for {
			p, perr := amr.NextPart()
			if perr == io.EOF {
				break
			}

			if perr != nil {
				t.Fatalf("next alternative part: %v", perr)
			}

			pt, _, _ := p.Header.ContentType()
			alt = append(alt, pt)
		}

		if want := []string{"text/plain", "text/html"}; !equalStrings(alt, want) {
			t.Fatalf("alternative parts = %v, want %v", alt, want)
		}

		second, err := mr.NextPart()
		if err != nil {
			t.Fatalf("next attachment: %v", err)
		}

		at, _, _ := second.Header.ContentType()
		if at != "text/plain" {
			t.Fatalf("attachment type = %q", at)
		}

		body, _ := io.ReadAll(second.Body)
		if string(body) != "attached" {
			t.Fatalf("attachment body = %q", body)
		}

		// Cross-check with the flat mail.CreateReader view: it flattens leaves,
		// so we see the two text parts and the attachment.
		mr2, err := gomail.CreateReader(bytes.NewReader(b.Raw))
		if err != nil {
			t.Fatalf("mail.CreateReader: %v", err)
		}

		var leafTypes []string

		for {
			p, perr := mr2.NextPart()
			if perr == io.EOF {
				break
			}

			if perr != nil {
				t.Fatalf("mail next part: %v", perr)
			}

			switch h := p.Header.(type) {
			case *gomail.InlineHeader:
				ct, _, _ := h.ContentType()
				leafTypes = append(leafTypes, ct)
			case *gomail.AttachmentHeader:
				ct, _, _ := h.ContentType()
				leafTypes = append(leafTypes, "attachment:"+ct)
			}
		}

		want := []string{"text/plain", "text/html", "attachment:text/plain"}
		if !equalStrings(leafTypes, want) {
			t.Fatalf("flat leaves = %v, want %v", leafTypes, want)
		}
	})
}

// TestBuildHeaders proves the header set and RFC 2047 encoding: a non-ASCII
// subject is encoded on the wire and decodes back via Text (not Get).
func TestBuildHeaders(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Subject = "Ré: résumé"
	m.ReplyTo = compose.Address{Addr: "reply@example.com"}
	m.InReplyTo = "orig@example.com"
	m.References = []string{"ref1@example.com", "ref2@example.com"}

	b, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	raw := string(b.Raw)

	if !strings.Contains(raw, "=?utf-8?q?") {
		t.Fatalf("subject not RFC 2047 encoded:\n%s", raw)
	}

	if strings.Contains(raw, "Subject: Ré") {
		t.Fatalf("subject left as raw UTF-8:\n%s", raw)
	}

	if strings.Contains(raw, "User-Agent") {
		t.Fatalf("User-Agent must not be present:\n%s", raw)
	}

	e := topEntity(t, b.Raw)

	subj, err := e.Header.Text("Subject")
	if err != nil {
		t.Fatalf("decode subject: %v", err)
	}

	if subj != "Ré: résumé" {
		t.Fatalf("subject = %q", subj)
	}

	if got := e.Header.Get("Reply-To"); !strings.Contains(got, "reply@example.com") {
		t.Fatalf("Reply-To = %q", got)
	}

	if got := e.Header.Get("In-Reply-To"); got != "<orig@example.com>" {
		t.Fatalf("In-Reply-To = %q", got)
	}

	hdr := gomail.Header{Header: e.Header}
	refs, err := hdr.MsgIDList("References")
	if err != nil {
		t.Fatalf("decode references: %v", err)
	}

	if want := []string{"ref1@example.com", "ref2@example.com"}; !equalStrings(refs, want) {
		t.Fatalf("References = %v, want %v", refs, want)
	}
}

// TestBuildHeaderInjection proves a CRLF in an invented scalar (here the
// subject) is encoded, not passed through: SetText emits =0D=0A and the message
// builds.
func TestBuildHeaderInjection(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Subject = "a\r\nBcc: evil@example.com"

	b, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	raw := string(b.Raw)

	if strings.Contains(raw, "\r\nBcc:") {
		t.Fatalf("injected Bcc leaked into the wire:\n%s", raw)
	}

	if !strings.Contains(raw, "=0D=0A") {
		t.Fatalf("CRLF was not encoded:\n%s", raw)
	}
}

// TestBuildBccPolicy proves Bcc appears only when IncludeBcc is set.
func TestBuildBccPolicy(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Bcc = []compose.Address{{Addr: "bcc@example.com"}}

	t.Run("omitted_for_send", func(t *testing.T) {
		t.Parallel()

		opts := baseOptions()
		opts.IncludeBcc = false

		b, err := compose.Build(m, opts)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		if strings.Contains(string(b.Raw), "Bcc:") {
			t.Fatalf("Bcc present without IncludeBcc:\n%s", b.Raw)
		}
	})

	t.Run("included_for_filing", func(t *testing.T) {
		t.Parallel()

		opts := baseOptions()
		opts.IncludeBcc = true

		b, err := compose.Build(m, opts)
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		if !strings.Contains(string(b.Raw), "Bcc:") {
			t.Fatalf("Bcc missing with IncludeBcc:\n%s", b.Raw)
		}
	})
}

// TestBuildReferencesTrim proves References is deduped and trimmed to the
// newest 20 entries, newest kept.
func TestBuildReferencesTrim(t *testing.T) {
	t.Parallel()

	m := baseMessage()

	refs := make([]string, 0, 25)
	for i := 0; i < 25; i++ {
		refs = append(refs, "ref"+itoa(i)+"@example.com")
	}

	// Duplicate the first so dedupe has work to do.
	refs = append(refs, "ref0@example.com")

	m.References = refs

	b, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	e := topEntity(t, b.Raw)

	hdr := gomail.Header{Header: e.Header}
	got, err := hdr.MsgIDList("References")
	if err != nil {
		t.Fatalf("decode references: %v", err)
	}

	if len(got) != 20 {
		t.Fatalf("References count = %d, want 20", len(got))
	}

	// The newest 20 (ref5..ref24) survive, in order.
	want := make([]string, 0, 20)
	for i := 5; i < 25; i++ {
		want = append(want, "ref"+itoa(i)+"@example.com")
	}

	if !equalStrings(got, want) {
		t.Fatalf("References = %v, want %v", got, want)
	}
}

// TestBuildStableMessageID proves Build reuses a caller-supplied MessageID and
// only mints one when absent.
func TestBuildStableMessageID(t *testing.T) {
	t.Parallel()

	t.Run("reused", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.MessageID = "fixed@example.com"

		b, err := compose.Build(m, baseOptions())
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		if b.MessageID != "fixed@example.com" {
			t.Fatalf("Message-ID = %q, want fixed@example.com", b.MessageID)
		}

		e := topEntity(t, b.Raw)
		hdr := gomail.Header{Header: e.Header}
		if got, _ := hdr.MessageID(); got != "fixed@example.com" {
			t.Fatalf("header Message-ID = %q", got)
		}
	})

	t.Run("minted", func(t *testing.T) {
		t.Parallel()

		b, err := compose.Build(baseMessage(), baseOptions())
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		if b.MessageID != "msg1@example.com" {
			t.Fatalf("Message-ID = %q, want msg1@example.com", b.MessageID)
		}
	})
}

// TestBuildMessageIDFromDomain proves the production IDSource mints a
// Message-ID that carries the From domain and that go-message parses it (SPEC
// §12.2: <random@from-domain>). The local part is not pinned; the relationship
// is (TESTING §4.2).
func TestBuildMessageIDFromDomain(t *testing.T) {
	t.Parallel()

	b, err := compose.Build(baseMessage(), compose.Options{
		Now: fixedNow(),
		IDs: compose.NewIDs(bytes.NewReader(bytes.Repeat([]byte{0x5a}, 64))),
	})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	if !strings.HasSuffix(b.MessageID, "@example.com") {
		t.Fatalf("MessageID = %q, want a @example.com domain", b.MessageID)
	}

	e := topEntity(t, b.Raw)

	// go-message's own accessor is the parser a receiving client runs; it
	// rejects a domainless msg-id ("mail: missing '@' in msg-id").
	hdr := gomail.Header{Header: e.Header}

	got, err := hdr.MessageID()
	if err != nil {
		t.Fatalf("parse Message-Id: %v", err)
	}

	if got != b.MessageID {
		t.Fatalf("header Message-Id = %q, Built.MessageID = %q", got, b.MessageID)
	}

	if !strings.Contains(string(b.Raw), "Message-Id: <"+b.MessageID+">") {
		t.Fatalf("wire Message-Id does not carry %q:\n%s", b.MessageID, b.Raw)
	}
}

// TestBuildDropsBadRecipients proves a malformed To/Cc entry is dropped rather
// than corrupting the whole header: the valid recipient survives and the header
// round-trips through net/mail (plan §3).
func TestBuildDropsBadRecipients(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.To = []compose.Address{{Addr: "not an address"}, {Name: "Bob", Addr: "bob@example.com"}}
	m.Cc = []compose.Address{{Name: "Cy", Addr: "cy@example.com"}, {Name: "Bad", Addr: "bad cc"}}

	b, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	e := topEntity(t, b.Raw)
	hdr := gomail.Header{Header: e.Header}

	to, err := hdr.AddressList("To")
	if err != nil {
		t.Fatalf("parse To: %v", err)
	}

	if len(to) != 1 || to[0].Address != "bob@example.com" {
		t.Fatalf("To = %+v, want just bob@example.com", to)
	}

	cc, err := hdr.AddressList("Cc")
	if err != nil {
		t.Fatalf("parse Cc: %v", err)
	}

	if len(cc) != 1 || cc[0].Address != "cy@example.com" {
		t.Fatalf("Cc = %+v, want just cy@example.com", cc)
	}
}

// TestBuildRejectsBadSender proves an unparseable From is a validation error
// (ErrBadSender) with a zero Built, not a corrupt sender header.
func TestBuildRejectsBadSender(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.From = compose.Address{Name: "bad from", Addr: "not an address"}

	b, err := compose.Build(m, baseOptions())
	if err != compose.ErrBadSender {
		t.Fatalf("err = %v, want ErrBadSender", err)
	}

	if b.Raw != nil || b.MessageID != "" {
		t.Fatalf("nonzero Built on error: %+v", b)
	}
}

// TestBuildErrors proves each validation error returns a zero Built.
func TestBuildErrors(t *testing.T) {
	t.Parallel()

	t.Run("no_sender", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.From = compose.Address{}

		b, err := compose.Build(m, baseOptions())
		if err != compose.ErrNoSender {
			t.Fatalf("err = %v, want ErrNoSender", err)
		}

		if b.Raw != nil || b.MessageID != "" {
			t.Fatalf("nonzero Built on error: %+v", b)
		}
	})

	t.Run("no_ids", func(t *testing.T) {
		t.Parallel()

		opts := baseOptions()
		opts.IDs = nil

		if _, err := compose.Build(baseMessage(), opts); err != compose.ErrNoIDs {
			t.Fatalf("err = %v, want ErrNoIDs", err)
		}
	})

	t.Run("no_date", func(t *testing.T) {
		t.Parallel()

		opts := baseOptions()
		opts.Now = time.Time{}

		if _, err := compose.Build(baseMessage(), opts); err != compose.ErrNoDate {
			t.Fatalf("err = %v, want ErrNoDate", err)
		}
	})

	t.Run("unresolved_attachment", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.Attachments = []compose.Attachment{
			{Filename: "x.bin", Ref: &compose.PartRef{MessageRowID: 1, Part: "2"}},
		}

		b, err := compose.Build(m, baseOptions())
		if err != compose.ErrUnresolvedAttachment {
			t.Fatalf("err = %v, want ErrUnresolvedAttachment", err)
		}

		if b.Raw != nil {
			t.Fatalf("nonzero Built on unresolved attachment: %+v", b)
		}
	})
}

// TestBuildSizeLimits proves both size scopes return populated Built with an
// ErrTooLarge.
func TestBuildSizeLimits(t *testing.T) {
	t.Parallel()

	t.Run("attachment_mb", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.Attachments = []compose.Attachment{
			{Filename: "big.bin", ContentType: "application/octet-stream", Data: bytes.Repeat([]byte("x"), 2048)},
		}

		opts := baseOptions()
		opts.AttachmentMaxBytes = 1024

		b, err := compose.Build(m, opts)

		var tooLarge *compose.ErrTooLarge
		if !asErr(err, &tooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}

		if tooLarge.Scope != "attachment_mb" {
			t.Fatalf("scope = %q", tooLarge.Scope)
		}

		if b.Size == 0 || b.AttachmentBytes == 0 {
			t.Fatalf("Built not populated on ErrTooLarge: %+v", b)
		}
	})

	t.Run("smtp_size", func(t *testing.T) {
		t.Parallel()

		opts := baseOptions()
		opts.SMTPMaxBytes = 10

		b, err := compose.Build(baseMessage(), opts)

		var tooLarge *compose.ErrTooLarge
		if !asErr(err, &tooLarge) {
			t.Fatalf("err = %v, want ErrTooLarge", err)
		}

		if tooLarge.Scope != "smtp_size" {
			t.Fatalf("scope = %q", tooLarge.Scope)
		}

		if b.Size == 0 {
			t.Fatalf("Built not populated on ErrTooLarge: %+v", b)
		}
	})
}

// TestBuildOmitAttachments proves OmitAttachments drops the attachment and the
// mixed wrapper, whether or not the body is plain.
func TestBuildOmitAttachments(t *testing.T) {
	t.Parallel()

	for _, plain := range []bool{false, true} {
		name := "html"
		if plain {
			name = "plain"
		}

		t.Run(name, func(t *testing.T) {
			t.Parallel()

			m := baseMessage()
			m.Body.Plain = plain
			m.Body.Text = "Body"
			m.Attachments = []compose.Attachment{
				{Filename: "a.bin", ContentType: "application/octet-stream", Data: []byte("bytes")},
			}

			opts := baseOptions()
			opts.OmitAttachments = true

			b, err := compose.Build(m, opts)
			if err != nil {
				t.Fatalf("Build: %v", err)
			}

			if strings.Contains(string(b.Raw), "filename=") {
				t.Fatalf("attachment present despite OmitAttachments:\n%s", b.Raw)
			}

			if b.AttachmentBytes != 0 {
				t.Fatalf("AttachmentBytes = %d, want 0", b.AttachmentBytes)
			}
		})
	}
}

// TestBuildConcurrent proves Build is safe to call from many goroutines at once.
func TestBuildConcurrent(t *testing.T) {
	t.Parallel()

	var wg sync.WaitGroup

	for i := 0; i < 8; i++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			b, err := compose.Build(baseMessage(), baseOptions())
			if err != nil {
				t.Errorf("Build: %v", err)

				return
			}

			if len(b.Raw) == 0 {
				t.Error("empty message")
			}
		}()
	}

	wg.Wait()
}

// TestBuildDeterministic proves two builds with the same injected clock and IDs
// produce identical bytes.
func TestBuildDeterministic(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Attachments = []compose.Attachment{
		{Filename: "a.txt", ContentType: "text/plain", Data: []byte("hi")},
	}

	b1, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build 1: %v", err)
	}

	b2, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build 2: %v", err)
	}

	if !bytes.Equal(b1.Raw, b2.Raw) {
		t.Fatalf("builds differ:\n%s\n---\n%s", b1.Raw, b2.Raw)
	}
}

// TestBuildPlainTextOnly proves plain mode sends one text/plain part, uses
// Body.Text verbatim when set, and falls back to HTMLToText when empty.
func TestBuildPlainTextOnly(t *testing.T) {
	t.Parallel()

	t.Run("explicit_text", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.Body = compose.Body{HTML: "<p>ignored</p>", Text: "verbatim body", Plain: true}

		b, err := compose.Build(m, baseOptions())
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		e := topEntity(t, b.Raw)

		mt, _, _ := e.Header.ContentType()
		if mt != "text/plain" {
			t.Fatalf("top type = %q, want text/plain", mt)
		}

		body, _ := io.ReadAll(e.Body)
		if string(body) != "verbatim body" {
			t.Fatalf("body = %q", body)
		}
	})

	t.Run("derived_text", func(t *testing.T) {
		t.Parallel()

		m := baseMessage()
		m.Body = compose.Body{HTML: "<div>Hello</div>", Plain: true}

		b, err := compose.Build(m, baseOptions())
		if err != nil {
			t.Fatalf("Build: %v", err)
		}

		e := topEntity(t, b.Raw)

		body, _ := io.ReadAll(e.Body)
		got := strings.ReplaceAll(string(body), "\r\n", "\n")
		if got != "Hello\n" {
			t.Fatalf("body = %q, want %q", got, "Hello\n")
		}
	})
}

// TestBuildReplyTextMatchesQuote proves the decoded text/plain of a built reply
// (CRLF normalised to LF) equals ReplyQuote's text.
func TestBuildReplyTextMatchesQuote(t *testing.T) {
	t.Parallel()

	o := sampleOriginal()
	m := compose.Reply(o, compose.ReplyOptions{From: baseMessage().From})

	_, wantText := compose.ReplyQuote(o)

	b, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	e := topEntity(t, b.Raw)

	mr := e.MultipartReader()

	first, err := mr.NextPart()
	if err != nil {
		t.Fatalf("next part: %v", err)
	}

	body, _ := io.ReadAll(first.Body)

	got := strings.ReplaceAll(string(body), "\r\n", "\n")
	if got != wantText {
		t.Fatalf("built reply text = %q, want %q", got, wantText)
	}
}

// helpers

func equalStrings(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	for i := range a {
		if a[i] != b[i] {
			return false
		}
	}

	return true
}

func itoa(n int) string {
	if n == 0 {
		return "0"
	}

	var d [20]byte

	i := len(d)
	for n > 0 {
		i--
		d[i] = byte('0' + n%10)
		n /= 10
	}

	return string(d[i:])
}
