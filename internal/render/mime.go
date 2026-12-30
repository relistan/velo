package render

import (
	"errors"
	"io"
	"mime"
	"strings"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/mail"
)

// maxBodyBytes caps the raw message Render accepts (SPEC §9.4 / 016 fetch).
const maxBodyBytes = 2 << 20 // 2 MiB

// chosenPart is the body part picked from the message.
type chosenPart struct {
	html   bool   // true for a text/html body
	flowed bool   // text/plain with format=flowed (RFC 3676)
	body   []byte // decoded bytes (go-message already converted the charset)
}

// pickPart parses the message and chooses the body: the text/html alternative
// when present, otherwise text/plain. It walks multipart bodies depth-first and
// honours nested multipart/alternative, so a mixed(alternative(plain,html),
// attachments) message yields the html alternative.
//
// An attachment part (Content-Disposition: attachment) is never chosen. A
// message with no text part at all returns ok=false; the caller renders an
// empty body rather than erroring, so an attachment-only message still opens.
func pickPart(raw []byte) (chosenPart, bool, error) {
	if len(raw) > maxBodyBytes {
		return chosenPart{}, false, ErrTooLarge{}
	}

	mr, err := mail.CreateReader(strings.NewReader(string(raw)))
	if err != nil {
		// An unknown charset/encoding is not fatal: the reader is still
		// usable and the body bytes are decoded later. Any other error means
		// the message is not MIME we can parse.
		if mr == nil || !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
			return chosenPart{}, false, ErrUnparseable{cause: err}
		}
	}
	defer func() { _ = mr.Close() }()

	var plain, html *chosenPart

	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}
		if part == nil {
			// A malformed body that cannot yield a further part ends the
			// walk; a text part read so far still counts.
			break
		}

		if perr != nil && !message.IsUnknownCharset(perr) && !message.IsUnknownEncoding(perr) {
			return chosenPart{}, false, ErrUnparseable{cause: perr}
		}

		body, rerr := io.ReadAll(part.Body)
		if rerr != nil && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			return chosenPart{}, false, ErrUnparseable{cause: rerr}
		}

		if isAttachment(part) {
			continue
		}

		ct, params, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		ct = strings.ToLower(ct)
		if ct == "" {
			ct = "text/plain" // RFC 2045 §5.2
		}
		flowed := strings.EqualFold(params["format"], "flowed")

		switch ct {
		case "text/html":
			if html == nil {
				html = &chosenPart{html: true, body: body}
			}
		case "text/plain":
			if plain == nil {
				plain = &chosenPart{flowed: flowed, body: body}
			}
		}
	}

	switch {
	case html != nil:
		return *html, true, nil
	case plain != nil:
		return *plain, true, nil
	default:
		return chosenPart{}, false, nil
	}
}

// isAttachment reports whether the part is an explicit attachment.
func isAttachment(part *mail.Part) bool {
	disp, _, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))
	return strings.EqualFold(disp, "attachment")
}

// readAllString reads an io.Reader to a string.
func readAllString(r io.Reader) (string, error) {
	b, err := io.ReadAll(r)
	if err != nil {
		return "", err
	}

	return string(b), nil
}
