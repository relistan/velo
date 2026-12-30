package render

import (
	"bytes"
	"encoding/base64"
	"io"
	"strings"
	"unicode"
	"unicode/utf8"

	"github.com/emersion/go-message"
	"github.com/emersion/go-message/charset"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// This file turns mail into readable plain text: list snippets, and the body
// text search indexes. Output has no markup, style or script, with whitespace collapsed.
// Mail is hostile (P3), so input, output, nesting and part count are bounded and
// every pass is linear.

const (
	// SnippetLength is the length of a message snippet, in characters.
	SnippetLength = 200
	// SearchTextLength bounds the body text indexed for one message.
	SearchTextLength = 128 << 10
)

const (
	// maxTextInput bounds the encoded or decoded bytes read from one part.
	maxTextInput = 1 << 20
	maxTextDepth = 10
	maxTextParts = 100
)

// TextPart says how one text/plain or text/html MIME part is encoded.
type TextPart struct {
	MediaType string
	Charset   string
	// Encoding is the Content-Transfer-Encoding.
	Encoding string
	// Flowed and DelSp are the RFC 3676 format=flowed and delsp=yes parameters.
	Flowed bool
	DelSp  bool
}

// PartText reads up to limit characters of text from a part's still-encoded
// bytes. truncated says data is only the start of the part, so a base64 group,
// quoted-printable escape, multibyte character, tag or entity cut at the end is
// dropped. An unknown transfer encoding yields "".
func PartText(data []byte, p TextPart, truncated bool, limit int) string {
	if len(data) > maxTextInput {
		data, truncated = data[:maxTextInput], true
	}

	decoded, ok := decodeTransfer(data, p.Encoding, truncated)
	if !ok {
		return ""
	}

	c := &textCollector{limit: limit}
	c.part(decodeCharset(decoded, p.Charset, truncated), p, truncated)

	return c.String()
}

// MessageText reads up to limit characters of body text from a raw RFC 5322
// message: the first alternative that has any text, and every other inline text
// part in order. Attachments and attached messages are not read.
func MessageText(raw []byte, limit int) string {
	return walkMessage(raw, &textWalk{out: textCollector{limit: limit}})
}

// SearchText reads up to limit characters of everything in a raw message that
// search matches as body text (SPEC §11.1). Unlike MessageText it reads every
// alternative, since the server matches a word in any of them, and descends into
// forwarded messages, whose text the reader sees. Attachments are not body
// text. Identical texts are kept once.
func SearchText(raw []byte, limit int) string {
	return walkMessage(raw, &textWalk{out: textCollector{limit: limit}, seen: map[string]bool{}})
}

func walkMessage(raw []byte, w *textWalk) string {
	entity, err := message.Read(bytes.NewReader(raw))
	if entity == nil || (err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err)) {
		return ""
	}

	w.walk(entity, message.IsUnknownEncoding(err), 0)

	return w.out.String()
}

type textWalk struct {
	out   textCollector
	parts int
	// seen holds the texts already kept; it is nil unless reading for search.
	seen map[string]bool
}

func (w *textWalk) walk(e *message.Entity, unknownEncoding bool, depth int) {
	w.parts++
	if depth > maxTextDepth || w.parts > maxTextParts || w.out.full() {
		return
	}

	mediaType, params, _ := e.Header.ContentType()
	mediaType = strings.ToLower(mediaType)
	disposition, dispositionParams, _ := e.Header.ContentDisposition()

	// Before the attachment test: a message forwarded as an attachment has one.
	if w.seen != nil && mediaType == "message/rfc822" && !unknownEncoding {
		inner, err := message.Read(e.Body)
		if inner != nil && (err == nil || message.IsUnknownCharset(err) || message.IsUnknownEncoding(err)) {
			w.walk(inner, message.IsUnknownEncoding(err), depth+1)
		}

		return
	}

	if strings.EqualFold(disposition, "attachment") || dispositionParams["filename"] != "" || params["name"] != "" {
		return
	}

	if mr := e.MultipartReader(); mr != nil {
		for w.parts <= maxTextParts && !w.out.full() {
			part, err := mr.NextPart()
			if part == nil || (err != nil && !message.IsUnknownCharset(err) && !message.IsUnknownEncoding(err)) {
				return
			}

			before := w.out.n
			w.walk(part, message.IsUnknownEncoding(err), depth+1)

			if w.seen == nil && mediaType == "multipart/alternative" && w.out.n > before {
				return
			}
		}

		return
	}

	if mediaType == "" {
		mediaType = "text/plain" // RFC 2045 §5.2
	}

	if unknownEncoding || (mediaType != "text/plain" && mediaType != "text/html") {
		return
	}

	// A broken encoding still yields what decoded before it.
	body, _ := io.ReadAll(io.LimitReader(e.Body, maxTextInput))

	w.add(decodeText(body), TextPart{
		MediaType: mediaType,
		Flowed:    strings.EqualFold(params["format"], "flowed"),
		DelSp:     strings.EqualFold(params["delsp"], "yes"),
	}, len(body) == maxTextInput)
}

// add appends one part's text, or drops it when search already has the same.
func (w *textWalk) add(text string, p TextPart, truncated bool) {
	if w.seen == nil {
		w.out.brk()
		w.out.part(text, p, truncated)

		return
	}

	c := textCollector{limit: w.out.limit - w.out.n}
	c.part(text, p, truncated)

	if s := c.String(); s != "" && !w.seen[s] {
		w.seen[s] = true

		w.out.brk()
		w.out.write(s)
	}
}

// decodeTransfer reverses a Content-Transfer-Encoding, tolerating damage.
func decodeTransfer(data []byte, encoding string, truncated bool) ([]byte, bool) {
	switch strings.ToLower(strings.TrimSpace(encoding)) {
	case "", "7bit", "8bit", "binary":
		return data, true
	case "base64":
		return decodeBase64Prefix(data), true
	case "quoted-printable":
		return decodeQuotedPrintable(data, truncated), true
	default:
		return nil, false
	}
}

// decodeBase64Prefix decodes as far as the data goes: it skips bytes outside the
// alphabet, stops at padding and drops a lone trailing character.
func decodeBase64Prefix(data []byte) []byte {
	clean := make([]byte, 0, len(data))

	for _, b := range data {
		if b == '=' {
			break
		}

		if b == '+' || b == '/' || (b >= '0' && b <= '9') || (b >= 'A' && b <= 'Z') || (b >= 'a' && b <= 'z') {
			clean = append(clean, b)
		}
	}

	if len(clean)%4 == 1 {
		clean = clean[:len(clean)-1]
	}

	out := make([]byte, base64.RawStdEncoding.DecodedLen(len(clean)))
	n, _ := base64.RawStdEncoding.Decode(out, clean)

	return out[:n]
}

// decodeQuotedPrintable decodes leniently: an "=" that starts neither a hex pair
// nor a soft line break is kept as it is.
func decodeQuotedPrintable(data []byte, truncated bool) []byte {
	out := make([]byte, 0, len(data))

	for i := 0; i < len(data); i++ {
		if data[i] != '=' {
			out = append(out, data[i])

			continue
		}

		if i+2 < len(data) {
			hi, ok1 := unhex(data[i+1])
			lo, ok2 := unhex(data[i+2])

			if ok1 && ok2 {
				out = append(out, hi<<4|lo)
				i += 2

				continue
			}
		}

		end := i + 1
		for end < len(data) && (data[end] == ' ' || data[end] == '\t' || data[end] == '\r') {
			end++
		}

		switch {
		case end < len(data) && data[end] == '\n':
			i = end
		case truncated && len(data)-i < 3:
			return out
		default:
			out = append(out, '=')
		}
	}

	return out
}

func unhex(b byte) (byte, bool) {
	switch {
	case b >= '0' && b <= '9':
		return b - '0', true
	case b >= 'A' && b <= 'F':
		return b - 'A' + 10, true
	case b >= 'a' && b <= 'f':
		return b - 'a' + 10, true
	default:
		return 0, false
	}
}

// decodeCharset turns bytes in the declared charset into UTF-8, sniffing when
// the charset is missing or wrong.
func decodeCharset(data []byte, name string, truncated bool) string {
	switch name = strings.ToLower(strings.TrimSpace(name)); name {
	case "", "utf-8", "utf8", "us-ascii":
	default:
		if r, err := charset.Reader(name, bytes.NewReader(data)); err == nil {
			// A sequence cut at the end errors or decodes to U+FFFD.
			out, _ := io.ReadAll(r)

			if truncated {
				return strings.TrimRight(string(out), string(utf8.RuneError))
			}

			return string(out)
		}
	}

	if truncated {
		data = trimPartialRune(data)
	}

	return decodeText(data)
}

// trimPartialRune drops a UTF-8 sequence cut off at the end.
func trimPartialRune(data []byte) []byte {
	for i := len(data) - 1; i >= 0 && i >= len(data)-utf8.UTFMax; i-- {
		if utf8.RuneStart(data[i]) {
			if !utf8.FullRune(data[i:]) {
				return data[:i]
			}

			break
		}
	}

	return data
}

// textCollector gathers collapsed text up to limit characters.
type textCollector struct {
	b     strings.Builder
	n     int
	limit int
	space bool
	// joiner is a zero-width (non-)joiner waiting to see what follows it.
	joiner rune
}

func (c *textCollector) full() bool { return c.n >= c.limit }

// brk separates what follows from what came before.
func (c *textCollector) brk() {
	c.space = c.n > 0
	c.joiner = 0
}

func (c *textCollector) String() string { return c.b.String() }

func (c *textCollector) write(s string) {
	for _, r := range s {
		if c.full() {
			return
		}

		switch {
		case unicode.IsSpace(r) || unicode.IsControl(r):
			c.brk()
		case isInvisible(r):
		case r == '\u200c' || r == '\u200d':
			// Meaningful inside a word or emoji; padding when next to a space.
			if !c.space && c.n > 0 {
				c.joiner = r
			}
		default:
			if c.space {
				c.emit(' ')
				c.space = false
			} else if c.joiner != 0 {
				c.emit(c.joiner)
			}

			c.joiner = 0

			if !c.full() {
				c.emit(r)
			}
		}
	}
}

func (c *textCollector) emit(r rune) {
	c.b.WriteRune(r)
	c.n++
}

// isInvisible reports characters that draw nothing and that senders pad preview
// text with, or that would reorder the line they are shown in.
func isInvisible(r rune) bool {
	switch r {
	case '\u00ad', '\u034f', '\u061c', '\u115f', '\u1160', '\u17b4', '\u17b5', '\u180e',
		'\u200b', '\u200e', '\u200f', '\u3164', '\ufeff', '\uffa0':
		return true
	}

	return (r >= '\u202a' && r <= '\u202e') || (r >= '\u2060' && r <= '\u206f')
}

// part adds one decoded part's text.
func (c *textCollector) part(text string, p TextPart, truncated bool) {
	if strings.EqualFold(p.MediaType, "text/html") {
		c.html(text, truncated)

		return
	}

	if p.Flowed && p.DelSp {
		text = joinDelSp(text)
	}

	c.write(text)
}

// joinDelSp removes the soft line breaks of format=flowed; delsp=yes, where the
// trailing space is not part of the text.
func joinDelSp(text string) string {
	var b strings.Builder

	for _, line := range splitLines(text) {
		if strings.HasSuffix(line, " ") && !isSignatureSeparator(line) {
			b.WriteString(line[:len(line)-1])

			continue
		}

		b.WriteString(line)
		b.WriteByte('\n')
	}

	return b.String()
}

// html adds the visible text of an HTML document. It tokenizes rather than
// parses, so the cost stays linear and a truncated document needs no repair.
func (c *textCollector) html(source string, truncated bool) {
	if truncated {
		source = trimPartialMarkup(source)
	}

	z := html.NewTokenizer(strings.NewReader(source))

	var (
		skipping atom.Atom
		depth    int
	)

	for !c.full() {
		switch tt := z.Next(); tt {
		case html.ErrorToken:
			return
		case html.TextToken:
			if depth == 0 {
				c.write(string(z.Text()))
			}
		case html.StartTagToken, html.SelfClosingTagToken:
			name, _ := z.TagName()
			tag := atom.Lookup(name)

			switch {
			case depth > 0:
				if tag == skipping && tt == html.StartTagToken {
					depth++
				}
			// A self-closed <style/> still opens a raw text element.
			case isRawHidden(tag), tt == html.StartTagToken && isHidden(tag):
				skipping, depth = tag, 1
			case isBlock(tag):
				c.brk()
			}
		case html.EndTagToken:
			name, _ := z.TagName()
			tag := atom.Lookup(name)

			switch {
			case depth > 0:
				if tag == skipping {
					depth--
				}
			case isBlock(tag):
				c.brk()
			}
		case html.CommentToken, html.DoctypeToken:
		}
	}
}

// trimPartialMarkup drops a tag or character reference cut off at the end.
func trimPartialMarkup(s string) string {
	if i := strings.LastIndexByte(s, '<'); i >= 0 && !strings.Contains(s[i:], ">") {
		s = s[:i]
	}

	if i := strings.LastIndexByte(s, '&'); i >= 0 && len(s)-i <= 32 && !strings.ContainsAny(s[i:], "; \t\r\n<>") {
		s = s[:i]
	}

	return s
}

// isRawHidden reports elements whose content the tokenizer reads as raw text and
// that a reader never sees.
func isRawHidden(a atom.Atom) bool {
	switch a {
	case atom.Script, atom.Style, atom.Title, atom.Iframe, atom.Noembed, atom.Noframes,
		atom.Noscript, atom.Xmp, atom.Plaintext:
		return true
	default:
		return false
	}
}

func isHidden(a atom.Atom) bool {
	switch a {
	case atom.Template, atom.Svg, atom.Math, atom.Select, atom.Object:
		return true
	default:
		return false
	}
}

// isBlock reports elements that separate words where they start and end.
func isBlock(a atom.Atom) bool {
	switch a {
	case atom.Address, atom.Article, atom.Aside, atom.Blockquote, atom.Body, atom.Br, atom.Caption,
		atom.Center, atom.Dd, atom.Div, atom.Dl, atom.Dt, atom.Figure, atom.Footer, atom.Form,
		atom.H1, atom.H2, atom.H3, atom.H4, atom.H5, atom.H6, atom.Header, atom.Hr, atom.Img,
		atom.Li, atom.Main, atom.Nav, atom.Ol, atom.P, atom.Pre, atom.Section, atom.Table,
		atom.Tbody, atom.Td, atom.Tfoot, atom.Th, atom.Thead, atom.Tr, atom.Ul:
		return true
	default:
		return false
	}
}
