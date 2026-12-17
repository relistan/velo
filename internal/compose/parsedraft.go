package compose

import (
	"bytes"
	"errors"
	"io"
	"strconv"
	"strings"

	"github.com/emersion/go-message"
	gomail "github.com/emersion/go-message/mail"
)

// ErrMalformedDraft reports bytes that are not a parseable RFC 5322 message, so
// a draft cannot be read back into compose state (024, SPEC §12.1).
var ErrMalformedDraft = errors.New("compose: malformed draft")

// ParsedAttachment is one attachment part found in a stored draft. Part is its
// IMAP part path ("2", "1.2"), which the caller pairs with the cache row id to
// build a PartRef — ParseDraft is pure and cannot know that id (024 plan §3).
type ParsedAttachment struct {
	Part        string
	Filename    string
	ContentType string
	Size        int64
	// UploadID is the stable upload reference the worker materialized for a
	// reopened draft (037 B3/B4). Empty on a raw ParseDraft result, because the
	// parser is pure and cannot mint ids.
	UploadID string
	// Data is the attachment's decoded bytes. It lets the worker materialize a
	// stable upload reference so a reopened draft keeps the attachment across
	// autosaves that omit attachments under the size gate (037 B3/B4).
	Data []byte
}

// ParsedDraft is a stored draft parsed back into compose state (SPEC §12.1,
// "Opening an existing draft from Drafts parses it back into compose state").
// Message carries the recipients, subject, body, threading headers and the
// stable Message-ID; Attachments names the parts that already live on the
// server. Size is the draft's raw byte length.
type ParsedDraft struct {
	Message     Message
	Attachments []ParsedAttachment
	// PendingAttachments are uploads an autosave omitted under the size gate
	// (037 B3/B4). A reopened window carries them until its next full save.
	PendingAttachments []PendingAttachment
	Size               int64
}

// ParseDraft is the inverse of Build: it reads one stored draft message and
// returns the compose state it carries (024, SPEC §12.1). It is pure — no
// clock, no store, no I/O — so the round trip is unit-testable.
//
// A message whose body is a lone text/plain part parses back as plain mode
// (Body.Plain, Body.Text set). A multipart/alternative parses back with its
// editor HTML only: the text/plain half is the derived alternative (SPEC §12.2)
// and is deliberately not offered as Body.Text, so an edit to the HTML
// regenerates it rather than re-saving a stale copy (024 review B3). Every
// non-text, or attachment-disposition, leaf is reported as a ParsedAttachment
// with its IMAP part path.
func ParseDraft(raw []byte) (ParsedDraft, error) {
	// An empty or whitespace-only payload is not a draft, however permissively
	// the MIME reader treats it.
	if len(bytes.TrimSpace(raw)) == 0 {
		return ParsedDraft{}, ErrMalformedDraft
	}

	entity, err := message.Read(bytes.NewReader(raw))
	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		return ParsedDraft{}, ErrMalformedDraft
	}

	if entity == nil {
		return ParsedDraft{}, ErrMalformedDraft
	}

	h := gomail.Header{Header: entity.Header}

	out := ParsedDraft{Size: int64(len(raw))}

	out.Message.Subject, _ = h.Subject()
	out.Message.MessageID, _ = h.MessageID()
	out.Message.To = parsedAddresses(h, "To")
	out.Message.Cc = parsedAddresses(h, "Cc")
	out.Message.Bcc = parsedAddresses(h, "Bcc")
	out.Message.From = firstAddress(h, "From")
	out.Message.ReplyTo = firstAddress(h, "Reply-To")

	if ids, listErr := h.MsgIDList("In-Reply-To"); listErr == nil && len(ids) > 0 {
		out.Message.InReplyTo = ids[0]
	}

	// Recover a forward's origin from the draft-only header, so reopening a
	// forward keeps the $Forwarded-on-send link (SPEC §12.4).
	if fwd := strings.Trim(strings.TrimSpace(h.Get(headerForwardedFrom)), "<>"); fwd != "" {
		out.Message.ForwardedFrom = fwd
	}

	out.Message.References, _ = h.MsgIDList("References")

	for _, value := range h.Values(headerPendingAttachment) {
		if pending, ok := decodePendingAttachment(value); ok {
			out.PendingAttachments = append(out.PendingAttachments, pending)
		}
	}

	var plain, htmlBody string

	walkDraft(entity, nil, &out, &plain, &htmlBody)

	// SPEC §12.2: the text/plain part is generated from the editor's HTML, so an
	// HTML draft parses back with its HTML only and Body.Text empty. Handing the
	// stored (derived) text back would make Build reuse it verbatim, and an edit
	// to the HTML would then re-save a stale plain alternative (024 review B3).
	// Plain mode is the one case where text/plain *is* the body.
	if htmlBody == "" {
		// The editor and compose.Build use LF; MIME decodes text/plain with
		// CRLF, so normalize it back or a reopened plain draft re-saves different
		// bytes (037 B3').
		plain = strings.ReplaceAll(plain, "\r\n", "\n")
		plain = strings.ReplaceAll(plain, "\r", "\n")
		out.Message.Body = Body{Text: plain, Plain: true}
	} else {
		out.Message.Body = Body{HTML: htmlBody}
	}

	return out, nil
}

// parsedAddresses parses one header into compose addresses, dropping an entry
// that does not parse rather than failing the whole draft.
func parsedAddresses(h gomail.Header, key string) []Address {
	list, err := h.AddressList(key)
	if err != nil {
		return nil
	}

	out := make([]Address, 0, len(list))

	for _, a := range list {
		if a == nil || a.Address == "" {
			continue
		}

		out = append(out, Address{Name: a.Name, Addr: a.Address})
	}

	return out
}

// firstAddress returns the first parseable address in a header, or a zero
// Address.
func firstAddress(h gomail.Header, key string) Address {
	if list := parsedAddresses(h, key); len(list) > 0 {
		return list[0]
	}

	return Address{}
}

// walkDraft descends the MIME tree, recording the text halves and every
// attachment with its IMAP part path. A single-part message is part "1".
func walkDraft(e *message.Entity, path []int, out *ParsedDraft, plain, htmlBody *string) {
	if mr := e.MultipartReader(); mr != nil {
		for i := 1; ; i++ {
			part, err := mr.NextPart()
			if err == io.EOF {
				return
			}

			if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
				return
			}

			child := make([]int, 0, len(path)+1)
			child = append(child, path...)
			child = append(child, i)

			walkDraft(part, child, out, plain, htmlBody)
		}
	}

	if len(path) == 0 {
		path = []int{1}
	}

	mediaType, params, _ := e.Header.ContentType()
	disp, dispParams, _ := e.Header.ContentDisposition()

	filename := dispParams["filename"]
	if filename == "" {
		filename = params["name"]
	}

	isText := mediaType == "text/plain" || mediaType == "text/html"
	if isText && disp != "attachment" && filename == "" {
		body, err := io.ReadAll(e.Body)
		if err != nil {
			return
		}

		if mediaType == "text/plain" {
			if *plain == "" {
				*plain = string(body)
			}

			return
		}

		if *htmlBody == "" {
			*htmlBody = string(body)
		}

		return
	}

	body, err := io.ReadAll(e.Body)
	if err != nil {
		return
	}

	if mediaType == "" {
		mediaType = "application/octet-stream"
	}

	out.Attachments = append(out.Attachments, ParsedAttachment{
		Part:        partPath(path),
		Filename:    filename,
		ContentType: mediaType,
		Size:        int64(len(body)),
		Data:        body,
	})
}

// partPath renders an IMAP part path ("1.2").
func partPath(path []int) string {
	parts := make([]string, 0, len(path))
	for _, n := range path {
		parts = append(parts, strconv.Itoa(n))
	}

	return strings.Join(parts, ".")
}
