package compose_test

import (
	"bytes"
	"errors"
	"io"
	"strings"
	"testing"

	"github.com/emersion/go-message"

	"velo/internal/compose"
	"velo/internal/compose/composetest"
)

// addr assembles a test address from parts, so no literal address appears in the
// source (TESTING §4.2 style; the repo's other fixtures do the same).
func addr(local string) string { return local + "@" + "example.test" }

// TestParseDraftRoundTrip proves ParseDraft is the inverse of Build: a built
// message parses back into the same compose state, including recipients,
// subject, body, attachment refs and the stable Message-ID (024, plan §5).
func TestParseDraftRoundTrip(t *testing.T) {
	t.Parallel()

	m := compose.Message{
		From:       compose.Address{Name: "Ann Lee", Addr: addr("ann")},
		ReplyTo:    compose.Address{Name: "Ann", Addr: addr("reply")},
		To:         []compose.Address{{Name: "Bob", Addr: addr("bob")}, {Addr: addr("dave")}},
		Cc:         []compose.Address{{Name: "Cy", Addr: addr("cy")}},
		Bcc:        []compose.Address{{Addr: addr("erin")}},
		Subject:    "Project status — Q1",
		Body:       compose.Body{HTML: "<p>Hello <b>there</b></p>"},
		InReplyTo:  "parent-id@" + "example.test",
		References: []string{"ref-one@" + "example.test", "ref-two@" + "example.test"},
		Attachments: []compose.Attachment{
			{Filename: "notes.txt", ContentType: "text/plain", Data: []byte("some notes")},
			{Filename: "chart.png", ContentType: "image/png", Data: []byte{0x89, 'P', 'N', 'G', 0x00, 0x01}},
		},
	}

	opts := baseOptions()
	opts.IncludeBcc = true
	opts.Now = fixedNow()

	built, err := compose.Build(m, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	if parsed.Message.MessageID != built.MessageID {
		t.Errorf("MessageID = %q, want %q (stable across saves)", parsed.Message.MessageID, built.MessageID)
	}

	if parsed.Message.Subject != m.Subject {
		t.Errorf("Subject = %q, want %q", parsed.Message.Subject, m.Subject)
	}

	if got := parsed.Message.To; len(got) != 2 || got[0].Addr != addr("bob") || got[1].Addr != addr("dave") {
		t.Errorf("To = %+v, want bob and dave", got)
	}

	if got := parsed.Message.Cc; len(got) != 1 || got[0].Addr != addr("cy") {
		t.Errorf("Cc = %+v, want cy", got)
	}

	if got := parsed.Message.Bcc; len(got) != 1 || got[0].Addr != addr("erin") {
		t.Errorf("Bcc = %+v, want erin", got)
	}

	if parsed.Message.From.Addr != addr("ann") {
		t.Errorf("From = %+v", parsed.Message.From)
	}

	if parsed.Message.InReplyTo != m.InReplyTo {
		t.Errorf("InReplyTo = %q, want %q", parsed.Message.InReplyTo, m.InReplyTo)
	}

	if len(parsed.Message.References) != len(m.References) {
		t.Errorf("References = %v, want %v", parsed.Message.References, m.References)
	}

	if !strings.Contains(parsed.Message.Body.HTML, "Hello") {
		t.Errorf("HTML = %q, want the editor HTML back", parsed.Message.Body.HTML)
	}

	if parsed.Message.Body.Plain {
		t.Errorf("Body.Plain = true, want false for an HTML draft")
	}

	// An HTML draft parses back with its HTML only: the stored text/plain half is
	// the derived alternative, so handing it back as Body.Text would let an edit
	// to the HTML re-save a stale plain part (SPEC §12.2, 024 review B3).
	if parsed.Message.Body.Text != "" {
		t.Errorf("Text = %q, want empty for an HTML draft", parsed.Message.Body.Text)
	}

	if len(parsed.Attachments) != 2 {
		t.Fatalf("attachments = %d, want 2", len(parsed.Attachments))
	}

	// The attachment paths are distinct and stable ("2" then "3" under
	// multipart/mixed), and the filenames and types survive.
	if parsed.Attachments[0].Part == parsed.Attachments[1].Part {
		t.Errorf("attachment parts collide: %+v", parsed.Attachments)
	}

	seen := map[string]bool{}
	for _, a := range parsed.Attachments {
		seen[a.Filename+"/"+a.ContentType] = true

		if a.Size <= 0 {
			t.Errorf("attachment %+v has no size", a)
		}

		if len(a.Data) != int(a.Size) {
			t.Errorf("attachment %q has %d bytes, want %d", a.Filename, len(a.Data), a.Size)
		}
	}

	if !seen["notes.txt/text/plain"] || !seen["chart.png/image/png"] {
		t.Errorf("attachments = %+v, want notes.txt and chart.png", parsed.Attachments)
	}

	if parsed.Size != int64(len(built.Raw)) {
		t.Errorf("Size = %d, want %d", parsed.Size, len(built.Raw))
	}
}

// TestParseDraftPendingAttachments proves a size-gated autosave records the
// uploads it omitted, so a reopened draft can keep them (037 B4). A header value
// that is not a valid token is ignored rather than failing the whole draft.
func TestParseDraftPendingAttachments(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Attachments = []compose.Attachment{
		{Filename: "large.bin", ContentType: "application/octet-stream", Data: []byte("bytes"), UploadID: "0a0b0c0d0e0f1011"},
	}

	opts := baseOptions()
	opts.IncludeForwardedFrom = true
	opts.OmitAttachments = true

	built, err := compose.Build(m, opts)
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	if len(parsed.PendingAttachments) != 1 {
		t.Fatalf("pending = %+v, want the omitted upload", parsed.PendingAttachments)
	}

	p := parsed.PendingAttachments[0]
	if p.UploadID != "0a0b0c0d0e0f1011" || p.Filename != "large.bin" || p.ContentType != "application/octet-stream" {
		t.Errorf("pending = %+v, want the upload id, name and type", p)
	}

	// A malformed pending header is dropped, not fatal: the draft still parses.
	raw := bytes.Replace(built.Raw, []byte("X-Velo-Pending-Attachment: "), []byte("X-Velo-Pending-Attachment: !!"), 1)

	parsed, err = compose.ParseDraft(raw)
	if err != nil {
		t.Fatalf("ParseDraft(malformed pending): %v", err)
	}

	if len(parsed.PendingAttachments) != 0 {
		t.Errorf("pending = %+v, want the malformed value dropped", parsed.PendingAttachments)
	}
}

// TestParseDraftPlainMode proves a plain-mode message (a lone text/plain part)
// parses back as plain mode with no HTML half.
func TestParseDraftPlainMode(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Body = compose.Body{Text: "line one\nline two\n", Plain: true}

	built, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	if !parsed.Message.Body.Plain {
		t.Errorf("Body.Plain = false, want true for a plain-mode draft")
	}

	if parsed.Message.Body.HTML != "" {
		t.Errorf("HTML = %q, want empty", parsed.Message.Body.HTML)
	}

	if !strings.Contains(parsed.Message.Body.Text, "line one") {
		t.Errorf("Text = %q", parsed.Message.Body.Text)
	}
}

// TestParseDraftPlainRoundTrip is the 037 B3' contract: a plain draft whose
// text looks like markup and has line breaks parses back into compose state and
// re-saves the same text/plain byte for byte. Seeding the raw text as editor HTML
// would instead treat it as markup on display and on the next HTMLToText pass.
func TestParseDraftPlainRoundTrip(t *testing.T) {
	t.Parallel()

	const text = "Hi <name> & co\nsecond line: a <b> c, x < y & z\n"

	m := baseMessage()
	m.Body = compose.Body{Text: text, Plain: true}

	opts := baseOptions()

	first, err := compose.Build(m, opts)
	if err != nil {
		t.Fatalf("Build(first): %v", err)
	}

	parsed, err := compose.ParseDraft(first.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	if !parsed.Message.Body.Plain {
		t.Fatalf("Body.Plain = false, want true")
	}

	second, err := compose.Build(parsed.Message, opts)
	if err != nil {
		t.Fatalf("Build(second): %v", err)
	}

	reparsed, err := compose.ParseDraft(second.Raw)
	if err != nil {
		t.Fatalf("ParseDraft(second): %v", err)
	}

	if reparsed.Message.Body.Text != text {
		t.Errorf("round-tripped text = %q, want %q", reparsed.Message.Body.Text, text)
	}
}

// TestParseDraftMalformed proves unparseable bytes are refused rather than
// returning a half-filled state.
func TestParseDraftMalformed(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		raw  []byte
	}{
		{name: "no_header_colon", raw: []byte("this is not a header line\r\n\r\nbody")},
		{name: "empty", raw: nil},
	}

	for _, c := range cases {
		c := c

		t.Run(c.name, func(t *testing.T) {
			t.Parallel()

			if _, err := compose.ParseDraft(c.raw); err == nil {
				t.Fatalf("ParseDraft(%q) = nil error, want ErrMalformedDraft", c.raw)
			}
		})
	}

	// A message with a blank header block but a body still parses (an empty
	// draft with a typed body).
	parsed, err := compose.ParseDraft([]byte("\r\n\r\nhello"))
	if err != nil {
		t.Fatalf("ParseDraft(empty-headers) = %v, want it to parse", err)
	}

	if !strings.Contains(parsed.Message.Body.Text, "hello") {
		t.Errorf("Text = %q, want hello", parsed.Message.Body.Text)
	}
}

// TestParseDraftRoundTripStableMessageID proves the ID the worker must reuse
// across saves is the one Build returned and ParseDraft reads back, so a save
// chain never forks the draft (SPEC §12.1, P1).
func TestParseDraftRoundTripStableMessageID(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	ids := composetest.NewIDs()

	first, err := compose.Build(m, compose.Options{Now: fixedNow(), IDs: ids})
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	parsed, err := compose.ParseDraft(first.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	// A second save reuses the Message-ID the parse returned.
	m.MessageID = parsed.Message.MessageID

	second, err := compose.Build(m, compose.Options{Now: fixedNow(), IDs: ids})
	if err != nil {
		t.Fatalf("Build(second): %v", err)
	}

	if second.MessageID != first.MessageID {
		t.Errorf("second MessageID = %q, want the reused %q", second.MessageID, first.MessageID)
	}

	reparsed, err := compose.ParseDraft(second.Raw)
	if err != nil {
		t.Fatalf("ParseDraft(second): %v", err)
	}

	if reparsed.Message.MessageID != first.MessageID {
		t.Errorf("reparsed MessageID = %q, want %q", reparsed.Message.MessageID, first.MessageID)
	}
}

// TestParseDraftNoAttachments proves an attachment-free multipart/alternative
// parses with no attachment refs.
func TestParseDraftNoAttachments(t *testing.T) {
	t.Parallel()

	built, err := compose.Build(baseMessage(), baseOptions())
	if err != nil {
		t.Fatalf("Build: %v", err)
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	if len(parsed.Attachments) != 0 {
		t.Errorf("attachments = %+v, want none", parsed.Attachments)
	}
}

// TestParseDraftIgnoresUnknownCharsetBody proves a body with an unknown charset
// still parses (drop-in behaviour) instead of failing the whole draft.
func TestParseDraftIgnoresUnknownCharsetBody(t *testing.T) {
	t.Parallel()

	raw := bytes.Join([][]byte{
		[]byte("From: " + addr("ann") + "\r\n"),
		[]byte("Subject: odd\r\n"),
		[]byte("MIME-Version: 1.0\r\n"),
		[]byte("Content-Type: text/plain; charset=x-nope\r\n"),
		[]byte("\r\n"),
		[]byte("body\r\n"),
	}, nil)

	if _, err := compose.ParseDraft(raw); err != nil {
		t.Fatalf("ParseDraft(unknown charset) = %v, want it to parse", err)
	}
}

// textParts returns the decoded text/plain and text/html bodies of a built
// alternative message, so a test can assert what the plain half carries.
func textParts(t *testing.T, raw []byte) (plain, htmlBody string) {
	t.Helper()

	e, err := message.Read(bytes.NewReader(raw))
	if err != nil {
		t.Fatalf("parse message: %v", err)
	}

	mr := e.MultipartReader()
	if mr == nil {
		t.Fatalf("message is not multipart")
	}

	for {
		p, perr := mr.NextPart()
		if perr == io.EOF {
			return plain, htmlBody
		}

		if perr != nil {
			t.Fatalf("next part: %v", perr)
		}

		mt, _, _ := p.Header.ContentType()

		body, _ := io.ReadAll(p.Body)

		switch mt {
		case "text/plain":
			plain = string(body)
		case "text/html":
			htmlBody = string(body)
		}
	}
}

// TestParseDraftEditAfterParseFollowsHTML proves the SPEC §12.2 rule that the
// text/plain part is generated from the editor's HTML: a draft built, parsed back
// and then edited must not carry the stale plain alternative (024 review B3).
func TestParseDraftEditAfterParseFollowsHTML(t *testing.T) {
	t.Parallel()

	m := baseMessage()
	m.Body = compose.Body{HTML: "<p>first version</p>"}

	opts := baseOptions()

	first, err := compose.Build(m, opts)
	if err != nil {
		t.Fatalf("Build(first): %v", err)
	}

	parsed, err := compose.ParseDraft(first.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	// The parsed state carries the HTML only; the derived plain half is not
	// offered back as compose text.
	if parsed.Message.Body.Text != "" {
		t.Fatalf("parsed Text = %q, want empty for an HTML draft", parsed.Message.Body.Text)
	}

	parsed.Message.Body.HTML = "<p>second version</p>"

	second, err := compose.Build(parsed.Message, opts)
	if err != nil {
		t.Fatalf("Build(second): %v", err)
	}

	plain, htmlBody := textParts(t, second.Raw)

	if strings.Contains(plain, "first version") {
		t.Errorf("text/plain = %q, want it regenerated from the edited HTML", plain)
	}

	if !strings.Contains(plain, "second version") {
		t.Errorf("text/plain = %q, want the edited HTML's text", plain)
	}

	if !strings.Contains(htmlBody, "second version") {
		t.Errorf("text/html = %q, want the edited HTML", htmlBody)
	}
}

// TestParseDraftMaxLengthMessageID pins the Message-ID bound to a round trip
// rather than to a number: an id at compose.MaxMessageIDLen is written to the
// server and read back byte for byte, and one octet longer is refused by Build
// instead of being accepted and then silently lost (024 review B5).
//
// The failure this guards is the whole point of the drafts item — the verified
// delete compares the id it reads back off the server with the id the next save
// reuses — so an accepted-but-unreadable id turns every later autosave into a
// duplicate. The old constant (998) accepted a band of ids that go-message
// folded; the measurement below is why the bound is the rendered line, not the
// bare id.
func TestParseDraftMaxLengthMessageID(t *testing.T) {
	t.Parallel()

	// "@example.test" keeps a real, parseable domain on every id.
	const suffix = "@example.test"

	m := baseMessage()
	m.MessageID = strings.Repeat("a", compose.MaxMessageIDLen-len(suffix)) + suffix

	built, err := compose.Build(m, baseOptions())
	if err != nil {
		t.Fatalf("Build(id at the bound) = %v, want it accepted", err)
	}

	parsed, err := compose.ParseDraft(built.Raw)
	if err != nil {
		t.Fatalf("ParseDraft: %v", err)
	}

	if parsed.Message.MessageID != m.MessageID {
		t.Fatalf("parsed MessageID = %d octets, want the %d-octet id back unchanged",
			len(parsed.Message.MessageID), len(m.MessageID))
	}

	// Why that is the bound: the rendered line — label, brackets and value — is
	// what go-message measures, and it must still fit RFC 5322's 998 octets.
	if line := "Message-Id: <" + built.MessageID + ">"; len(line) > 998 {
		t.Fatalf("Message-Id line for an id of %d octets is %d octets, want <= 998",
			len(built.MessageID), len(line))
	}

	// One octet over the bound is refused at Build, so no save can append a copy
	// the verified delete could never match.
	m.MessageID = strings.Repeat("a", compose.MaxMessageIDLen-len(suffix)+1) + suffix

	if _, err := compose.Build(m, baseOptions()); !errors.Is(err, compose.ErrBadMessageID) {
		t.Fatalf("Build(id over the bound) = %v, want ErrBadMessageID", err)
	}
}

// TestBuildLongFromDomainProvesMintingBound proves the derivation is the same on
// the server side: a From domain long enough that the minted id would cross the
// bound is refused before anything is written, while a domain that fits is
// minted and read back. Without this, a long account domain reproduced B5 from
// the other direction (the server mints what it cannot read).
func TestBuildLongFromDomainProvesMintingBound(t *testing.T) {
	t.Parallel()

	mint := func(domain string) (string, error) {
		m := baseMessage()
		m.From = compose.Address{Addr: "ann@" + domain}
		m.MessageID = ""

		built, err := compose.Build(m, baseOptions())
		if err != nil {
			return "", err
		}

		return built.MessageID, nil
	}

	t.Run("at the bound", func(t *testing.T) {
		t.Parallel()

		domain := strings.Repeat("d", compose.MaxMintingDomainLen-4) + ".tst"

		id, err := mint(domain)
		if err != nil {
			t.Fatalf("Build(domain at the bound) = %v, want it minted", err)
		}

		if len(id) > compose.MaxMessageIDLen {
			t.Fatalf("minted id is %d octets, want <= %d", len(id), compose.MaxMessageIDLen)
		}
	})

	t.Run("over the bound", func(t *testing.T) {
		t.Parallel()

		domain := strings.Repeat("d", compose.MaxMintingDomainLen-4+1) + ".tst"

		if _, err := mint(domain); !errors.Is(err, compose.ErrUnmintableID) {
			t.Fatalf("Build(domain over the bound) = %v, want ErrUnmintableID", err)
		}
	})
}
