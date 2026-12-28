package compose

import (
	"bytes"
	"encoding/base64"
	"encoding/json"
	"net/mail"
	"strings"

	"github.com/emersion/go-message"
	gomail "github.com/emersion/go-message/mail"
)

// Build writes one RFC 5322 message from m and opts. On a validation error it
// returns a zero Built; on ErrTooLarge it returns a populated Built so the
// caller can report the numbers (plan §3).
func Build(m Message, opts Options) (Built, error) {
	if err := validate(m, opts); err != nil {
		return Built{}, err
	}

	// Resolve bodies and attachments before writing, and refuse an unresolved
	// part ref rather than dialing.
	plain, htmlBody := resolveBodies(m.Body)

	attachments, err := resolveAttachments(m.Attachments, opts.OmitAttachments)
	if err != nil {
		return Built{}, err
	}

	raw, messageID, err := writeMessage(m, opts, plain, htmlBody, attachments)
	if err != nil {
		return Built{}, err
	}

	attachmentBytes := int64(0)
	for _, a := range attachments {
		attachmentBytes += int64(len(a.Data))
	}

	built := Built{
		Raw:             raw,
		MessageID:       messageID,
		Size:            int64(len(raw)),
		AttachmentBytes: attachmentBytes,
	}

	if err := checkSize(built, opts); err != nil {
		return built, err
	}

	return built, nil
}

// validate enforces the required inputs, in the plan's order.
func validate(m Message, opts Options) error {
	if m.From.Addr == "" {
		return ErrNoSender
	}

	// An unparseable From would produce a sender header no client can parse,
	// so it is refused rather than emitted (plan §3).
	if !validAddress(m.From) {
		return ErrBadSender
	}

	if opts.IDs == nil {
		return ErrNoIDs
	}

	if opts.Now.IsZero() {
		return ErrNoDate
	}

	// The id must survive Build → ParseDraft: the verified delete reads it back
	// off the server, and an id the Message-Id line cannot carry — too long, or
	// carrying a special the parser stops at — makes every later save a
	// duplicate (024 review B5, B6).
	if m.MessageID != "" {
		if !UsableMessageID(m.MessageID) {
			return ErrBadMessageID
		}
	} else if !CanMintMessageID(m.From) {
		return ErrUnmintableID
	}

	return nil
}

// validAddress reports whether a renders to a mailbox net/mail can parse back,
// which is exactly what a receiving client will do to the header.
func validAddress(a Address) bool {
	s := (&mail.Address{Name: a.Name, Address: a.Addr}).String()
	_, err := mail.ParseAddress(s)

	return err == nil
}

// resolveBodies picks the text/plain and text/html parts. Plain mode has no
// HTML part; otherwise the text is the caller's Body.Text or, when empty,
// HTMLToText of the editor HTML.
func resolveBodies(b Body) (plain, htmlBody string) {
	if b.Plain {
		return plainOf(b), ""
	}

	return plainOf(b), b.HTML
}

// plainOf returns the text/plain body: Body.Text when set, otherwise the plain
// editor's own text in plain mode, otherwise HTMLToText of Body.HTML.
func plainOf(b Body) string {
	if b.Text != "" {
		return b.Text
	}

	if b.Plain {
		if text, ok := plainModeText(b.HTML); ok {
			return text
		}
	}

	return HTMLToText(b.HTML)
}

// resolveAttachments returns the attachments to embed, dropping them entirely
// when OmitAttachments is set. An attachment with a Ref but no Data is
// unresolved and refused before any write.
func resolveAttachments(in []Attachment, omit bool) ([]Attachment, error) {
	if omit {
		return nil, nil
	}

	out := make([]Attachment, 0, len(in))

	for _, a := range in {
		if len(a.Data) == 0 && a.Ref != nil {
			return nil, ErrUnresolvedAttachment
		}

		if a.ContentType == "" {
			a.ContentType = "application/octet-stream"
		}

		out = append(out, a)
	}

	return out, nil
}

// checkSize enforces attachment_mb (on the attachment bytes) then the SMTP SIZE
// limit (on the whole message).
func checkSize(b Built, opts Options) error {
	if opts.AttachmentMaxBytes > 0 && b.AttachmentBytes > opts.AttachmentMaxBytes {
		return &ErrTooLarge{Scope: "attachment_mb", Limit: opts.AttachmentMaxBytes, Actual: b.AttachmentBytes}
	}

	if opts.SMTPMaxBytes > 0 && b.Size > opts.SMTPMaxBytes {
		return &ErrTooLarge{Scope: "smtp_size", Limit: opts.SMTPMaxBytes, Actual: b.Size}
	}

	return nil
}

// writeMessage assembles the MIME entity and returns its bytes and Message-ID.
func writeMessage(m Message, opts Options, plain, htmlBody string, attachments []Attachment) ([]byte, string, error) {
	domain := senderDomain(m.From)

	messageID := m.MessageID
	if messageID == "" {
		messageID = opts.IDs.MessageID(domain)
	}

	header := buildHeader(m, opts, messageID)

	var buf bytes.Buffer

	// The top-level content type drives the nesting: multipart/mixed with
	// attachments, multipart/alternative without, or a bare text/plain.
	switch {
	case len(attachments) > 0:
		mt := "multipart/mixed"
		if err := writeMultipart(&buf, header, mt, opts.IDs, func(w *message.Writer) error {
			return writeAlternativePart(w, opts.IDs, plain, htmlBody)
		}, attachments); err != nil {
			return nil, "", err
		}
	case htmlBody != "":
		mt := "multipart/alternative"
		if err := writeMultipart(&buf, header, mt, opts.IDs, func(w *message.Writer) error {
			return writeTextParts(w, plain, htmlBody)
		}, nil); err != nil {
			return nil, "", err
		}
	default:
		if err := writeSingleText(&buf, header, plain); err != nil {
			return nil, "", err
		}
	}

	return buf.Bytes(), messageID, nil
}

// buildHeader assembles the mail header. Bcc is emitted only when IncludeBcc is
// set; Date, Message-ID and MIME-Version are set here (CreateWriter adds
// MIME-Version once if absent). The top-level Content-Type is set by the
// writer, which knows the nesting.
func buildHeader(m Message, opts Options, messageID string) gomail.Header {
	var h gomail.Header

	h.Set("From", formatAddress(m.From))

	if m.ReplyTo.Addr != "" && validAddress(m.ReplyTo) {
		h.Set("Reply-To", formatAddress(m.ReplyTo))
	}

	setAddressList(&h, "To", m.To)
	setAddressList(&h, "Cc", m.Cc)

	if opts.IncludeBcc {
		setAddressList(&h, "Bcc", m.Bcc)
	}

	h.SetSubject(m.Subject)
	h.SetDate(opts.Now)
	h.SetMessageID(messageID)

	if m.InReplyTo != "" {
		h.Set("In-Reply-To", "<"+m.InReplyTo+">")
	}

	if len(m.References) > 0 {
		h.SetMsgIDList("References", dedupeNewest(m.References, 20))
	}

	// A forward's origin rides the draft as a Velo header so a reopened draft
	// keeps it (024's parse-back) and the send can flag $Forwarded on the
	// original (SPEC §12.4, plan-review note 1).
	if opts.IncludeForwardedFrom && m.ForwardedFrom != "" {
		h.Set(headerForwardedFrom, m.ForwardedFrom)
	}

	// An autosave that omitted attachments records the uploads it will embed on
	// the next full save, so reopening the draft keeps the badge and the pending
	// attachments instead of silently dropping them (037 B3/B4).
	if opts.IncludeForwardedFrom && opts.OmitAttachments {
		for _, a := range m.Attachments {
			if a.UploadID == "" {
				continue
			}

			h.Add(headerPendingAttachment, encodePendingAttachment(PendingAttachment{
				UploadID: a.UploadID, Filename: a.Filename, ContentType: a.ContentType,
			}))
		}
	}

	return h
}

// encodePendingAttachment renders a pending attachment as a header-safe token.
func encodePendingAttachment(p PendingAttachment) string {
	raw, err := json.Marshal(struct {
		UploadID string `json:"uploadId"`
		Name     string `json:"name"`
		Type     string `json:"type"`
	}{UploadID: p.UploadID, Name: p.Filename, Type: p.ContentType})
	if err != nil {
		return ""
	}

	return base64.RawURLEncoding.EncodeToString(raw)
}

// decodePendingAttachment parses a header value written by
// encodePendingAttachment, returning false for a malformed value.
func decodePendingAttachment(value string) (PendingAttachment, bool) {
	var raw struct {
		UploadID string `json:"uploadId"`
		Name     string `json:"name"`
		Type     string `json:"type"`
	}

	decoded, err := base64.RawURLEncoding.DecodeString(strings.TrimSpace(value))
	if err != nil {
		return PendingAttachment{}, false
	}

	if err := json.Unmarshal(decoded, &raw); err != nil || raw.UploadID == "" {
		return PendingAttachment{}, false
	}

	return PendingAttachment{UploadID: raw.UploadID, Filename: raw.Name, ContentType: raw.Type}, true
}

// setAddressList sets a header only when the list is non-empty. Entries that do
// not parse as a mailbox are dropped, not fatal and not emitted: net/mail would
// otherwise render a corrupt mailbox and go-message would reject the whole
// list, silently losing every good recipient (plan §3).
func setAddressList(h *gomail.Header, key string, addrs []Address) {
	parsed := make([]*mail.Address, 0, len(addrs))
	for _, a := range addrs {
		if a.Addr == "" || !validAddress(a) {
			continue
		}

		parsed = append(parsed, &mail.Address{Name: a.Name, Address: a.Addr})
	}

	if len(parsed) > 0 {
		h.SetAddressList(key, parsed)
	}
}

// formatAddress renders one address with net/mail, which quotes "Last, First"
// and RFC 2047-encodes a non-ASCII display name.
func formatAddress(a Address) string {
	return (&mail.Address{Name: a.Name, Address: a.Addr}).String()
}

// senderDomain returns the domain of the From address for the Message-ID, or
// the reserved "localhost" when it has none.
func senderDomain(a Address) string {
	if i := strings.LastIndexByte(a.Addr, '@'); i >= 0 && i+1 < len(a.Addr) {
		return a.Addr[i+1:]
	}

	return "localhost"
}

// writeMultipart writes a multipart top-level entity with a preset boundary and
// calls body to fill it, then writes the attachments.
func writeMultipart(buf *bytes.Buffer, header gomail.Header, contentType string, ids IDSource, body func(*message.Writer) error, attachments []Attachment) error {
	boundary := ids.Boundary()
	header.SetContentType(contentType, map[string]string{"boundary": boundary})

	w, err := message.CreateWriter(buf, header.Header)
	if err != nil {
		return err
	}

	if err := body(w); err != nil {
		return err
	}

	for _, a := range attachments {
		if err := writeAttachmentPart(w, a); err != nil {
			return err
		}
	}

	return w.Close()
}

// writeAlternativePart writes a nested multipart/alternative inside a mixed
// message.
func writeAlternativePart(w *message.Writer, ids IDSource, plain, htmlBody string) error {
	h := message.Header{}
	h.SetContentType("multipart/alternative", map[string]string{"boundary": ids.Boundary()})

	part, err := w.CreatePart(h)
	if err != nil {
		return err
	}

	if err := writeTextParts(part, plain, htmlBody); err != nil {
		return err
	}

	return part.Close()
}

// writeTextParts writes the text/plain and, when non-empty, the text/html parts
// into a multipart writer.
func writeTextParts(w *message.Writer, plain, htmlBody string) error {
	if err := writeTextPart(w, "text/plain", plain); err != nil {
		return err
	}

	if htmlBody != "" {
		return writeTextPart(w, "text/html", htmlBody)
	}

	return nil
}

// writeTextPart writes one QP-encoded UTF-8 text part.
func writeTextPart(w *message.Writer, contentType, body string) error {
	h := message.Header{}
	h.SetContentType(contentType, map[string]string{"charset": "utf-8"})
	h.Set("Content-Transfer-Encoding", "quoted-printable")

	part, err := w.CreatePart(h)
	if err != nil {
		return err
	}

	if _, err := part.Write([]byte(body)); err != nil {
		return err
	}

	return part.Close()
}

// writeAttachmentPart writes one base64-encoded attachment part with its
// filename.
func writeAttachmentPart(w *message.Writer, a Attachment) error {
	var h gomail.AttachmentHeader

	ct := a.ContentType
	if ct == "" {
		ct = "application/octet-stream"
	}

	h.SetContentType(ct, nil)

	if a.Filename != "" {
		h.SetFilename(a.Filename)
	}

	h.Set("Content-Transfer-Encoding", "base64")

	part, err := w.CreatePart(h.Header)
	if err != nil {
		return err
	}

	if _, err := part.Write(a.Data); err != nil {
		return err
	}

	return part.Close()
}

// writeSingleText writes a plain text/plain message (plain mode, no HTML, no
// attachments).
func writeSingleText(buf *bytes.Buffer, header gomail.Header, plain string) error {
	header.SetContentType("text/plain", map[string]string{"charset": "utf-8"})
	header.Set("Content-Transfer-Encoding", "quoted-printable")

	w, err := message.CreateWriter(buf, header.Header)
	if err != nil {
		return err
	}

	if _, err := w.Write([]byte(plain)); err != nil {
		return err
	}

	return w.Close()
}
