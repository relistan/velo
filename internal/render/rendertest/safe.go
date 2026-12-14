package rendertest

import (
	"fmt"
	"strings"

	"golang.org/x/net/html"
	"golang.org/x/net/html/atom"
)

// bannedElements are the tags a sanitized body must never contain (SPEC §13.2).
func bannedElements() map[string]bool {
	return map[string]bool{
		"script": true, "iframe": true, "frame": true, "frameset": true,
		"object": true, "embed": true, "applet": true, "form": true,
		"input": true, "button": true, "select": true, "textarea": true,
		"option": true, "base": true, "meta": true, "link": true,
		"svg": true, "math": true, "style": false, // <style> is allowed (sanitized CSS), see below
		"video": true, "audio": true, "source": true, "track": true,
	}
}

// resourceAttrs are attributes whose value loads a subresource. A remote
// http(s) URL in one of these is a leak unless it is the resolver's proxy URL.
func isResourceAttr(el, key string) bool {
	if key == "background" {
		return true
	}

	return el == "img" && key == "src"
}

// CheckSafe is the output oracle (plan §3): given a sanitized fragment it
// returns the violations of the "no dangerous construct survived" property.
// It scans tag names and attribute values, never removed-input counts, and
// deliberately excludes kept a[href] navigation links, which are real URLs by
// design. It also scans <style> element text, because a CSS url() is a
// resource-loading position even though it is not an attribute.
//
// remoteRefOK, when non-nil, marks an attribute value or CSS url() as an
// allowed reference (the resolver's rewritten URL). The corpus tests pass a
// predicate that recognises their resolver's output, so a proxy URL is not
// flagged while a raw sender URL is.
func CheckSafe(fragment string, remoteRefOK func(raw string) bool) []string {
	nodes, err := html.ParseFragment(strings.NewReader(fragment), nil)
	if err != nil {
		return []string{"parse error: " + err.Error()}
	}

	var bad []string

	var walk func(*html.Node)
	walk = func(n *html.Node) {
		if n.Type == html.ElementNode {
			checkElement(n, remoteRefOK, &bad)

			if n.DataAtom == atom.Style {
				checkStyleText(textOf(n), remoteRefOK, &bad)
			}
		}

		for c := n.FirstChild; c != nil; c = c.NextSibling {
			walk(c)
		}
	}

	for _, n := range nodes {
		walk(n)
	}

	return bad
}

// checkStyleText flags any URL in a CSS body that a browser would load but that
// is not recognised by remoteRefOK. It scans the resource-loading positions —
// every url(...) argument and every string inside a resource function
// (image-set/-webkit-image-set/cross-fade/src) — plus any quoted string that is
// URL-shaped (a custom-property value later fed to image-set(), review B1/B3),
// because a quoted string elsewhere (font-family, content) is not itself a load.
// Values are CSS-decoded and normalized like the URL parser, so a control-,
// whitespace- or backslash-obfuscated URL is caught (review B1/B2/B3). It also
// scans a style= attribute value, which is CSS text too.
func checkStyleText(cssText string, remoteRefOK func(string) bool, bad *[]string) {
	decls := cssCustomProps(cssText)

	for _, v := range cssResourceValues(cssText, decls) {
		if remoteRefOK != nil && remoteRefOK(v.val) {
			continue
		}

		if v.load && v.val != "" && !strings.HasPrefix(v.val, "#") {
			// Any value in a resource-loading position is a load (a proxy, which
			// would have matched remoteRefOK, aside); a bare relative filename
			// resolves against Velo's own origin.
			*bad = append(*bad, fmt.Sprintf("remote css url(%q)", v.val))

			continue
		}

		if isResourceLeak(v.val) {
			*bad = append(*bad, fmt.Sprintf("remote css url(%q)", v.val))
		}
	}
}

// cssCustomProps collects the custom-property declarations (--name: value) in a
// block of CSS text, so a var() reference in a resource position can be resolved
// to the value a browser would substitute (review B4). It is a shallow scan: it
// reads the value up to the terminating ";" or "}" outside quotes/parens. The
// value is decoded and normalized the way the browser resolves it.
func cssCustomProps(s string) map[string]string {
	decls := map[string]string{}

	for i := 0; i < len(s); i++ {
		if s[i] != '-' || i+1 >= len(s) || s[i+1] != '-' {
			continue
		}

		// A custom property name: -- then identifier characters.
		j := i + 2
		for j < len(s) && isIdentByte(s[j]) {
			j++
		}

		name := s[i:j]

		// Skip whitespace, require a colon.
		k := j
		for k < len(s) && (s[k] == ' ' || s[k] == '\t' || s[k] == '\n' || s[k] == '\r' || s[k] == '\f') {
			k++
		}

		if k >= len(s) || s[k] != ':' {
			i = j - 1

			continue
		}

		k++

		end := depthAwareValueEnd(s, k)
		decls[strings.ToLower(name)] = normalizeURLValue(cssDecode(trimQuotes(strings.TrimSpace(s[k:end]))))

		i = end
	}

	return decls
}

// depthAwareValueEnd returns the index of the first ";" or "}" (or the end of
// the string) at the top level, skipping quotes, comments and parentheses.
func depthAwareValueEnd(s string, i int) int {
	depth := 0

	for i < len(s) {
		switch c := s[i]; {
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			if j := strings.Index(s[i+2:], "*/"); j < 0 {
				return len(s)
			} else {
				i += 2 + j + 2
			}
		case c == '"' || c == '\'':
			i = skipString(s, i)
		case c == '(':
			depth++
			i++
		case c == ')':
			if depth > 0 {
				depth--
			}

			i++
		case (c == ';' || c == '}') && depth == 0:
			return i
		default:
			i++
		}
	}

	return len(s)
}

// matchingParen returns the index of the ')' that closes the '(' at index i, or
// len(s) when unbalanced.
func matchingParen(s string, i int) int {
	depth := 0

	for j := i; j < len(s); j++ {
		switch s[j] {
		case '(':
			depth++
		case ')':
			depth--
			if depth == 0 {
				return j
			}
		}
	}

	return len(s)
}

// resolveVarRef resolves a var(...) argument list against the collected custom
// properties, returning the value a browser would substitute. A var with a
// declared name uses the declaration; otherwise its fallback (the text after
// the first top-level comma); otherwise it is returned as the raw argument text
// (still flagged as a load, since the resolved value is unknown).
func resolveVarRef(args string, decls map[string]string) (string, bool) {
	name, fallback := splitTopComma(args)
	name = strings.TrimSpace(name)

	if v, ok := decls[strings.ToLower(name)]; ok {
		return v, true
	}

	if fallback != "" {
		return normalizeURLValue(cssDecode(trimQuotes(strings.TrimSpace(fallback)))), true
	}

	return normalizeURLValue(cssDecode(trimQuotes(name))), false
}

// splitTopComma splits s at the first comma outside quotes, comments and
// parentheses.
func splitTopComma(s string) (string, string) {
	depth := 0

	for i := 0; i < len(s); i++ {
		switch c := s[i]; {
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			if j := strings.Index(s[i+2:], "*/"); j < 0 {
				return s, ""
			} else {
				i += 2 + j + 1
			}
		case c == '"' || c == '\'':
			i = skipString(s, i) - 1
		case c == '(':
			depth++
		case c == ')':
			if depth > 0 {
				depth--
			}
		case c == ',' && depth == 0:
			return s[:i], s[i+1:]
		}
	}

	return s, ""
}

// skipString returns the index just past the string literal starting at i.
func skipString(s string, i int) int {
	quote := s[i]
	j := i + 1
	for j < len(s) && s[j] != quote {
		if s[j] == '\\' && j+1 < len(s) {
			j += 2

			continue
		}

		j++
	}

	if j < len(s) {
		return j + 1
	}

	return len(s)
}

// trimQuotes strips a single pair of matching surrounding quotes.
func trimQuotes(s string) string {
	if len(s) >= 2 && (s[0] == '"' || s[0] == '\'') && s[len(s)-1] == s[0] {
		return s[1 : len(s)-1]
	}

	return s
}

// cssValue is one candidate URL value and whether it sits in a resource-loading
// position (so any non-proxy value is a live load) rather than a plain quoted
// string (which only leaks when it is itself URL-shaped).
type cssValue struct {
	val  string
	load bool
}

// cssResourceValues returns the URL candidate values in CSS text: every url(...)
// argument (a load), every quoted string inside a resource function
// (image-set, -webkit-image-set, cross-fade, -webkit-cross-fade, src) (a load),
// and every other quoted string (not a load, but included so a URL-shaped
// custom-property value is caught). It is a deliberately shallow scanner — the
// corpus is attacker text, not a stylesheet the oracle must fully parse — but it
// decodes and normalizes each value the way the browser does, so an escaped or
// control-prefixed URL cannot hide.
func cssResourceValues(s string, decls map[string]string) []cssValue {
	var (
		out   []cssValue
		stack []string
	)

	i := 0
	for i < len(s) {
		switch c := s[i]; {
		case c == '/' && i+1 < len(s) && s[i+1] == '*':
			// Skip a CSS comment, which can splice tokens.
			if j := strings.Index(s[i+2:], "*/"); j < 0 {
				i = len(s)
			} else {
				i += 2 + j + 2
			}
		case c == '"' || c == '\'':
			quote := c
			j := i + 1
			for j < len(s) && s[j] != quote {
				if s[j] == '\\' && j+1 < len(s) {
					j += 2

					continue
				}

				j++
			}

			end := j
			if end > len(s) {
				end = len(s)
			}

			out = append(out, cssValue{
				val:  normalizeURLValue(cssDecode(s[i+1 : end])),
				load: inResourceFuncs(stack),
			})

			if j < len(s) {
				i = j + 1
			} else {
				i = len(s)
			}
		case c == '(':
			name := strings.ToLower(cssDecode(identBefore(s, i)))
			if name == "url" {
				j := i + 1
				for j < len(s) && s[j] != ')' {
					if s[j] == '\\' && j+1 < len(s) {
						j += 2

						continue
					}

					j++
				}

				end := j
				if end > len(s) {
					end = len(s)
				}

				arg := strings.TrimSpace(s[i+1 : end])
				arg = strings.Trim(arg, `"'`)
				out = append(out, cssValue{val: normalizeURLValue(cssDecode(arg)), load: true})

				if j < len(s) {
					i = j + 1
				} else {
					i = len(s)
				}

				continue
			}

			if name == "var" && inResourceFuncs(stack) {
				// A var() in a resource-loading position is a load: at
				// computed-value time the browser substitutes the custom
				// property and fetches the result. Resolve it against the
				// declarations found in the same CSS text; an unresolved
				// reference is flagged conservatively, because a bare relative
				// filename (image-set(var(--u)) with --u:"plain.gif") would
				// resolve against Velo's own origin (review B4).
				end := matchingParen(s, i)
				val, resolved := resolveVarRef(s[i+1:end], decls)
				out = append(out, cssValue{val: val, load: true})
				_ = resolved

				if end < len(s) {
					i = end + 1
				} else {
					i = len(s)
				}

				continue
			}

			stack = append(stack, name)
			i++
		case c == ')':
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}

			i++
		default:
			i++
		}
	}

	return out
}

// inResourceFuncs reports whether any open function is a resource function, so
// a quoted string in it is a URL a browser would load.
func inResourceFuncs(stack []string) bool {
	for _, name := range stack {
		if isResourceFuncName(name) {
			return true
		}
	}

	return false
}

// isResourceFuncName reports whether name is a CSS function whose direct
// argument is a URL a browser loads.
func isResourceFuncName(name string) bool {
	switch name {
	case "image-set", "-webkit-image-set", "cross-fade", "-webkit-cross-fade", "src":
		return true
	default:
		return false
	}
}

// identBefore returns the identifier immediately before index i (the '(' of a
// function call), ignoring any whitespace between it and the bracket.
func identBefore(s string, i int) string {
	j := i - 1
	// Strip ordinary whitespace between the name and '('. A hex escape's
	// terminating whitespace is part of the escape, not a gap.
	for j >= 0 && isCSSWhitespaceByte(s[j]) && !hexEscapeEndsAt(s, j) {
		j--
	}

	end := j + 1
	for j >= 0 {
		if isIdentByte(s[j]) {
			j--

			continue
		}

		// A single whitespace terminating a CSS hex escape (\HHHHHH + ws)
		// belongs to the identifier, so `\69 mage-set` decodes to `image-set`.
		if isCSSWhitespaceByte(s[j]) && hexEscapeEndsAt(s, j) {
			j--

			continue
		}

		break
	}

	return s[j+1 : end]
}

// hexEscapeEndsAt reports whether s[idx] is a single CSS whitespace byte that
// terminates a hex escape (a backslash, 1–6 hex digits, then this byte). It lets
// the identifier scanner keep the whitespace inside `\69 mage-set` rather than
// cutting the name at the space and missing the escaped resource function.
func hexEscapeEndsAt(s string, idx int) bool {
	if idx < 1 || !isCSSWhitespaceByte(s[idx]) {
		return false
	}

	j := idx - 1
	n := 0
	for j >= 0 && n < 6 && isHexDigit(s[j]) {
		j--
		n++
	}

	if n == 0 {
		return false
	}

	return j >= 0 && s[j] == '\\'
}

// isIdentByte reports whether c can be part of a CSS function name.
func isIdentByte(c byte) bool {
	return c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c >= '0' && c <= '9' ||
		c == '-' || c == '_' || c == '\\'
}

// cssDecode undoes CSS backslash escapes so the oracle's scheme test cannot be
// fooled: a backslash followed by 1–6 hex digits and an optional trailing space
// becomes that code point, a backslash before any other rune yields it
// literally, and a backslash followed by a newline is a line continuation (both
// characters removed). It mirrors the browser's decode, not the renderer's, so
// the oracle stays independent of the implementation it audits.
func cssDecode(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}

	var b strings.Builder
	b.Grow(len(s))

	for i := 0; i < len(s); {
		if s[i] != '\\' || i+1 >= len(s) {
			b.WriteByte(s[i])
			i++

			continue
		}

		i++

		// A backslash followed by a newline is a line continuation: both the
		// backslash and the newline are removed (review B2).
		if i < len(s) && isNewlineByte(s[i]) {
			if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				i += 2
			} else {
				i++
			}

			continue
		}

		j := i
		for j < len(s) && j-i < 6 && isHexDigit(s[j]) {
			j++
		}

		if j > i {
			var cp int64
			for k := i; k < j; k++ {
				cp = cp*16 + hexVal(s[k])
			}

			if cp > 0 {
				b.WriteRune(rune(cp))
			}

			i = j
			if i < len(s) && isCSSWhitespaceByte(s[i]) {
				i++
			}

			continue
		}

		b.WriteByte(s[i])
		i++
	}

	return b.String()
}

// isNewlineByte reports whether c is a CSS newline (LF, CR or FF), the
// characters a backslash-newline line continuation removes.
func isNewlineByte(c byte) bool {
	return c == '\n' || c == '\r' || c == '\f'
}

// isCSSWhitespaceByte reports whether c is CSS whitespace, one of which a hex
// escape consumes when it terminates the escape.
func isCSSWhitespaceByte(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

func isHexDigit(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

func hexVal(c byte) int64 {
	switch {
	case c >= '0' && c <= '9':
		return int64(c - '0')
	case c >= 'a' && c <= 'f':
		return int64(c-'a') + 10
	default:
		return int64(c-'A') + 10
	}
}

// textOf concatenates an element's text children.
func textOf(n *html.Node) string {
	var b strings.Builder

	for c := n.FirstChild; c != nil; c = c.NextSibling {
		if c.Type == html.TextNode {
			b.WriteString(c.Data)
		}
	}

	return b.String()
}

// checkElement records the violations on one element node.
func checkElement(n *html.Node, remoteRefOK func(string) bool, bad *[]string) {
	banned := bannedElements()
	if banned[n.Data] {
		*bad = append(*bad, "banned element <"+n.Data+">")
	}

	for _, a := range n.Attr {
		key := strings.ToLower(a.Key)
		val := strings.TrimSpace(a.Val)
		lower := strings.ToLower(val)

		if strings.HasPrefix(key, "on") {
			*bad = append(*bad, fmt.Sprintf("event handler %s.%s", n.Data, a.Key))
		}

		if strings.HasPrefix(lower, "javascript:") || strings.HasPrefix(lower, "vbscript:") ||
			strings.HasPrefix(lower, "data:text/html") {
			*bad = append(*bad, fmt.Sprintf("dangerous scheme %s.%s=%q", n.Data, a.Key, a.Val))
		}

		if isResourceAttr(n.Data, key) && hasOutsideURL(val) {
			if remoteRefOK == nil || !remoteRefOK(val) {
				*bad = append(*bad, fmt.Sprintf("remote resource %s.%s=%q", n.Data, a.Key, a.Val))
			}
		}

		if key == "style" {
			// A style= value is CSS text: url()s and string-form URLs in it are
			// resource-loading positions too, so the same scan applies.
			checkStyleText(val, remoteRefOK, bad)
		}
	}
}

// isResourceLeak reports whether raw is a value a browser would load in a
// resource-loading position but that is not itself safe: a remote or
// resource-scheme URL, a protocol-relative "//host", or a relative
// (root-"/path" or dot-"../path") URL that resolves against Velo's own origin.
// A "#fragment" (same-document) and an empty value are not leaks. Leading C0
// controls and backslash-as-slash are normalized first, so the obfuscated forms
// a browser resolves are caught (review B3). The caller checks remoteRefOK
// first, so the resolver's own proxy URL is not a leak.
func isResourceLeak(raw string) bool {
	s := foldBackslashes(normalizeURLValue(raw))
	if s == "" || strings.HasPrefix(s, "#") {
		return false
	}

	if hasOutsideURL(s) {
		return true
	}

	if strings.HasPrefix(s, "/") || strings.HasPrefix(s, "./") || strings.HasPrefix(s, "../") {
		return true
	}

	return false
}

// hasOutsideURL reports whether val points off-origin: an http(s) URL, a
// protocol-relative //host, a data: URL, or another scheme a browser treats as
// a resource source (ftp:, file:, blob:, javascript:, vbscript:). Leading C0
// controls are trimmed and backslashes folded to slashes first, exactly as the
// WHATWG URL parser normalizes its input, so a control-prefixed or
// backslash-obfuscated URL cannot hide (review B2/B3). A "/path" relative URL
// is Velo's own origin (a resolver proxy URL looks like this) and is handled by
// isResourceLeak in CSS resource positions, not here.
func hasOutsideURL(val string) bool {
	lower := strings.ToLower(foldBackslashes(normalizeURLValue(val)))

	for _, p := range []string{"http://", "https://", "//", "data:", "ftp://", "ftp:", "file:", "blob:", "javascript:", "vbscript:"} {
		if strings.HasPrefix(lower, p) {
			return true
		}
	}

	return false
}

// foldBackslashes converts backslashes to slashes, as the WHATWG URL parser
// does for special URLs, so "\\host" and "\/\/host" are seen as "//host".
func foldBackslashes(s string) string {
	if !strings.ContainsRune(s, '\\') {
		return s
	}

	return strings.ReplaceAll(s, "\\", "/")
}

// normalizeURLValue strips the ASCII tab/LF/CR/FF the WHATWG URL parser removes
// from its input, and trims the leading/trailing C0 controls, DEL and spaces it
// trims from the ends, so a decoded value matches what a browser loads.
func normalizeURLValue(s string) string {
	var b strings.Builder

	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		switch s[i] {
		case '\t', '\n', '\r', '\f':
		default:
			b.WriteByte(s[i])
		}
	}

	out := b.String()

	start, end := 0, len(out)
	for start < end && isURLTrimByte(out[start]) {
		start++
	}

	for end > start && isURLTrimByte(out[end-1]) {
		end--
	}

	return out[start:end]
}

// isURLTrimByte reports whether c is a space, C0 control (U+0000–U+0020) or DEL
// (U+007F), the characters the URL parser trims from its input ends.
func isURLTrimByte(c byte) bool {
	return c <= 0x20 || c == 0x7f
}

// CheckCSSInvariant reports whether the retained CSS carries a "<", which would
// let it close the <style> element early (plan §2.2). The renderer asserts this
// itself; the corpus tests re-check it on output as belt-and-braces.
func CheckCSSInvariant(fragment string) error {
	for {
		i := strings.Index(fragment, "<style")
		if i < 0 {
			return nil
		}

		j := strings.Index(fragment[i:], ">")
		if j < 0 {
			return nil
		}

		start := i + j + 1
		end := strings.Index(fragment[start:], "</style>")
		if end < 0 {
			return nil
		}

		if strings.ContainsRune(fragment[start:start+end], '<') {
			return fmt.Errorf("retained CSS contains '<'")
		}

		fragment = fragment[start+end:]
	}
}
