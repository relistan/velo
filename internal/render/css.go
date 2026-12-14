package render

import (
	"strconv"
	"strings"

	"github.com/tdewolff/parse/v2"
	"github.com/tdewolff/parse/v2/css"
)

// cssResult is the sanitized CSS and the resource references it resolved or
// removed along the way.
type cssResult struct {
	css    string
	hidden int
}

// maxVarDepth bounds custom-property recursion (a self-referential
// --a:var(--a) must not loop). At the bound the reference is fail-closed: in a
// resource-loading position it is dropped and counted as a declined reference
// (never emitted as a live var() the browser would resolve to a load); in a
// plain, non-loading position it is left for the browser, which is harmless.
const maxVarDepth = 8

// cssContext carries document-scoped state through the CSS pass. Custom
// properties are message-wide: an inline style= can reference one declared in a
// <style> block, and a var() reference is how a sender launders a bare relative
// or traversal URL past a url()-only scan (review B4). The declared values are
// therefore collected from every <style> block and style= attribute before
// sanitizing, so a resource-position var() can be substituted and routed
// through the resolver. The memo keeps one distinct raw reference's proxy
// decision stable between its declaration (a URL-shaped custom-property value
// is proxied where it is declared) and its substituted use, so the resolver is
// asked once and HiddenImages is not double-counted.
type cssContext struct {
	resolver urlResolver
	vars     map[string]string
	memo     map[string]refOutcome
}

// refOutcome is the memoized result of one resolver call.
type refOutcome struct {
	url    string
	hidden bool
	keep   bool
}

// newCSSContext builds the document-scoped CSS pass state for resolve.
func newCSSContext(resolve urlResolver) *cssContext {
	return &cssContext{
		resolver: resolve,
		vars:     map[string]string{},
		memo:     map[string]refOutcome{},
	}
}

// resolve answers one reference, calling the underlying resolver at most once
// per distinct raw value. It reports the rewritten URL, whether the reference
// was hidden (a declined resource, which counts toward HiddenImages), and
// whether to keep it.
func (c *cssContext) resolve(raw string) (string, bool, bool) {
	if o, ok := c.memo[raw]; ok {
		// Hidden is reported only on the first sight so one raw reference that
		// reaches the resolver both where a custom property is declared and
		// where it is substituted is counted once.
		return o.url, false, o.keep
	}

	u, h, k := c.resolver(raw)
	c.memo[raw] = refOutcome{url: u, hidden: h, keep: k}

	return u, h, k
}

// collect records every custom property declared in a stylesheet or an inline
// style= value. Run before sanitizing so a var() in one block can resolve a
// property declared in another (or in the same element's style= attribute).
func (c *cssContext) collect(src string, isInline bool) {
	if strings.TrimSpace(src) == "" {
		return
	}

	p := css.NewParser(parse.NewInputString(src), isInline)

	for {
		gt, _, data := p.Next()
		if gt == css.ErrorGrammar {
			return
		}

		if gt == css.CustomPropertyGrammar {
			c.vars[cssName(data)] = flattenTokens(p.Values())
		}
	}
}

// expandVars replaces each var(--name[, fallback]) reference in a declaration
// value with the custom property's declared value when the reference sits in a
// resource-loading position — inside image-set()/cross-fade()/src(), or when
// the declared value is itself URL-shaped (a url() or a URL string). The result
// is re-lexed and expanded again (bounded by maxVarDepth) so nested references
// and a var() that itself names another var() both resolve. This is what stops
// a sender laundering a bare relative or traversal URL through a custom
// property (review B4): image-set(var(--u)) with --u:"plain.gif" substitutes
// the filename, which then reaches the resolver and the hidden count exactly as
// a direct image-set("plain.gif") does.
//
// A var() outside a resource position whose declared value is not URL-shaped —
// color:var(--accent), content:var(--note) — is left untouched, because it is
// not a load and its presentation must survive. forced propagates the resource
// position into a substituted value's own nested references.
//
// It returns the rewritten tokens and the number of references declined at the
// recursion bound (folded into HiddenImages by the caller).
func (c *cssContext) expandVars(tokens []lexToken, forced bool, depth int) ([]lexToken, int) {
	if depth > maxVarDepth {
		// Fail closed: a reference we cannot resolve within the bound that sits
		// in a resource-loading position (forced, i.e. a direct argument of a
		// resource function or a substitution inside one) could still be
		// resolved by the browser at computed-value time to a bare relative or
		// traversal URL that loads same-origin. Drop it and count it as a
		// declined reference rather than emit a live var() (review B5). Outside
		// a resource position there is no load, so the tokens are left as-is.
		if forced {
			return nil, 1
		}

		return tokens, 0
	}

	var (
		out    []lexToken
		hidden int
		stack  []bool // per open group: is it a resource function
	)

	inResource := func() bool {
		if forced {
			return true
		}

		return len(stack) > 0 && stack[len(stack)-1]
	}

	for i := 0; i < len(tokens); i++ {
		t := tokens[i]

		switch t.tt {
		case css.FunctionToken:
			name := cssFuncName(t.data)
			if name == "var" {
				close := skipToFunctionClose(tokens, i)
				if close == i {
					out = append(out, t)

					continue
				}

				repl, ok, h := c.expandVarRef(tokens[i+1:close], inResource(), depth)
				hidden += h
				if ok {
					out = append(out, repl...)
				} else {
					out = append(out, tokens[i:close+1]...)
				}

				i = close

				continue
			}

			stack = append(stack, isResourceFunc(name))
			out = append(out, t)
		case css.LeftParenthesisToken:
			stack = append(stack, false)
			out = append(out, t)
		case css.RightParenthesisToken:
			if len(stack) > 0 {
				stack = stack[:len(stack)-1]
			}

			out = append(out, t)
		default:
			out = append(out, t)
		}
	}

	return out, hidden
}

// expandVarRef expands one var(...) argument list. It returns the replacement
// tokens, whether the reference was expanded (a resource position with a
// declared value, fallback, or forced context), and the number of references
// declined at the recursion bound. An undeclared reference with no fallback
// outside a resource position is left as the literal var() text so a browser
// resolves it the same, inert way.
func (c *cssContext) expandVarRef(args []lexToken, resource bool, depth int) ([]lexToken, bool, int) {
	name, fallback := splitVarArgs(args)

	text, ok := c.vars[name]
	if ok {
		// A custom-property value may carry a trailing !important, which is
		// declaration priority, not part of the value a browser substitutes.
		// Strip it so substituting the value inside a resource function does
		// not route the priority keyword as a second URL and leave a stray "!"
		// (review: single count).
		text = stripImportant(text)
	} else {
		text = fallback
	}

	if text == "" {
		// Undeclared with no fallback: in a resource position the reference is
		// removed (fail-closed — it can only be an inert dangling reference the
		// browser would drop anyway); elsewhere it is left to the browser.
		if resource {
			return []lexToken{}, true, 0
		}

		return nil, false, 0
	}

	if !resource && !looksLikeResourceValue(text) {
		return nil, false, 0
	}

	repl, hidden := c.expandVars(lexValue(text), resource, depth+1)

	return repl, true, hidden
}

// stripImportant removes a trailing "!important" (case-insensitive, with any
// surrounding CSS whitespace) from a custom-property value, so a substituted
// value does not carry declaration priority into a resource-loading position.
func stripImportant(text string) string {
	const keyword = "important"

	t := strings.TrimRight(text, " \t\r\n\f")
	if len(t) < len(keyword) || !strings.EqualFold(t[len(t)-len(keyword):], keyword) {
		return text
	}

	rest := strings.TrimRight(t[:len(t)-len(keyword)], " \t\r\n\f")
	if !strings.HasSuffix(rest, "!") {
		return text
	}

	return strings.TrimRight(rest[:len(rest)-1], " \t\r\n\f")
}

// looksLikeResourceValue reports whether a custom-property value, written into a
// declaration, would be a resource reference: it contains a url(), a decoded
// resource function (image-set/cross-fade/src, however spelled), or its bare
// text is a URL (after the URL parser's normalization). A presentational value
// ("hello", "Foo:Bar") is not, so a benign custom property survives untouched.
// Recognising a resource function here is required, not optional (plan §2B): a
// var() use-site fallback holding image-set(var(--y) …) is not a custom-property
// declaration, so the declaration-time pass never reaches it; without this a
// bare relative filename laundered through it leaks (review B4).
func looksLikeResourceValue(text string) bool {
	if strings.Contains(strings.ToLower(text), "url(") {
		return true
	}

	if containsResourceFunc(text) {
		return true
	}

	return isResourceURL(normalizeURLValue(cssDecode(unquoteCSS(text))))
}

// containsResourceFunc reports whether a raw CSS value text contains a decoded
// resource function, so an escaped spelling (\69 mage-set, image\-set) counts
// the same as the literal one. It re-lexes and decodes function names with
// cssFuncName rather than matching a substring.
func containsResourceFunc(text string) bool {
	for _, t := range lexValue(text) {
		if t.tt == css.FunctionToken && isResourceFunc(cssFuncName(t.data)) {
			return true
		}
	}

	return false
}

// splitVarArgs splits the tokens inside var(...) into the custom-property name
// (lower-cased, including its leading --) and the raw fallback text (the tokens
// after the first top-level comma).
func splitVarArgs(args []lexToken) (string, string) {
	var (
		name      strings.Builder
		fallback  strings.Builder
		depth     int
		seenComma bool
	)

	for _, t := range args {
		switch t.tt {
		case css.FunctionToken, css.LeftParenthesisToken:
			depth++
		case css.RightParenthesisToken:
			depth--
		}

		if !seenComma && depth == 0 && t.tt == css.CommaToken {
			seenComma = true

			continue
		}

		if seenComma {
			fallback.Write(t.data)

			continue
		}

		name.Write(t.data)
	}

	return strings.ToLower(strings.TrimSpace(name.String())), strings.TrimSpace(fallback.String())
}

// urlResolver decides what happens to one url() value. It returns the
// rewritten URL, whether the reference was hidden (a declined resource, which
// counts toward HiddenImages), and whether to keep it at all. It is the same
// policy <img src> uses, so a CSS url() and an image reference are proxied or
// hidden identically.
type urlResolver func(raw string) (url string, hidden bool, keep bool)

// cssFrame is one open block while reconstructing a stylesheet: an at-rule
// (@media, …) or a ruleset. drop means the whole block is being suppressed.
type cssFrame struct {
	drop bool
}

// sanitizeStylesheet runs the CSS pass over a <style> block, dropping @import,
// @font-face sources, expression(), behavior and -moz-binding, and rewriting
// every url() (and every resource-position var()) through the context's
// resolver. It returns the reconstructed stylesheet, which is guaranteed to
// contain no "<" (the invariant the reinsertion step relies on): any
// reconstructed unit that carries one is dropped whole.
func sanitizeStylesheet(src string, ctx *cssContext) cssResult {
	return sanitizeCSS(src, false, ctx)
}

// sanitizeInlineStyle runs the CSS pass over a style= attribute value (a bare
// declaration list, not a stylesheet). It returns the sanitized declaration
// list and whether anything survived.
func sanitizeInlineStyle(src string, ctx *cssContext) (string, int, bool) {
	res := sanitizeCSS(src, true, ctx)

	// A style="" is removed entirely when its declarations all dropped.
	return res.css, res.hidden, strings.TrimSpace(res.css) != ""
}

// sanitizeCSS is the shared engine. isInline selects the parser mode, and the
// frame stack handles nested blocks in both modes.
func sanitizeCSS(src string, isInline bool, ctx *cssContext) cssResult {
	p := css.NewParser(parse.NewInputString(src), isInline)

	var (
		out    []byte
		hidden int
		stack  []cssFrame
	)

	dropping := func() bool {
		return len(stack) > 0 && stack[len(stack)-1].drop
	}

	for {
		gt, _, data := p.Next()
		if gt == css.ErrorGrammar {
			// A parse error ends the walk. Each unit emitted so far is already
			// sanitized; only the open blocks need closing so the
			// reconstruction stays balanced.
			out = closeFrames(out, stack)
			break
		}

		switch gt {
		case css.CommentGrammar:
			// Comments are dropped: '@im/**/port' must not splice into a live
			// rule, and CSS comments can hide tokens.

		case css.AtRuleGrammar:
			// A statement at-rule (@import, @charset, @namespace). @import is
			// dropped; harmless ones survive. The name is reconstructed from
			// the parser's split tokens so a comment-spliced '@im/**/port'
			// cannot become a live @import once comments are stripped.
			if dropping() || isDropAtRule(effectiveAtName(data, p.Values())) {
				continue
			}
			unit, h := buildPrelude(data, p.Values(), ctx)
			unit = append(unit, ';')
			out, hidden = commitUnit(out, unit, hidden, h)

		case css.BeginAtRuleGrammar:
			// A block at-rule (@media, @supports, @font-face, …). @font-face is
			// dropped wholesale (its src would fetch a sender font).
			drop := dropping() || isDropAtRuleBlock(effectiveAtName(data, p.Values()))
			stack = append(stack, cssFrame{drop: drop})
			if drop {
				continue
			}
			unit, h := buildPrelude(data, p.Values(), ctx)
			unit = append(unit, '{')
			out, hidden = commitUnit(out, unit, hidden, h)

		case css.BeginRulesetGrammar:
			drop := dropping()
			stack = append(stack, cssFrame{drop: drop})
			if drop {
				continue
			}
			unit, h := buildPrelude(nil, p.Values(), ctx)
			unit = append(unit, '{')
			out, hidden = commitUnit(out, unit, hidden, h)

		case css.EndAtRuleGrammar, css.EndRulesetGrammar:
			if len(stack) == 0 {
				continue
			}
			frame := stack[len(stack)-1]
			stack = stack[:len(stack)-1]
			if !frame.drop {
				out = append(out, '}')
			}

		case css.DeclarationGrammar:
			if dropping() || isDropDeclaration(cssName(data)) {
				continue
			}
			unit, h := buildDeclaration(data, p.Values(), ctx, false)
			out, hidden = commitUnit(out, unit, hidden, h)

		case css.CustomPropertyGrammar:
			if dropping() {
				continue
			}
			unit, h := buildDeclaration(data, p.Values(), ctx, true)
			out, hidden = commitUnit(out, unit, hidden, h)

		case css.TokenGrammar:
			if dropping() {
				continue
			}
			val, h := sanitizeValueText(string(data), ctx, true, true)
			out, hidden = commitUnit(out, val, hidden, h)
		}
	}

	return cssResult{css: string(out), hidden: hidden}
}

// closeFrames appends a closing brace for every open block that was kept, so a
// mid-stylesheet parse error does not leave unbalanced braces.
func closeFrames(out []byte, stack []cssFrame) []byte {
	for i := len(stack) - 1; i >= 0; i-- {
		if !stack[i].drop {
			out = append(out, '}')
		}
	}

	return out
}

// buildPrelude reconstructs a selector or at-rule prelude, sanitizing any
// url() it contains. A selector cannot load a resource, so a bare string in one
// (a[href="http://…"]) is dropped rather than routed through the resolver —
// rewriting a selector value into url("/proxy?…") would be wrong. Custom
// properties are not substituted here for the same reason: a prelude never loads.
func buildPrelude(name []byte, vals []css.Token, ctx *cssContext) ([]byte, int) {
	unit := append([]byte(nil), name...)

	sanitized, hidden := sanitizeValueTokens(vals, ctx, false, false)
	unit = append(unit, sanitized...)

	return unit, hidden
}

// buildDeclaration reconstructs one "property: value;" declaration, sanitizing
// its value. A custom-property declaration whose value is itself a resource
// reference — a url() or a decoded resource function such as
// `--x:image-set(var(--y) 1x)` — is a substitution position at declaration time
// (plan §2A): its var() references expand now, inside the open resource
// function, so the inner reference is force-routed and removed. That also keeps
// a dead, unused custom property from leaving an oracle-tripping var() behind.
// Any other custom property keeps its value text as written, so a reference is
// substituted exactly once at its use site.
func buildDeclaration(name []byte, vals []css.Token, ctx *cssContext, customProp bool) ([]byte, int) {
	unit := append([]byte(nil), name...)
	unit = append(unit, ':')

	subst := !customProp
	if customProp {
		subst = looksLikeResourceValue(flattenTokens(vals))
	}

	val, hidden := sanitizeValueTokens(vals, ctx, true, subst)
	unit = append(unit, val...)
	unit = append(unit, ';')

	return unit, hidden
}

// sanitizeValueTokens flattens a declaration or prelude's tokens to their raw
// text (a custom-property value arrives as one opaque token), then re-lexes and
// sanitizes at the lexer level, where url() is always a single URLToken no
// matter how it was quoted or escaped. resource selects whether a bare
// string/ident URL is a resource reference (a declaration) or merely a selector
// value that should be dropped; substVars selects whether var() references are
// substituted before the value is examined.
func sanitizeValueTokens(vals []css.Token, ctx *cssContext, resource, substVars bool) ([]byte, int) {
	raw := flattenTokens(vals)

	return sanitizeValueText(raw, ctx, resource, substVars)
}

// flattenTokens concatenates token data into the raw value text.
func flattenTokens(vals []css.Token) string {
	var b strings.Builder

	for _, v := range vals {
		if v.TokenType == css.CommentToken {
			continue
		}
		b.Write(v.Data)
	}

	return b.String()
}

// lexToken is one token from the CSS value lexer, buffered so the sanitizer
// can look ahead across the several tokens a bare URL can span (an escaped
// scheme like `http\3a //host` arrives as an ident followed by delims).
type lexToken struct {
	tt   css.TokenType
	data []byte
}

// sanitizeValueText lexes a raw CSS value and rebuilds it safely:
//   - url(...) is rewritten through resolve (a kept URL is written back as
//     url("…"), a declined one is removed);
//   - expression(...) is removed with its balanced arguments;
//   - a bare string/ident URL in a resource-loading position — the direct
//     argument of image-set()/-webkit-image-set()/cross-fade()/src(), or any
//     string/ident in a declaration whose value is URL-shaped — is CSS-decoded,
//     normalized like the URL parser, and routed through resolve exactly like
//     url() (proxied or removed and counted). A resource function forces every
//     string/ident argument through the resolver, so a bare relative filename
//     (image-set("x.gif")) cannot slip through; elsewhere a value must be
//     URL-shaped (remote, protocol-relative, root/dot-relative, a resource
//     scheme, or backslash/control-prefixed) to be a reference, which keeps
//     presentational strings such as content:"Note: hello" intact;
//   - var(--name[, fallback]) in a declaration value is substituted with the
//     custom property's declared value (recursively, bounded by maxVarDepth) and
//     the result is sanitized exactly as if it had been written inline, so a
//     URL laundered through a custom property — image-set(var(--u)),
//     cross-fade(var(--u)), src(var(--u)) — cannot slip past the resolver and
//     the hidden count (review B4);
//   - any token carrying "<" is dropped, preserving the <style> invariant.
func sanitizeValueText(raw string, ctx *cssContext, resource, substVars bool) ([]byte, int) {
	tokens := lexValue(raw)
	hidden := 0
	if substVars {
		var substHidden int
		tokens, substHidden = ctx.expandVars(tokens, false, 0)
		hidden = substHidden
	}

	var (
		out      []byte
		depth    int    // open parenthesis depth
		dropFrom int    // when > 0, we are inside a dropped function opened at this depth
		funcs    []bool // per open group: is its innermost function a resource function
	)

	inDropped := func() bool { return dropFrom > 0 }
	inResourceFunc := func() bool { return len(funcs) > 0 && funcs[len(funcs)-1] }

	for i := 0; i < len(tokens); i++ {
		data := tokens[i].data

		switch tokens[i].tt {
		case css.URLToken:
			if inDropped() {
				continue
			}
			out = appendURL(out, data, &hidden, ctx)
		case css.BadURLToken:
			// A malformed url() whose scheme could not be parsed: drop it.
		case css.FunctionToken:
			name := cssFuncName(data)
			depth++
			funcs = append(funcs, isResourceFunc(name))
			if inDropped() {
				continue
			}
			if name == "expression" || name == "behavior" {
				// Drop the function and everything up to its close.
				dropFrom = depth
				continue
			}
			if name == "url" {
				// url( with unusual interior whitespace can lex as a
				// Function+args; assemble it (consumeLexedURL reads the
				// matching close, so depth is restored here).
				url, _, ok := consumeLexedURL(tokens, i)
				i = skipToFunctionClose(tokens, i)
				depth--
				funcs = funcs[:len(funcs)-1]
				if ok {
					out = appendResolvedURL(out, normalizeURLValue(cssDecode(url)), &hidden, ctx)
				}
				continue
			}
			// Any other function is passed through with its name, but its
			// arguments are still scanned (a bare URL inside image-set() is
			// resolved below).
			out = append(out, data...)
		case css.LeftParenthesisToken:
			depth++
			funcs = append(funcs, false)
			if inDropped() {
				continue
			}
			out = append(out, data...)
		case css.RightParenthesisToken:
			if len(funcs) > 0 {
				funcs = funcs[:len(funcs)-1]
			}
			if inDropped() && depth == dropFrom {
				dropFrom = 0
				depth--
				continue
			}
			depth--
			if inDropped() {
				continue
			}
			out = append(out, data...)
		case css.StringToken, css.IdentToken:
			if inDropped() {
				continue
			}

			// A bare URL in a declaration's resource-loading position is a
			// resource reference: route it through the resolver like url(). A
			// browser decodes CSS escapes and normalizes control/whitespace
			// out of a URL, so the test runs on that decoded, normalized value.
			// Inside a resource function the value is always a URL; elsewhere it
			// must be URL-shaped (a colon alone is not a URL, so content:
			// "Note: hello" survives). In a selector prelude a bare URL is
			// simply dropped (it cannot load, and must not become url()).
			if url, next, ok := tryBareURL(tokens, i, inResourceFunc()); ok {
				if resource {
					out = appendResolvedURL(out, url, &hidden, ctx)
				}

				i = next - 1
				continue
			}

			if containsLT(data) {
				continue
			}
			out = append(out, data...)
		default:
			if inDropped() || containsLT(data) {
				continue
			}
			out = append(out, data...)
		}
	}

	return out, hidden
}

// isResourceFunc reports whether a CSS function takes a URL as a direct
// argument, so every string/ident in it is a resource reference a browser
// loads. These are the shapes real mail uses to hide a URL from a url()-only
// scanner (review B1/B3).
func isResourceFunc(name string) bool {
	switch name {
	case "image-set", "-webkit-image-set", "cross-fade", "-webkit-cross-fade", "src":
		return true
	default:
		return false
	}
}

// consumeLexedURL assembles a url( function whose contents the lexer split into
// separate tokens, returning the URL text and whether it matched. The caller
// resumes after the matching close.
func consumeLexedURL(toks []lexToken, i int) (string, int, bool) {
	close := skipToFunctionClose(toks, i)
	if close == i {
		return "", i, false
	}

	var b strings.Builder
	for j := i + 1; j < close; j++ {
		b.Write(toks[j].data)
	}

	raw := strings.TrimSpace(b.String())
	raw = strings.Trim(raw, `"'`)

	return raw, close, true
}

// lexValue buffers a CSS value's tokens so the sanitizer can look ahead.
func lexValue(raw string) []lexToken {
	l := css.NewLexer(parse.NewInputString(raw))

	var toks []lexToken

	for {
		tt, data := l.Next()
		if tt == css.ErrorToken {
			return toks
		}

		toks = append(toks, lexToken{tt: tt, data: append([]byte(nil), data...)})
	}
}

// tryBareURL recognises a bare (url()-less) URL starting at token i: a quoted
// string, or an ident-led run (e.g. `http\3a //host`) that decodes to a URL.
// force treats every string/ident as a URL (the direct argument of a
// resource-loading function); otherwise only a URL-shaped value qualifies. It
// returns the decoded, normalized URL and the index just past the run.
func tryBareURL(toks []lexToken, i int, force bool) (string, int, bool) {
	first := toks[i]

	if first.tt == css.StringToken {
		decoded := normalizeURLValue(cssDecode(unquoteCSS(string(first.data))))
		if force || isResourceURL(decoded) {
			if decoded == "" {
				return "", i, false
			}

			return decoded, i + 1, true
		}

		return "", i, false
	}

	if first.tt != css.IdentToken {
		return "", i, false
	}

	var b strings.Builder
	b.Write(first.data)

	j := i + 1
	for j < len(toks) && isURLRunToken(toks[j]) {
		b.Write(toks[j].data)
		j++
	}

	decoded := normalizeURLValue(cssDecode(b.String()))
	if decoded == "" {
		return "", i, false
	}

	if force {
		return decoded, j, true
	}

	// Require a URL-shaped value: an ordinary ident (a colour, a font name)
	// must survive untouched.
	if !isResourceURL(decoded) {
		return "", i, false
	}

	return decoded, j, true
}

// isURLRunToken reports whether a token can be part of an unquoted bare URL:
// the pieces an escaped scheme and host split into (identifiers, numbers,
// delimiters and the colour/scheme colon). Whitespace, commas, semicolons,
// parentheses and braces end a URL run.
func isURLRunToken(t lexToken) bool {
	switch t.tt {
	case css.IdentToken, css.NumberToken, css.DimensionToken,
		css.PercentageToken, css.HashToken, css.ColonToken:
		return true
	case css.DelimToken:
		if len(t.data) != 1 {
			return false
		}

		return strings.ContainsRune(":/?#[]@!$&*+=%._~-", rune(t.data[0]))
	default:
		return false
	}
}

// skipToFunctionClose returns the index of the token that closes the function
// or group opened at index i, so the caller resumes just after it.
func skipToFunctionClose(toks []lexToken, i int) int {
	depth := 1 // the FunctionToken at i already opened one level

	for j := i + 1; j < len(toks); j++ {
		switch toks[j].tt {
		case css.FunctionToken, css.LeftParenthesisToken:
			depth++
		case css.RightParenthesisToken:
			depth--
			if depth == 0 {
				return j
			}
		}
	}

	return i
}

// isResourceURL reports whether a CSS string/ident value is a reference a
// browser could load: an absolute URL, a protocol-relative "//host" one, a
// root-relative ("/path") or dot-relative ("./x", "../x") path — which
// resolves against Velo's own origin inside the frame — or a scheme a browser
// treats as a resource source (data:, ftp:, file:, blob:, javascript:,
// vbscript:) or serves from the message (cid:). The caller CSS-decodes and
// normalizes the value first, so an escape or a leading control cannot hide the
// scheme. Backslashes are treated as slashes for the test, because the URL
// parser converts them for special URLs ("\\host" and "\/\/host" are
// "//host", review B3). A scheme followed by "//" is remote whatever it is.
//
// It deliberately does not treat every "scheme:" prefix as a URL: a
// presentational string such as content:"Note: hi" or font-family:"Foo:Bar"
// must survive, so a colon alone is not a URL.
func isResourceURL(s string) bool {
	s = strings.TrimSpace(normalizeURLValue(s))
	if s == "" {
		return false
	}

	// The URL parser treats backslashes as slashes for special URLs; folding
	// them here makes the prefix tests match what the browser resolves.
	norm := strings.ReplaceAll(s, "\\", "/")

	if strings.HasPrefix(norm, "/") {
		// Covers protocol-relative "//host", root-relative "/path" and,
		// combined with the checks below, the dot-relative forms.
		return true
	}

	if strings.HasPrefix(norm, "./") || strings.HasPrefix(norm, "../") {
		return true
	}

	i := strings.IndexByte(norm, ':')
	if i <= 0 {
		return false
	}

	scheme := strings.ToLower(norm[:i])
	if !isSchemeName(scheme) {
		return false
	}

	switch scheme {
	case "http", "https", "data", "ftp", "file", "blob", "javascript", "vbscript", "cid":
		return true
	}

	// An unknown scheme is still a network URL when it has an authority.
	return strings.HasPrefix(norm[i+1:], "//")
}

// normalizeURLValue applies the WHATWG URL parser's input normalization to a
// CSS-decoded string or ident value, so the scheme/authority test sees what a
// browser loads:
//   - every ASCII tab, LF, CR and FF is removed (the parser strips them
//     anywhere in its input);
//   - backslashes are folded to slashes (the parser converts them for special
//     URLs, so "\\host" and "\/\/host" are "//host");
//   - leading and trailing C0 controls (U+0000–U+001F) and DEL (U+007F), and
//     spaces, are trimmed (the parser trims C0 controls and spaces from the
//     ends).
//
// Without this an escape that decodes to a control or whitespace, a leading
// C0 control, or a backslash-as-slash — "h\9 ttp://…", a leading "\1 "
// (U+0001), a raw 0x01/0x1f, or "\\host/x" — hides the scheme from
// isResourceURL and the value is emitted verbatim, a live remote load (review
// B2/B3).
func normalizeURLValue(s string) string {
	var b strings.Builder

	b.Grow(len(s))

	for i := 0; i < len(s); i++ {
		switch c := s[i]; c {
		case '\t', '\n', '\r', '\f':
			// Stripped by the URL parser.
		case '\\':
			// The parser treats a backslash as a slash for special URLs.
			b.WriteByte('/')
		default:
			b.WriteByte(c)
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

// isURLTrimByte reports whether c is a space or C0 control (U+0000–U+0020) or
// DEL (U+007F), the characters the URL parser trims from its input ends.
func isURLTrimByte(c byte) bool {
	return c <= 0x20 || c == 0x7f
}

// isSchemeName reports whether s is a URL scheme name: a letter followed by
// letters, digits, '+', '-' or '.'.
func isSchemeName(s string) bool {
	if s == "" {
		return false
	}

	for i := 0; i < len(s); i++ {
		c := s[i]
		switch {
		case c >= 'a' && c <= 'z', c >= 'A' && c <= 'Z':
		case i > 0 && (c >= '0' && c <= '9' || c == '+' || c == '-' || c == '.'):
		default:
			return false
		}
	}

	return true
}

// unquoteCSS strips the quotes the CSS lexer keeps on a string token, so the
// escape decoder sees the bare value.
func unquoteCSS(s string) string {
	return strings.Trim(strings.TrimSpace(s), `"'`)
}

// appendURL rewrites one url(...) token (the lexer's consolidated form) into
// the output. The URL is CSS-decoded first so an escaped scheme
// (`url(h\74 tp://…)`) is seen by the resolver as the browser sees it; the same
// decoder the string/ident path uses, so one policy covers every url() form.
func appendURL(dst []byte, data []byte, hidden *int, ctx *cssContext) []byte {
	raw, ok := urlValue(data)
	if !ok {
		return dst
	}

	return appendResolvedURL(dst, normalizeURLValue(cssDecode(raw)), hidden, ctx)
}

// appendResolvedURL resolves one URL and appends url("…") when kept.
func appendResolvedURL(dst []byte, raw string, hidden *int, ctx *cssContext) []byte {
	url, isHidden, keep := ctx.resolve(raw)
	if isHidden {
		*hidden++
	}
	if !keep || url == "" {
		return dst
	}

	dst = append(dst, `url("`...)
	dst = append(dst, cssEscapeString(url)...)
	dst = append(dst, `")`...)

	return dst
}

// commitUnit appends a finished unit unless it carries "<", in which case the
// whole unit is dropped and its hidden count is not committed (the dropped
// resource never loads).
func commitUnit(out, unit []byte, hidden, unitHidden int) ([]byte, int) {
	if containsLT(unit) {
		return out, hidden
	}

	return append(out, unit...), hidden + unitHidden
}

// urlValue extracts the URL inside a url(...) token, stripping quotes and
// surrounding whitespace.
func urlValue(data []byte) (string, bool) {
	s := strings.TrimSpace(string(data))
	if len(s) < 5 || !strings.EqualFold(s[:4], "url(") || s[len(s)-1] != ')' {
		return "", false
	}

	inner := strings.TrimSpace(s[4 : len(s)-1])
	inner = strings.Trim(inner, `"'`)

	return inner, true
}

// effectiveAtName reconstructs an at-rule's name as the parser sees it after
// comments are stripped, so a comment-spliced '@im/**/port' or '@font/**/-face'
// is recognised by its effective name. The parser hands the fragments as
// consecutive tokens; the leading identifier run before any whitespace rebuilds
// the real name, and backslash escapes are decoded.
func effectiveAtName(name []byte, vals []css.Token) string {
	var b strings.Builder
	b.Write(name)

	for _, v := range vals {
		if v.TokenType != css.IdentToken {
			break
		}
		b.Write(v.Data)
	}

	return cssName([]byte(b.String()))
}

// cssName decodes a CSS identifier or at-keyword to lower case, undoing
// backslash escapes so 'beha\76 ior' is seen as "behavior" and '@\69 mport' as
// "@import".
func cssName(data []byte) string {
	return strings.ToLower(cssDecode(string(data)))
}

// cssFuncName decodes a function token's name (without the trailing "(").
func cssFuncName(data []byte) string {
	s := strings.TrimSuffix(string(data), "(")

	return strings.ToLower(cssDecode(s))
}

// cssDecode undoes CSS backslash escapes in an identifier: a backslash followed
// by 1–6 hex digits and an optional trailing space becomes that code point; a
// backslash before any other character yields that character literally.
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

		i++ // consume the backslash

		// A backslash followed by a newline is a line continuation: both the
		// backslash and the newline are removed. Failing to remove it would
		// leave a literal newline in the decoded value, which isResourceURL
		// might then decline while a browser still loads the joined URL.
		if i < len(s) && isNewline(s[i]) {
			if s[i] == '\r' && i+1 < len(s) && s[i+1] == '\n' {
				i += 2
			} else {
				i++
			}

			continue
		}

		// Up to six hex digits form a code point.
		j := i
		for j < len(s) && j-i < 6 && isHex(s[j]) {
			j++
		}

		if j > i {
			cp, err := strconv.ParseInt(s[i:j], 16, 32)
			if err == nil && cp > 0 {
				b.WriteRune(rune(cp))
			}
			i = j
			// A single trailing whitespace after a hex escape is consumed.
			if i < len(s) && isCSSWhitespace(s[i]) {
				i++
			}
			continue
		}

		// A backslash before a non-hex character is that character literally.
		b.WriteByte(s[i])
		i++
	}

	return b.String()
}

// isHex reports whether c is a hexadecimal digit.
func isHex(c byte) bool {
	return c >= '0' && c <= '9' || c >= 'a' && c <= 'f' || c >= 'A' && c <= 'F'
}

// isNewline reports whether c is a CSS newline (LF, CR or FF), the characters a
// backslash-newline line continuation removes.
func isNewline(c byte) bool {
	return c == '\n' || c == '\r' || c == '\f'
}

// isCSSWhitespace reports whether c is CSS whitespace, one of which a hex
// escape consumes when it terminates the escape.
func isCSSWhitespace(c byte) bool {
	return c == ' ' || c == '\t' || c == '\n' || c == '\r' || c == '\f'
}

// cssEscapeString escapes the characters that would end a CSS string or the
// containing <style> element. Quotes and backslashes are backslash-escaped;
// angle brackets and newlines are dropped (a resolver URL never needs them).
func cssEscapeString(s string) string {
	var b strings.Builder
	b.Grow(len(s))

	for _, r := range s {
		switch r {
		case '"', '\\':
			b.WriteByte('\\')
			b.WriteRune(r)
		case '<', '>', '\n', '\r':
			// Drop: keeps the <style> body a single line of safe text.
		default:
			b.WriteRune(r)
		}
	}

	return b.String()
}

// isDropDeclaration reports whether a declaration's property name marks an
// unsafe property (behavior, -moz-binding) that must be removed.
func isDropDeclaration(name string) bool {
	switch name {
	case "behavior", "-moz-binding":
		return true
	default:
		return false
	}
}

// isDropAtRule reports whether a statement at-rule is dropped (@import).
func isDropAtRule(name string) bool {
	return name == "@import"
}

// isDropAtRuleBlock reports whether a block at-rule is dropped wholesale.
func isDropAtRuleBlock(name string) bool {
	switch name {
	case "@font-face", "@import":
		return true
	default:
		return false
	}
}

// containsLT reports whether b contains a '<', the character that would let
// retained CSS close the <style> element early.
func containsLT(b []byte) bool {
	for _, c := range b {
		if c == '<' {
			return true
		}
	}

	return false
}
