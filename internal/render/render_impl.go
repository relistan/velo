package render

import (
	"strings"
)

// Render parses one raw RFC 5322 message and returns a safe HTML fragment
// (SPEC §13). See Options, Result and the package documentation for the
// contract.
func Render(raw []byte, opts Options) (Result, error) {
	if opts.Resolver == nil {
		return Result{}, ErrNoResolver{}
	}

	part, ok, err := pickPart(raw)
	if err != nil {
		return Result{}, err
	}

	if !ok {
		// No text part: render an empty body so an attachment-only message
		// still opens. Kind follows the message's nature (HTML if it had any
		// HTML part, else plain); with no part it is plain.
		return Result{HTML: "", Kind: KindPlain}, nil
	}

	resolve := resolverFunc(opts.Resolver)

	if !part.html {
		text := decodeText(part.body)
		converted := plainToHTML(text, part.flowed)

		rew, rerr := rewrite(converted, resolve)
		if rerr != nil {
			return Result{}, rerr
		}

		return Result{
			HTML:         rew.html,
			Kind:         KindPlain,
			HiddenImages: rew.hidden,
			HasQuotes:    rew.hasQuote,
		}, nil
	}

	return renderHTML(decodeText(part.body), resolve)
}

// renderHTML runs the HTML pipeline: CSS extraction/rewrite, the bluemonday
// allowlist, CSS reinsertion, then the rewrite/quote pass.
func renderHTML(source string, resolve urlResolver) (Result, error) {
	// Step 1: pull the <style> blocks and style= attributes out of the
	// source, sanitizing the CSS before bluemonday would delete it.
	extracted, stylesheet, hidden := extractStyles(source, resolve)

	// Step 2: the allowlist pass. bluemonday drops <style>, its text, and
	// everything SPEC §13.2 forbids; style= values survive verbatim (already
	// sanitized).
	clean := mailPolicy().Sanitize(extracted)

	// Step 3: reinsert the sanitized CSS as one <style> element. Retained CSS
	// must contain no "<" — the invariant the final parse relies on.
	clean, err := reinsertCSS(clean, stylesheet)
	if err != nil {
		return Result{}, err
	}

	// Step 4: resolve resource references, add target/rel to links, wrap
	// quoted history.
	rew, rerr := rewrite(clean, resolve)
	if rerr != nil {
		return Result{}, rerr
	}

	return Result{
		HTML:         rew.html,
		Kind:         KindHTML,
		HiddenImages: hidden + rew.hidden,
		HasQuotes:    rew.hasQuote,
	}, nil
}

// reinsertCSS prepends the sanitized stylesheet to the allowlisted HTML as one
// <style> element. It errors rather than emit HTML if the retained CSS carries
// a "<", which would close the <style> element early and expose the trailing
// markup outside every guarantee. The CSS pass already drops such tokens, so
// this is the last line of defence, not the primary one.
func reinsertCSS(clean, stylesheet string) (string, error) {
	if stylesheet == "" {
		return clean, nil
	}

	if containsLT([]byte(stylesheet)) {
		return "", errInvariant{what: "retained CSS contains '<'"}
	}

	return `<style>` + stylesheet + `</style>` + clean, nil
}

// resolverFunc adapts a LinkResolver into the internal urlResolver. It decides
// per reference: cid: goes to PartURL, http(s) to RemoteImage, and other
// schemes and relative/data URLs are removed and counted as hidden. The raw
// value is normalized the way the URL parser does first (controls/whitespace
// stripped, backslashes folded to slashes), so an input a browser would load is
// classified by its real scheme rather than its literal bytes.
func resolverFunc(r LinkResolver) urlResolver {
	return func(raw string) (string, bool, bool) {
		ref := strings.TrimSpace(normalizeURLValue(raw))
		if ref == "" {
			return "", true, false
		}

		scheme := urlScheme(ref)

		switch scheme {
		case "cid":
			id := strings.TrimPrefix(ref[len(scheme)+1:], "//")
			if u, ok := r.PartURL(id); ok && u != "" {
				return u, false, true
			}
			return "", true, false
		case "http", "https":
			if u, ok := r.RemoteImage(ref); ok && u != "" {
				return u, false, true
			}
			return "", true, false
		default:
			// data:, javascript:, protocol-relative, relative and anything
			// else: a resource reference that must not load. Counted hidden.
			return "", true, false
		}
	}
}

// urlScheme returns the lower-cased scheme of raw, or "" when it has none or
// is protocol-relative/relative.
func urlScheme(raw string) string {
	if strings.HasPrefix(raw, "//") {
		return ""
	}

	idx := strings.IndexByte(raw, ':')
	if idx <= 0 {
		return ""
	}

	// A scheme is [a-z][a-z0-9+.-]* before the colon; anything else (a colon
	// deeper in a path or an @ in an email) is not a scheme here.
	scheme := raw[:idx]
	for i, r := range scheme {
		switch {
		case r >= 'a' && r <= 'z', r >= 'A' && r <= 'Z':
		case i > 0 && (r >= '0' && r <= '9' || r == '+' || r == '.' || r == '-'):
		default:
			return ""
		}
	}

	return strings.ToLower(scheme)
}
