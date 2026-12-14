package render

import (
	"html"
	"regexp"
	"strings"

	"mvdan.cc/xurls/v2"
)

// linkRE returns the compiled URL matcher used when converting plain text to
// HTML. It is built on each call to keep the package free of mutable globals
// (gochecknoglobals); xurls caches its own compilation internally, so the cost
// is negligible.
//
// It uses the scheme-requiring Strict matcher, not Relaxed: Relaxed also matches
// bare domains and e-mail addresses ("example.com", "a@b") and emits an anchor
// whose href has no scheme, which the rewrite pass then strips — leaving a
// non-navigating empty anchor. Only links with a working href are emitted.
func linkRE() *regexp.Regexp {
	return xurls.Strict()
}

// plainToHTML converts a text/plain body to an HTML fragment: escape, honour
// format=flowed (space-stuffing, soft breaks and the "-- " signature
// separator), linkify bare URLs and keep line breaks (SPEC §13.1).
// Soft-broken lines are joined with a single space; hard breaks become <br>.
// The signature separator "-- " starts the signature block, which is kept but
// set off by a <br> as well.
func plainToHTML(text string, flowed bool) string {
	lines := splitLines(text)

	var b strings.Builder
	b.Grow(len(text) + len(text)/4)

	for i, line := range lines {
		if flowed {
			line, soft := unflowLine(line)
			b.WriteString(linkifyAndEscape(line))

			if i+1 == len(lines) {
				break
			}

			if soft {
				// A soft break continues the same paragraph.
				b.WriteString(" ")
			} else {
				// A hard break — including the "-- " signature separator —
				// starts a new visual line.
				b.WriteString("<br>\n")
			}
			continue
		}

		if i > 0 {
			b.WriteString("<br>\n")
		}
		b.WriteString(linkifyAndEscape(line))
	}

	return b.String()
}

// splitLines splits on \n, normalising the \r\n and lone \r the body may carry,
// and drops a single trailing empty line so the fragment does not end with a
// pointless break.
func splitLines(text string) []string {
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	lines := strings.Split(text, "\n")
	if n := len(lines); n > 0 && lines[n-1] == "" {
		lines = lines[:n-1]
	}

	return lines
}

// unflowLine applies RFC 3676 to one line and returns the line with its leading
// space-stuffing removed and whether the line is a soft break (it continues on
// the next line). The signature separator "-- " is a hard break even though it
// ends in a space.
func unflowLine(line string) (string, bool) {
	if isSignatureSeparator(line) {
		return line, false
	}

	soft := strings.HasSuffix(line, " ")
	if soft {
		line = strings.TrimSuffix(line, " ")
	}

	// A line beginning with a space is space-stuffed: drop the one stuffing
	// space, but only after the soft-break trailing space is considered.
	line = strings.TrimPrefix(line, " ")

	return line, soft
}

// isSignatureSeparator reports whether a flowed/plain line is the RFC 3676
// "-- " signature delimiter. A line of exactly "-- " is the delimiter; the
// space-stuffed form "--" is not (stuffing would make it " --").
func isSignatureSeparator(line string) bool {
	return line == "-- "
}

// linkifyAndEscape escapes one line and turns bare http(s) URLs into anchors.
// The URL is matched on the raw text and HTML-escaped into both the href and
// the link text, so the fragment stays safe.
func linkifyAndEscape(s string) string {
	var b strings.Builder
	b.Grow(len(s) + len(s)/4)

	last := 0

	for _, idx := range linkRE().FindAllStringIndex(s, -1) {
		b.WriteString(html.EscapeString(s[last:idx[0]]))

		raw := s[idx[0]:idx[1]]
		url, tail := trimURLTail(raw)

		esc := html.EscapeString(url)
		b.WriteString(`<a href="` + esc + `">` + esc + `</a>`)
		b.WriteString(html.EscapeString(tail))

		last = idx[1]
	}

	b.WriteString(html.EscapeString(s[last:]))

	return b.String()
}

// trimURLTail peels trailing sentence punctuation off a matched URL so the
// anchor href stays valid and the punctuation stays in the text. It only trims
// characters xurls is known to over-consume at a URL's end.
func trimURLTail(raw string) (string, string) {
	tail := ""

	for len(raw) > 0 {
		switch raw[len(raw)-1] {
		case '.', ',', ';', ':', '!', '?':
			tail = raw[len(raw)-1:] + tail
			raw = raw[:len(raw)-1]
		case ')':
			// Keep a balanced closing paren; drop an unbalanced one.
			if strings.Count(raw, ")") > strings.Count(raw, "(") {
				tail = ")" + tail
				raw = raw[:len(raw)-1]
			} else {
				return raw, tail
			}
		default:
			return raw, tail
		}
	}

	return raw, tail
}
