package render

import (
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// bodyPresentationAttrs are the presentational attributes a <body> may carry
// that apply to the whole page. They are hoisted onto a wrapping <div> so the
// fragment keeps the look (a fragment cannot contain a nested <body>). Only
// these four are carried; a body's event handlers or arbitrary attributes are
// never copied.
func isBodyPresentationAttr(key string) bool {
	switch key {
	case "background", "bgcolor", "text", "link":
		return true
	default:
		return false
	}
}

// extractStyles parses the HTML source and removes every <style> block and
// every style= attribute, returning the source with them gone, the sanitized
// CSS to reinsert as one <style> element, and the count of hidden resource
// references the CSS pass declined.
//
// This runs before bluemonday because bluemonday deletes <style> and its text
// outright. The CSS is sanitized here and reinserted after the allowlist pass,
// so the retained CSS carries no "<" and cannot close the element early.
//
// The source is parsed as a full document so a head-side <style> is captured
// and a <body background=…> look is preserved: the body's presentational
// attributes are hoisted onto a wrapping <div>, since a fragment cannot carry a
// nested <body>. Body content only is emitted, so html/head wrappers never
// reach the output.
func extractStyles(source string, resolve urlResolver) (string, string, int) {
	doc, err := html.Parse(strings.NewReader(source))
	if err != nil {
		// Unparseable: hand the source through; bluemonday tokenizes it safely
		// and no CSS survives, which is the safe direction.
		return source, "", 0
	}

	var (
		css    strings.Builder
		hidden int
	)

	ctx := newCSSContext(resolve)

	// Custom properties are message-wide: collect every ----name declaration
	// from the <style> blocks and style= attributes first, so a var() in one
	// place can substitute a value declared in another (review B4).
	collectVars(doc, ctx)

	// Sanitize CSS everywhere: head-side <style> blocks and style= attributes on
	// any element, not just body content.
	stripStyles(doc, &css, &hidden, ctx)

	body := findElement(doc, atom.Body)
	if body == nil {
		return "", css.String(), hidden
	}

	// Hoist the body's presentational attributes onto a wrapper div, but only
	// when it has any: an unconditional wrapper would add a div to every
	// message. Body content only is emitted, so html/head wrappers never reach
	// the output.
	var out string

	if attrs := hoistedBodyAttrs(body); len(attrs) > 0 {
		out, err = renderNode(wrapBodyContent(body, attrs))
	} else {
		out, err = renderChildren(body)
	}

	if err != nil {
		return source, css.String(), hidden
	}

	return out, css.String(), hidden
}

// wrapBodyContent moves a body's children under a new div carrying attrs and
// returns that div, so a body-level background/colour survives as the fragment's
// wrapper.
func wrapBodyContent(body *html.Node, attrs []html.Attribute) *html.Node {
	wrapper := &html.Node{
		Type:     html.ElementNode,
		Data:     "div",
		DataAtom: atom.Div,
		Attr:     attrs,
	}

	for c := body.FirstChild; c != nil; {
		next := c.NextSibling
		body.RemoveChild(c)
		wrapper.AppendChild(c)
		c = next
	}

	return wrapper
}

// hoistedBodyAttrs returns the body's presentational attributes as div
// attributes, sanitizing each background value through the same resource
// resolver as an image (so a body background is proxied or hidden like any
// other resource reference).
func hoistedBodyAttrs(body *html.Node) []html.Attribute {
	var attrs []html.Attribute

	for _, a := range body.Attr {
		if a.Namespace != "" || !isBodyPresentationAttr(a.Key) {
			continue
		}
		// background is handled by the rewrite pass as a resource reference;
		// the other three are plain colours.
		attrs = append(attrs, html.Attribute{Key: a.Key, Val: a.Val})
	}

	return attrs
}

// collectVars records every custom property declared in a <style> block or a
// style= attribute anywhere in the document, so a var() reference can be
// substituted wherever it appears.
func collectVars(root *html.Node, ctx *cssContext) {
	var visit func(n *html.Node)

	visit = func(n *html.Node) {
		for c := n.FirstChild; c != nil; c = c.NextSibling {
			if c.Type == html.ElementNode && c.DataAtom == atom.Style {
				ctx.collect(textContent(c), false)
			}

			if c.Type == html.ElementNode {
				for _, a := range c.Attr {
					if a.Key == "style" && a.Namespace == "" {
						ctx.collect(a.Val, true)
					}
				}
			}

			visit(c)
		}
	}

	visit(root)
}

// stripStyles walks the tree removing <style> elements and style= attributes,
// accumulating sanitized CSS.
func stripStyles(root *html.Node, css *strings.Builder, hidden *int, ctx *cssContext) {
	var visit func(n *html.Node)

	visit = func(n *html.Node) {
		var next *html.Node

		for c := n.FirstChild; c != nil; c = next {
			next = c.NextSibling

			if c.Type == html.ElementNode && c.DataAtom == atom.Style {
				// Collect the raw text, sanitize it, drop the element.
				text := textContent(c)
				res := sanitizeStylesheet(text, ctx)
				*hidden += res.hidden
				if res.css != "" {
					css.WriteString(res.css)
				}
				n.RemoveChild(c)
				continue
			}

			if c.Type == html.ElementNode {
				stripStyleAttr(c, hidden, ctx)
			}

			visit(c)
		}
	}

	visit(root)
}

// stripStyleAttr sanitizes and removes the style= attribute on one element.
func stripStyleAttr(n *html.Node, hidden *int, ctx *cssContext) {
	kept := n.Attr[:0]

	for _, a := range n.Attr {
		if a.Key == "style" && a.Namespace == "" {
			css, h, ok := sanitizeInlineStyle(a.Val, ctx)
			*hidden += h
			if ok {
				kept = append(kept, html.Attribute{Key: "style", Val: strings.TrimSpace(css)})
			}
			continue
		}
		kept = append(kept, a)
	}

	n.Attr = kept
}

// findElement returns the first element with the given atom, depth-first.
func findElement(n *html.Node, a atom.Atom) *html.Node {
	if n.Type == html.ElementNode && n.DataAtom == a {
		return n
	}

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if found := findElement(c, a); found != nil {
			return found
		}
	}

	return nil
}

// renderNode renders a single node (with its children) to a string.
func renderNode(n *html.Node) (string, error) {
	var b strings.Builder

	if err := html.Render(&b, n); err != nil {
		return "", err
	}

	return b.String(), nil
}

// textContent concatenates the text children of a node (a <style> element has
// only text).
func textContent(n *html.Node) string {
	var b strings.Builder

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}

	return b.String()
}
