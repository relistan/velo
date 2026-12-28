package compose

import (
	"strings"
	"unicode"

	"github.com/k3a/html2text"
	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// HTMLToText renders editor or forwarded HTML as the text/plain alternative.
// It walks the parsed tree to recover block structure (paragraphs, lists,
// tables, quotes, pre, headings) and hands each run of inline markup to the
// pinned html2text converter, so anchors keep the SPEC §12.2 `text <url>` form.
// §5's table in the plan is the normative contract for it; see doc.go.
//
// It emits LF-only line endings, keeps every blank line a <br> drew, collapses
// other runs of blank lines to one, and never leaves a blank line at the start
// or the end.
func HTMLToText(src string) string {
	nodes, err := html.ParseFragment(strings.NewReader(src), bodyContext())
	if err != nil {
		return fallbackText(src)
	}

	markBreaks(nodes)

	e := &emitter{}
	e.renderNodes(nodes, 0)

	return e.render()
}

// breakMark stands in for a <br> so that html2text, which merges breaks, cannot
// lose one. It is a private-use rune, stripped from the source text first.
const breakMark = "\uE000"

// markBreaks replaces every <br> with breakMark and removes that rune from the
// source text.
func markBreaks(nodes []*html.Node) {
	for _, n := range nodes {
		switch {
		case n.Type == html.TextNode:
			n.Data = strings.ReplaceAll(n.Data, breakMark, "")
		case n.Type == html.ElementNode && n.Data == "br":
			*n = html.Node{
				Type: html.TextNode, Data: breakMark,
				Parent: n.Parent, PrevSibling: n.PrevSibling, NextSibling: n.NextSibling,
			}
		default:
			markBreaks(children(n))
		}
	}
}

// plainModeText returns the text of a plain-mode body: the plain editor's lines
// verbatim, followed by the layout of a reply or forward block that arrived
// after they were typed. It reports false when nothing typed can be read back.
func plainModeText(src string) (string, bool) {
	if text, ok := carriageText(src); ok {
		return text, true
	}

	at := strings.Index(src, `<div class="gmail_`)
	if at <= 0 {
		return "", false
	}

	// A reply's quote opens with its own spacer line, which is not typed text.
	above := src[:at]
	if strings.HasPrefix(src[at:], `<div class="gmail_quote"`) {
		above = strings.TrimSuffix(above, "<div><br></div>")
	}

	head, ok := carriageText(above)

	typed := strings.TrimSuffix(head, "\n")
	if !ok || strings.Trim(typed, "\n") == "" {
		return "", false
	}

	quote := HTMLToText(src[at:])
	if quote == "" {
		return typed + "\n", true
	}

	return typed + "\n\n" + quote, true
}

// carriageText returns what was typed into the plain editor, ending in a
// newline, when src is a shape it reads back (carriage in
// web/src/compose/plain.ts): bare <div> lines, or one bare <p>, holding only
// escaped text and <br>. Any other markup is refused, so the caller lays it out
// with HTMLToText.
func carriageText(src string) (string, bool) {
	tag := "div"
	if strings.HasPrefix(src, "<p>") {
		tag = "p"
	}

	var lines []string

	for rest := src; rest != ""; {
		block, opened := strings.CutPrefix(rest, "<"+tag+">")
		inner, after, closed := strings.Cut(block, "</"+tag+">")

		if !opened || !closed || (tag == "p" && after != "") || strings.ContainsAny(inner, "\r\n") ||
			strings.Contains(strings.ReplaceAll(inner, "<br>", ""), "<") {
			return "", false
		}

		// A <br> that ends a block draws no line. Breaks go before unescaping,
		// so a typed "<br>" (escaped here) stays literal.
		lines = append(lines, strings.ReplaceAll(strings.TrimSuffix(inner, "<br>"), "<br>", "\n"))
		rest = after
	}

	text := html.UnescapeString(strings.Join(lines, "\n"))
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")
	text = strings.Map(dropControl, text)

	if text == "" {
		return "", src != ""
	}

	return text + "\n", true
}

// dropControl removes the control characters an entity can smuggle in, keeping
// the newlines and tabs a person types.
func dropControl(r rune) rune {
	if r != '\n' && r != '\t' && unicode.IsControl(r) {
		return -1
	}

	return r
}

// bodyContext is the fragment parse context (a body element), built fresh so
// the package keeps no mutable globals.
func bodyContext() *html.Node {
	return &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
}

// fallbackText is the text pass for HTML too deeply nested for the tree parser
// (x/net/html refuses an open stack past 512 nodes). It runs html2text over the
// raw string with the same options; it keeps `text <url>` links and LF but, as
// html2text does, drops quote prefixes, list markers and block boundaries.
func fallbackText(src string) string {
	out := html2text.HTML2TextWithOptions(src, textOptions()...)
	if out == "" {
		return ""
	}

	return strings.TrimRight(out, "\n") + "\n"
}

// textOptions are the html2text options used for every inline run: LF line
// endings, and link inner text with the target in angle brackets.
func textOptions() []html2text.Option {
	return []html2text.Option{
		html2text.WithUnixLineBreaks(),
		html2text.WithLinksInnerText(),
	}
}

// outLine is one rendered line: its text and the quote depth it sits at. A
// blank line (empty text) at depth d renders as the bare quote markers, e.g.
// ">" at depth 1.
type outLine struct {
	text  string
	depth int
	// hard marks a blank line a <br> drew, which is never collapsed.
	hard bool
}

// emitter accumulates lines across the whole tree, so a quote region starting
// deep inside a wrapper can still see the unquoted text before it.
type emitter struct {
	lines []outLine
}

// quoteMaxDepth caps the quote markers a line may carry; deeper nesting stops
// adding markers at ten levels.
const quoteMaxDepth = 10

// blockTags is the block set from 015's allowlist (internal/render/policy.go):
// these end the current inline run and lay out their own lines.
func isBlockTag(tag string) bool {
	switch tag {
	case "div", "p", "h1", "h2", "h3", "h4", "h5", "h6",
		"ul", "ol", "li", "table", "tbody", "thead", "tfoot", "tr", "td", "th",
		"caption", "blockquote", "pre", "hr", "center", "dl", "dd", "dt":
		return true
	}

	return false
}

// isSkipTag reports elements whose text never reaches the output.
func isSkipTag(tag string) bool {
	switch tag {
	case "script", "style", "title", "noscript", "template":
		return true
	}

	return false
}

// isQuoteClass reports whether an element carries one of 015's eight quote
// classes (internal/render/policy.go). Such an element is a quote root and a
// region for separator purposes.
func isQuoteClass(n *html.Node) bool {
	for _, attr := range n.Attr {
		if attr.Key != "class" {
			continue
		}

		for _, tok := range strings.Fields(attr.Val) {
			if isQuoteClassName(tok) {
				return true
			}
		}
	}

	return false
}

func isQuoteClassName(class string) bool {
	switch class {
	case "gmail_quote", "gmail_quote_container", "gmail_extra", "yahoo_quoted",
		"zmail_extra", "moz-cite-prefix", "protonmail_quote", "outlook_quote":
		return true
	}

	return false
}

// hasQuoteDescendant reports whether an element contains a blockquote or a
// quote-class element. A quote root adds a level only when it has none, so the
// attribution wrapper around a blockquote does not double-count.
func hasQuoteDescendant(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			if c.Data == "blockquote" || isQuoteClass(c) {
				return true
			}

			if hasQuoteDescendant(c) {
				return true
			}
		}
	}

	return false
}

// hasBlockDescendant reports whether an inline element contains a block, in
// which case it is treated transparently so the block can break the line.
func hasBlockDescendant(n *html.Node) bool {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.ElementNode {
			if isBlockTag(c.Data) {
				return true
			}

			if hasBlockDescendant(c) {
				return true
			}
		}
	}

	return false
}

// isRegion reports a node that starts a quote region: a blockquote or a
// quote-class element.
func isRegion(n *html.Node) bool {
	return n.Data == "blockquote" || isQuoteClass(n)
}

// renderNodes walks a sibling list, buffering consecutive inline nodes and
// flushing them through html2text at each block boundary.
func (e *emitter) renderNodes(nodes []*html.Node, depth int) {
	var buf strings.Builder

	flush := func() {
		if buf.Len() == 0 {
			return
		}

		raw := html2text.HTML2TextWithOptions(buf.String(), textOptions()...)
		buf.Reset()

		e.appendRun(raw, depth)
	}

	for _, n := range nodes {
		switch n.Type {
		case html.TextNode:
			buf.WriteString(html.EscapeString(n.Data))
		case html.ElementNode:
			if isSkipTag(n.Data) {
				continue
			}

			if isBlockTag(n.Data) {
				flush()
				e.renderBlock(n, depth)

				continue
			}

			// Inline element.
			if hasBlockDescendant(n) {
				flush()
				e.renderNodes(children(n), depth)

				continue
			}

			_ = html.Render(&buf, n)
		}
	}

	flush()
}

// appendRun splits one inline run at its breaks. A break ends the line before
// it, or draws a blank line when there is none; a run's last break adds nothing.
func (e *emitter) appendRun(raw string, depth int) {
	segments := strings.Split(raw, breakMark)

	for i, segment := range segments {
		lines := cleanInline(segment)
		if len(lines) == 0 && i+1 < len(segments) {
			e.lines = append(e.lines, outLine{depth: depth, hard: true})
		}

		for _, ln := range lines {
			e.lines = append(e.lines, outLine{text: ln, depth: depth})
		}
	}
}

// renderBlock lays out one block element, handling the quote regions and the
// special block types (paragraphs, lists, tables, pre, hr).
func (e *emitter) renderBlock(n *html.Node, depth int) {
	if isRegion(n) {
		e.spaceQuoteRegion()
	}

	switch n.Data {
	case "p", "h1", "h2", "h3", "h4", "h5", "h6":
		e.renderNodes(children(n), depth)
		e.lines = append(e.lines, outLine{text: "", depth: depth})
	case "pre":
		e.renderPre(n, depth)
	case "hr":
		e.lines = append(e.lines, outLine{text: "---", depth: depth})
	case "ul":
		e.renderList(n, depth, false)
	case "ol":
		e.renderList(n, depth, true)
	case "table":
		e.renderTable(n, depth)
	case "blockquote":
		e.renderRegion(n, min(depth+1, quoteMaxDepth))
	case "div":
		if isQuoteClass(n) {
			nd := depth
			if !hasQuoteDescendant(n) {
				nd = min(depth+1, quoteMaxDepth)
			}

			e.renderRegion(n, nd)

			return
		}

		e.renderNodes(children(n), depth)
	default:
		// div, center, dl, dt, dd, tbody, thead, tfoot, tr, td, th, caption and
		// anything else are transparent containers here; the table path handles
		// cells and rows specially.
		e.renderNodes(children(n), depth)
	}
}

// spaceQuoteRegion inserts one blank line before a quote region that follows
// unquoted text (depth 0). A region after an existing blank, or after quoted
// text, adds none.
func (e *emitter) spaceQuoteRegion() {
	if len(e.lines) == 0 {
		return
	}

	last := e.lines[len(e.lines)-1]
	if last.text != "" && last.depth == 0 {
		e.lines = append(e.lines, outLine{text: "", depth: 0})
	}
}

// renderRegion renders a quote region's children at the given quote depth and
// trims the blank lines at either edge, so a region starts and ends with text.
func (e *emitter) renderRegion(n *html.Node, quoteDepth int) {
	start := len(e.lines)
	e.renderNodes(children(n), quoteDepth)
	e.trimBlankRange(start)
}

// renderPre emits a preformatted block verbatim: its text is preserved line for
// line, including leading spaces.
func (e *emitter) renderPre(n *html.Node, depth int) {
	text := strings.ReplaceAll(gatherText(n), breakMark, "\n")
	text = strings.ReplaceAll(text, "\r\n", "\n")
	text = strings.ReplaceAll(text, "\r", "\n")

	lines := strings.Split(text, "\n")
	for len(lines) > 0 && lines[len(lines)-1] == "" {
		lines = lines[:len(lines)-1]
	}

	for _, ln := range lines {
		e.lines = append(e.lines, outLine{text: ln, depth: depth})
	}
}

// renderList lays out ul/ol items with markers and two-space continuation
// indent. Nested lists render as continuation lines and inherit the indent.
func (e *emitter) renderList(n *html.Node, depth int, ordered bool) {
	num := 0

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || c.Data != "li" {
			continue
		}

		num++
		marker := "- "
		if ordered {
			marker = itoa(num) + ". "
		}

		start := len(e.lines)
		e.renderNodes(children(c), depth)
		items := append([]outLine(nil), e.lines[start:]...)
		e.lines = e.lines[:start]

		for len(items) > 0 && items[len(items)-1].text == "" {
			items = items[:len(items)-1]
		}

		for i, ln := range items {
			if i == 0 {
				ln.text = marker + ln.text
			} else {
				ln.text = "  " + ln.text
			}

			e.lines = append(e.lines, ln)
		}
	}
}

// renderTable lays out a table: captions keep their own lines, and each row is
// flattened onto one line with its cells joined by spaces (so a block in a cell
// does not break the row).
func (e *emitter) renderTable(n *html.Node, depth int) {
	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode {
			continue
		}

		switch c.Data {
		case "caption":
			e.renderNodes(children(c), depth)
		case "tr":
			e.appendRow(c, depth)
		case "thead", "tbody", "tfoot":
			for r := c.FirstChild; r != nil; r = r.NextSibling {
				if r.Type == html.ElementNode && r.Data == "tr" {
					e.appendRow(r, depth)
				}
			}
		}
	}
}

// appendRow renders one table row as a single flattened line.
func (e *emitter) appendRow(tr *html.Node, depth int) {
	var cells []string

	for c := tr.FirstChild; c != nil; c = c.NextSibling {
		if c.Type != html.ElementNode || (c.Data != "td" && c.Data != "th") {
			continue
		}

		start := len(e.lines)
		e.renderNodes(children(c), depth)
		cellLines := append([]outLine(nil), e.lines[start:]...)
		e.lines = e.lines[:start]

		var parts []string
		for _, ln := range cellLines {
			parts = append(parts, ln.text)
		}

		cells = append(cells, strings.Join(parts, " "))
	}

	row := strings.Join(strings.Fields(strings.Join(cells, " ")), " ")
	e.lines = append(e.lines, outLine{text: row, depth: depth})
}

// trimBlankRange drops blank lines at the start and end of e.lines[start:].
func (e *emitter) trimBlankRange(start int) {
	for len(e.lines) > start && e.lines[len(e.lines)-1].text == "" {
		e.lines = e.lines[:len(e.lines)-1]
	}

	for len(e.lines) > start && e.lines[start].text == "" {
		e.lines = append(e.lines[:start], e.lines[start+1:]...)
	}
}

// render normalises the collected lines (collapsing same-depth blank runs and
// trimming edge blanks) and joins them with the quote markers applied.
func (e *emitter) render() string {
	lines := e.lines
	out := make([]outLine, 0, len(lines))

	for _, ln := range lines {
		if ln.text == "" {
			if len(out) == 0 {
				continue
			}

			if prev := &out[len(out)-1]; prev.text == "" && prev.depth == ln.depth {
				// A paragraph's own gap absorbs the first drawn blank line.
				if !ln.hard || !prev.hard {
					prev.hard = prev.hard || ln.hard

					continue
				}
			}
		}

		out = append(out, ln)
	}

	for len(out) > 0 && out[len(out)-1].text == "" {
		out = out[:len(out)-1]
	}

	if len(out) == 0 {
		return ""
	}

	var b strings.Builder

	for _, ln := range out {
		b.WriteString(quotePrefix(ln.depth, ln.text == ""))
		b.WriteString(ln.text)
		b.WriteString("\n")
	}

	return b.String()
}

// quotePrefix returns the `> ` markers for a line at depth. A blank quote line
// (blank true) carries the bare markers with no trailing space, e.g. ">".
func quotePrefix(depth int, blank bool) string {
	if depth <= 0 {
		return ""
	}

	markers := strings.Repeat("> ", depth)
	if blank {
		return strings.TrimRight(markers, " ")
	}

	return markers
}

// cleanInline splits one html2text result into lines, trims each, and collapses
// runs of blank lines while dropping the blanks at either edge. Whitespace is
// folded with strings.Fields, which also turns NBSP into a space.
func cleanInline(raw string) []string {
	raw = strings.ReplaceAll(raw, "\r\n", "\n")
	parts := strings.Split(raw, "\n")

	out := make([]string, 0, len(parts))

	for _, p := range parts {
		t := strings.Join(strings.Fields(p), " ")
		if t == "" {
			if len(out) == 0 || out[len(out)-1] == "" {
				continue
			}

			out = append(out, "")

			continue
		}

		out = append(out, t)
	}

	for len(out) > 0 && out[len(out)-1] == "" {
		out = out[:len(out)-1]
	}

	return out
}

// children returns n's child nodes as a slice.
func children(n *html.Node) []*html.Node {
	var out []*html.Node

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		out = append(out, c)
	}

	return out
}

// gatherText concatenates the text nodes under n, preserving their order. It
// prunes the skip elements (script, style, title, noscript, template), whose
// text never reaches the output, so a `pre` block cannot leak them.
func gatherText(n *html.Node) string {
	var b strings.Builder

	var walk func(*html.Node)

	walk = func(node *html.Node) {
		if node.Type == html.TextNode {
			b.WriteString(node.Data)
		}

		for c := node.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && isSkipTag(c.Data) {
				continue
			}

			walk(c)
		}
	}

	walk(n)

	return b.String()
}

// itoa is strconv.Itoa without the import in this hot path.
func itoa(n int) string {
	if n == 0 {
		return "0"
	}

	var digits [20]byte

	i := len(digits)
	for n > 0 {
		i--
		digits[i] = byte('0' + n%10)
		n /= 10
	}

	return string(digits[i:])
}
