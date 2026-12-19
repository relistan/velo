package render

import (
	"net/url"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// quoteMarkerClass is the stable class 018 collapses. It is the only place the
// marker spelling lives, and a golden pins it.
const quoteMarkerClass = "velo-quote"

// rewriteResult is the outcome of the post-sanitize rewrite pass.
type rewriteResult struct {
	html     string
	hidden   int
	hasQuote bool
}

// resourceAttrs are the URL-bearing attributes treated as resource
// references: they go through the resolver or are removed, and count toward
// hidden images. a[href] is deliberately not here — it is navigation, kept as
// a real URL.
//
// background is checked on any element because bluemonday allows it on
// table/td/th/tr, and the rewrite must not trust that the sanitizer ran first
// for the value.
func isResourceAttr(el, key string) bool {
	if el == "img" && key == "src" {
		return true
	}

	return key == "background"
}

// rewrite parses the sanitized HTML, resolves every resource reference, adds
// target/rel to navigation links, and wraps quoted history in the velo-quote
// marker. It never emits an unsanitized attribute: any URL-valued attribute
// whose value carries an outside scheme (or is protocol-relative) is dropped
// as belt-and-braces even if the allowlist should have removed it already.
func rewrite(fragment string, resolve urlResolver) (rewriteResult, error) {
	ctx := &html.Node{Type: html.ElementNode, Data: "body", DataAtom: atom.Body}
	nodes, err := html.ParseFragment(strings.NewReader(fragment), ctx)
	if err != nil {
		return rewriteResult{}, errInvariant{what: "rewrite parse: " + err.Error()}
	}

	res := rewriteResult{}
	hidden := 0

	root := &html.Node{Type: html.ElementNode, Data: "div", DataAtom: atom.Div}
	for _, n := range nodes {
		root.AppendChild(n)
	}

	walk(root, func(n *html.Node) {
		if n.Type != html.ElementNode {
			return
		}

		cleanAttrs(n, &hidden, resolve)

		if n.DataAtom == atom.A && hasHref(n) {
			addTargetRel(n)
		}
	})

	markQuotes(root, &res.hasQuote)

	res.html, err = renderChildren(root)
	if err != nil {
		return rewriteResult{}, errInvariant{what: "rewrite render: " + err.Error()}
	}
	res.hidden = hidden

	return res, nil
}

// cleanAttrs rewrites or removes the resource/navigation attributes on one
// element.
func cleanAttrs(n *html.Node, hidden *int, resolve urlResolver) {
	kept := n.Attr[:0]

	for _, a := range n.Attr {
		switch {
		case a.Namespace != "":
			// Any namespaced attribute (xlink:href, xml:lang, …) is dropped:
			// an outside scheme could hide in it and the allowlist never keeps
			// one.
			continue
		case isResourceAttr(n.Data, a.Key):
			url, isHidden, keep := resolve(a.Val)
			if isHidden {
				*hidden++
			}
			if !keep || url == "" {
				continue
			}
			a.Val = url
			kept = append(kept, a)
		case a.Key == "href" && n.DataAtom == atom.A:
			if !safeNavigationURL(a.Val) {
				continue
			}
			kept = append(kept, a)
		case isOtherURLAttr(n.Data, a.Key):
			// Belt-and-braces: a URL-valued attribute the allowlist should
			// never have kept. Drop it unless it is a safe relative-free URL
			// this pass does not know how to handle.
			if !safeNavigationURL(a.Val) {
				continue
			}
			kept = append(kept, a)
		default:
			kept = append(kept, a)
		}
	}

	n.Attr = kept
}

// isOtherURLAttr reports whether key on element el is a URL-valued attribute
// that is not a resource reference (img[src]/background are handled above) and
// not a[href]. These should not survive the allowlist; the rewrite drops them
// when their value is unsafe.
func isOtherURLAttr(el, key string) bool {
	switch key {
	case "src", "srcset", "poster", "longdesc", "dynsrc", "lowsrc", "ping",
		"formaction", "action", "cite", "data", "codebase", "movie", "manifest",
		"profile", "usemap", "xlink:href", "attributionsrc":
		return true
	case "background":
		return false // handled as a resource reference
	default:
		return false
	}
}

// safeNavigationURL validates a navigation URL against the allowed schemes
// (http, https, mailto, cid) and rejects protocol-relative and relative URLs,
// which inside the frame would resolve against Velo's own origin.
func safeNavigationURL(raw string) bool {
	raw = strings.TrimSpace(raw)
	if raw == "" {
		return false
	}

	// Protocol-relative "//host" resolves against our origin; reject it.
	if strings.HasPrefix(raw, "//") {
		return false
	}

	u, err := url.Parse(raw)
	if err != nil {
		return false
	}

	switch strings.ToLower(u.Scheme) {
	case "http", "https", "mailto", "cid":
		return true
	default:
		return false
	}
}

// hasHref reports whether an anchor carries an href.
func hasHref(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key == "href" && a.Namespace == "" {
			return true
		}
	}

	return false
}

// addTargetRel gives a link target="_blank" and rel="noopener noreferrer"
// (SPEC §13.2), replacing any sender-supplied target/rel.
func addTargetRel(n *html.Node) {
	kept := n.Attr[:0]
	for _, a := range n.Attr {
		if a.Namespace == "" && (a.Key == "target" || a.Key == "rel") {
			continue
		}
		kept = append(kept, a)
	}

	kept = append(kept, html.Attribute{Key: "target", Val: "_blank"})
	kept = append(kept, html.Attribute{Key: "rel", Val: "noopener noreferrer"})
	n.Attr = kept
}

// quoteSelector decides whether an element marks quoted history: a blockquote
// of any depth, or a div/blockquote carrying a quote class (which the allowlist
// preserved) or blockquote[type=cite].
func isQuoteRoot(n *html.Node) bool {
	if n.Type != html.ElementNode {
		return false
	}

	switch n.Data {
	case "blockquote":
		return true
	case "div":
		return hasQuoteClass(n)
	default:
		return false
	}
}

// hasQuoteClass reports whether the element carries one of the quote classes.
func hasQuoteClass(n *html.Node) bool {
	for _, a := range n.Attr {
		if a.Key != "class" || a.Namespace != "" {
			continue
		}
		for _, token := range strings.Fields(a.Val) {
			for _, q := range quoteClasses() {
				if token == q {
					return true
				}
			}
		}
	}

	return false
}

// markQuotes wraps each top-level quoted-history element in a div carrying the
// velo-quote class, so 018 has one stable marker to collapse. Nested quote
// roots (a blockquote inside a gmail_quote div) are covered by their outer
// wrapper and are not double-wrapped.
func markQuotes(root *html.Node, hasQuote *bool) {
	var walkQuote func(n *html.Node)

	walkQuote = func(n *html.Node) {
		var next *html.Node

		for c := n.FirstChild; c != nil; c = next {
			next = c.NextSibling

			if isQuoteRoot(c) {
				wrapQuote(c)
				*hasQuote = true
				continue
			}

			walkQuote(c)
		}
	}

	walkQuote(root)
}

// wrapQuote replaces node with a div.velo-quote containing it, in place.
func wrapQuote(n *html.Node) {
	marker := &html.Node{
		Type:     html.ElementNode,
		Data:     "div",
		DataAtom: atom.Div,
		Attr:     []html.Attribute{{Key: "class", Val: quoteMarkerClass}},
	}

	if n.Parent != nil {
		n.Parent.InsertBefore(marker, n)
		n.Parent.RemoveChild(n)
	}

	marker.AppendChild(n)
}

// walk visits every node under root depth-first.
func walk(n *html.Node, fn func(*html.Node)) {
	fn(n)

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		walk(c, fn)
	}
}

// renderChildren renders the children of root (excluding the synthetic div) as
// a fragment string.
func renderChildren(root *html.Node) (string, error) {
	var b strings.Builder

	for c := root.FirstChild; c != nil; c = c.NextSibling {
		if err := html.Render(&b, c); err != nil {
			return "", err
		}
	}

	return b.String(), nil
}
