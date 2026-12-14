package render

import (
	"regexp"

	"github.com/microcosm-cc/bluemonday"
)

// quoteClasses returns the class names a mail client uses to mark quoted
// history (SPEC §13.2). The allowlist preserves a class on div/blockquote only
// when it carries one of these; the post-sanitize quote pass then turns it into
// the velo-quote marker. It is a function, not a package-level table, to keep
// the package free of mutable globals (gochecknoglobals).
func quoteClasses() []string {
	return []string{
		"gmail_quote",
		"gmail_quote_container",
		"gmail_extra",
		"yahoo_quoted",
		"zmail_extra",
		"moz-cite-prefix",
		"protonmail_quote",
		"outlook_quote",
	}
}

// quoteClassAttr matches a class attribute whose tokens include a quote class.
// It is built from quoteClasses and is immutable.
func quoteClassRegexp() *regexp.Regexp {
	// ^(?:.*\s)?(?:name1|name2|…)(?:\s.*)?$ — anchored so a class token must
	// match exactly, with optional surrounding other tokens.
	pattern := `^(?:.*\s)?(?:`

	for i, c := range quoteClasses() {
		if i > 0 {
			pattern += "|"
		}
		pattern += regexp.QuoteMeta(c)
	}

	pattern += `)(?:\s.*)?$`

	return regexp.MustCompile(pattern)
}

// mailPolicy builds the explicit bluemonday allowlist (SPEC §13.2). It is not
// UGCPolicy: the element and attribute sets are chosen for real mail and kept
// closed, so an attribute that is not listed (srcset, poster, ping, data,
// xlink:href, the media elements themselves, …) cannot appear in the output.
//
// The style attribute is a plain passthrough: it was already sanitized by the
// CSS pass, and registering bluemonday style policies would drop the very
// properties (background:url()) the pass rewrites.
func mailPolicy() *bluemonday.Policy {
	p := bluemonday.NewPolicy()

	// Structural and formatting elements used by real mail. No script, style,
	// frame/iframe, object/embed, form and its controls, base, meta, link, SVG
	// or MathML: those are simply absent, so they are dropped.
	p.AllowElements(
		"a", "abbr", "acronym", "address", "b", "bdi", "bdo", "big", "blockquote",
		"br", "caption", "center", "cite", "code", "col", "colgroup", "dd", "del",
		"dfn", "div", "dl", "dt", "em", "font", "h1", "h2", "h3", "h4", "h5",
		"h6", "hr", "i", "img", "ins", "kbd", "li", "mark", "nobr", "ol", "p",
		"pre", "q", "s", "samp", "small", "span", "strike", "strong", "sub",
		"sup", "table", "tbody", "td", "tfoot", "th", "thead", "tr", "tt", "u",
		"ul", "var", "wbr",
	)

	// Every allowed element may appear without attributes.
	p.AllowNoAttrs().OnElements(
		"a", "abbr", "acronym", "address", "b", "bdi", "bdo", "big", "blockquote",
		"br", "caption", "center", "cite", "code", "col", "colgroup", "dd", "del",
		"dfn", "div", "dl", "dt", "em", "font", "h1", "h2", "h3", "h4", "h5",
		"h6", "hr", "i", "img", "ins", "kbd", "li", "mark", "nobr", "ol", "p",
		"pre", "q", "s", "samp", "small", "span", "strike", "strong", "sub",
		"sup", "table", "tbody", "td", "tfoot", "th", "thead", "tr", "tt", "u",
		"ul", "var", "wbr",
	)

	// style is a plain passthrough (already sanitized in the CSS pass); title,
	// dir and lang are harmless metadata.
	p.AllowAttrs("style", "title", "dir", "lang").Globally()

	// Tables and their layout attributes.
	p.AllowAttrs("align", "valign", "width", "height", "bgcolor", "background",
		"border", "cellpadding", "cellspacing", "summary", "frame", "rules").
		OnElements("table")
	p.AllowAttrs("align", "valign", "width", "height", "bgcolor", "background", "border").
		OnElements("thead", "tbody", "tfoot")
	p.AllowAttrs("align", "valign", "width", "height", "bgcolor", "background").
		OnElements("tr")
	p.AllowAttrs("align", "valign", "width", "height", "bgcolor", "background",
		"colspan", "rowspan", "nowrap", "scope", "abbr").
		OnElements("td", "th")
	p.AllowAttrs("span", "width", "align", "valign").OnElements("col", "colgroup")

	// Images: only src and safe descriptors. srcset/poster/longdesc/etc. are
	// deliberately absent (P7 trade-off, plan §2.3).
	p.AllowAttrs("src", "alt", "title", "width", "height", "border", "hspace",
		"vspace", "align", "valign").
		OnElements("img")

	// A body's page-level presentational attributes are hoisted onto a wrapping
	// div (a fragment cannot carry a <body>), so div accepts them too; background
	// is resolved like any other resource reference in the rewrite pass.
	p.AllowAttrs("background", "bgcolor", "text", "link").OnElements("div")

	// Links: only href and title. target/rel are added after sanitization.
	p.AllowAttrs("href", "title", "name").OnElements("a")

	// Font and presentational attributes.
	p.AllowAttrs("color", "face", "size").OnElements("font")
	p.AllowAttrs("align").OnElements("p", "div", "h1", "h2", "h3", "h4", "h5",
		"h6", "td", "th", "tr", "caption", "center")
	p.AllowAttrs("type", "start", "value").OnElements("ol", "ul", "li")
	p.AllowAttrs("width").OnElements("hr")
	p.AllowAttrs("cite").OnElements("blockquote", "q", "del", "ins")

	// Quote detection signals survive the allowlist: a class only when it is a
	// quote class, and blockquote[type=cite]. Nothing else about class/type
	// survives.
	p.AllowAttrs("class").Matching(quoteClassRegexp()).OnElements("div", "blockquote")
	p.AllowAttrs("type").Matching(regexp.MustCompile(`(?i)^cite$`)).OnElements("blockquote")

	// Only these schemes are acceptable (SPEC §13.2). bluemonday validates
	// a[href] and img[src] against them; the rewrite pass re-checks every other
	// URL-valued attribute it handles.
	p.AllowURLSchemes("http", "https", "mailto", "cid")
	p.RequireParseableURLs(true)
	p.AllowRelativeURLs(false)
	p.AllowUnsafe(false)

	return p
}
