package worker

import (
	"errors"
	"io"
	"mime"
	"strings"

	"github.com/emersion/go-message"
	gomail "github.com/emersion/go-message/mail"
	"github.com/k3a/html2text"
)

// This file turns a fetched hit's raw message into the searchable text and
// snippet the cache stores (029, SPEC §9.2 bodies.text, §11.2). It uses the same
// MIME reader render's part choice uses, so the indexed text is the body a reader
// would see (plus every other readable text part, so no term is dropped), and it
// stays independent of render's HTML pipeline: search never needs a sanitized
// document.

// maxNestedMessageDepth bounds how many message/rfc822 levels the extractor
// descends. A message/rfc822 part carries a whole forwarded message, and its
// text is what IMAP TEXT matched, so it must be indexed; the bound only stops a
// pathological forward chain from recursing without limit (029 review B10).
const maxNestedMessageDepth = 4

// searchText is a hit's extracted text.
//
// Text is everything the local query must be able to match: the union of every
// readable text part, not just the one a reader sees first. A
// multipart/alternative whose plain part holds the term and whose HTML part is
// unrelated prose is the standard transactional shape, and choosing only the
// HTML alternative would hide the match for good once the hit is stamped
// searched (029 review B10).
//
// Preview is the part a reader would see — the HTML alternative converted to
// text when it carries any, else the plain part — so the list snippet does not
// change with the union.
type searchText struct {
	Text       string
	Preview    string
	Extraction textExtraction
}

// searchableText extracts a hit's searchable text from its raw RFC 5322 message.
//
// It indexes every readable text part the message carries (plain parts, HTML
// parts converted to text, and the text of embedded message/rfc822 forwards),
// while deriving the snippet's source from the part a reader would see (029
// review B10). The rules that keep the extraction honest:
//
//   - A part with no `Content-Type` header is `text/plain`, which is RFC 2045's
//     default and what `go-message` itself reports; treating the absent header as
//     an unknown type dropped the part, so an ordinary old message with the match
//     in its body was never searchable (B8).
//   - The union, not a winner: an alternative's HTML part that renders to
//     unrelated prose, or a forward whose text only exists inside its
//     message/rfc822 part, still contributes its text to the index, so the term
//     IMAP matched survives extraction (B10). Only the snippet uses the preferred
//     part.
//   - An attachment part (Content-Disposition: attachment) contributes no body
//     text, because it is not the message's body. A message/rfc822 part is the
//     exception: it is itself mail text that IMAP TEXT matches, so a forward sent
//     as an attachment is descended rather than dropped.
//
// It also reports *why* a hit yielded no text, because the caller must tell
// "searched, nothing to index" from "could not read it" (B8): an attachment-only
// message is genuinely text-less and is marked checked, while a message whose
// text part exists but whose transfer encoding / charset the reader could not
// decode must stay unsearched so a later pass retries it — stamping it checked
// would hide a message the local query cannot see for good.
func searchableText(raw []byte) searchText {
	if len(raw) == 0 {
		return searchText{}
	}

	e := extractParts(raw, 0)

	// Deduplicate identical pieces: a plain part and an HTML alternative often
	// render to the same text, and indexing it twice would only inflate the FTS
	// row (029 review B10).
	seen := make(map[string]struct{}, len(e.pieces))
	pieces := make([]string, 0, len(e.pieces))

	for _, p := range e.pieces {
		if _, dup := seen[p]; dup {
			continue
		}

		seen[p] = struct{}{}
		pieces = append(pieces, p)
	}

	text := strings.Join(pieces, "\n")

	out := searchText{Text: text, Preview: e.preview()}

	switch {
	case text != "":
		out.Extraction = textFound
	case e.unreadable:
		// A text part existed but could not be decoded: retry on a later pass.
		out.Extraction = textUnreadable
	default:
		// A text part was read and carried nothing to index (an empty template),
		// or there was no text part at all (an attachment-only message): genuinely
		// nothing, so the caller may mark it checked.
		out.Extraction = textAbsent
	}

	return out
}

// extractedParts is one message's readable text: every non-empty piece in
// document order (the index), the first HTML alternative converted to text and
// the first plain part (the snippet's fallback chain), an embedded message's own
// preview, and whether any part could not be decoded.
type extractedParts struct {
	pieces     []string
	html       string
	plain      string
	nested     string
	unreadable bool
}

// preview returns the text the list snippet comes from: the HTML alternative when
// it carries text, else the plain part, else the first embedded message's
// preview. It matches the pre-union rule, so snippets do not change (B10).
func (e extractedParts) preview() string {
	switch {
	case e.html != "":
		return e.html
	case e.plain != "":
		return collapseWhitespace(e.plain)
	default:
		return e.nested
	}
}

// extractParts walks one message's parts, collecting every readable text piece.
// depth bounds message/rfc822 descent (maxNestedMessageDepth).
func extractParts(raw []byte, depth int) extractedParts {
	var e extractedParts

	mr, err := gomail.CreateReader(strings.NewReader(string(raw)))
	// CreateReader returns a nil reader with the error for an unreadable or
	// unparseable transfer encoding at the top level (an unknown encoding at the
	// root yields a nil reader), so there is nothing to read: report unreadable
	// and let the caller decide (see ingestSearchHits).
	if mr == nil {
		e.unreadable = true

		return e
	}

	if err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err) {
		e.unreadable = true

		return e
	}

	defer func() { _ = mr.Close() }()

	for {
		part, perr := mr.NextPart()
		if perr == io.EOF {
			break
		}

		if part == nil {
			// A nil part carries the error that stopped the walk. An unknown
			// charset/encoding means a part's bytes could not be decoded, so its
			// text is unknown, not absent: the hit must stay retryable (B8).
			if message.IsUnknownCharset(perr) || message.IsUnknownEncoding(perr) {
				e.unreadable = true
			}

			break
		}

		if perr != nil && !message.IsUnknownCharset(perr) && !message.IsUnknownEncoding(perr) {
			break
		}

		if message.IsUnknownCharset(perr) || message.IsUnknownEncoding(perr) {
			e.unreadable = true
		}

		body, rerr := io.ReadAll(part.Body)

		// A part whose body cannot be read is not classified at all: reading on
		// past a partial read is not sound, so the walk ends but whatever text a
		// previous part yielded still counts (the same rule render's pickPart
		// follows). A read that failed leaves this part's text unknown, so the hit
		// stays retryable rather than being marked checked (B8).
		if rerr != nil && !errors.Is(rerr, io.ErrUnexpectedEOF) {
			e.unreadable = true

			break
		}

		// An embedded message is mail text, not an opaque attachment: its body is
		// what a reader sees inside a forward and what IMAP TEXT matched, so it is
		// descended rather than skipped even when it carries a disposition (a
		// "forward as attachment" is the same feature) (B10).
		if ct := partContentType(part); ct == "message/rfc822" {
			if depth >= maxNestedMessageDepth || len(body) == 0 {
				continue
			}

			nested := extractParts(body, depth+1)
			if nested.unreadable {
				e.unreadable = true
			}

			e.pieces = append(e.pieces, nested.pieces...)

			if e.nested == "" {
				e.nested = nested.preview()
			}

			continue
		}

		if isAttachmentPart(part) {
			continue
		}

		// RFC 2045: an absent Content-Type means text/plain. partContentType
		// applies the same default, so a part is never dropped merely because its
		// header is missing (B8).
		switch ct := partContentType(part); ct {
		case "text/html":
			converted := htmlToText(string(body))
			if converted != "" {
				e.pieces = append(e.pieces, converted)
			}

			if e.html == "" {
				e.html = converted
			}
		case "text/plain":
			plain := string(body)
			if t := collapseWhitespace(plain); t != "" {
				e.pieces = append(e.pieces, t)
			}

			if e.plain == "" {
				e.plain = plain
			}
		}
	}

	return e
}

// textExtraction classifies why searchableText returned no text, so a hit whose
// text part exists but could not be decoded is retried while a genuinely
// text-less hit is marked checked (029 review B8).
type textExtraction int

const (
	// textFound means the extractor produced the hit's text.
	textFound textExtraction = iota
	// textAbsent means the message carries no readable text part to index (an
	// attachment-only message, or a text part with no text).
	textAbsent
	// textUnreadable means a text part existed but could not be decoded, so its
	// text is unknown: the hit must stay retryable.
	textUnreadable
)

// htmlToText converts an HTML body to collapsed plain text, returning "" when
// the markup carries no text (an image-only template, an empty body).
func htmlToText(html string) string {
	if html == "" {
		return ""
	}

	return collapseWhitespace(html2text.HTML2TextWithOptions(html, html2text.WithUnixLineBreaks()))
}

// partContentType returns the part's lower-cased media type, defaulting an
// absent header to text/plain as RFC 2045 requires (029 review B8).
func partContentType(part *gomail.Part) string {
	ct, _, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
	if ct == "" {
		return "text/plain"
	}

	return strings.ToLower(ct)
}

// isAttachmentPart reports whether a MIME part is an explicit attachment, which
// contributes no searchable body text.
func isAttachmentPart(part *gomail.Part) bool {
	disp, _, _ := mime.ParseMediaType(part.Header.Get("Content-Disposition"))

	return strings.EqualFold(disp, "attachment")
}

// snippetOf derives a list snippet from a hit's text: the first non-empty run of
// text, cut to maxSnippetRunes.
func snippetOf(text string) string {
	text = strings.TrimSpace(text)
	if text == "" {
		return ""
	}

	runes := []rune(text)
	if len(runes) > maxSnippetRunes {
		runes = runes[:maxSnippetRunes]
	}

	return strings.TrimSpace(string(runes))
}

// collapseWhitespace trims and collapses runs of whitespace to one space, so a
// snippet is one clean line regardless of the source's formatting.
func collapseWhitespace(s string) string {
	return strings.Join(strings.Fields(s), " ")
}
