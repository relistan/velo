// Package render turns one raw RFC 5322 message into a safe HTML body
// fragment and reports what it chose, so the API can serve it inside a
// sandboxed iframe (SPEC §13) and the SPA can collapse quoted history.
//
// It is pure by design (SPEC §2): standard library plus the parser and
// sanitizer libraries named in SPEC §3. It does not import store, imapc,
// config or a clock, and it performs no I/O. The caller hands it the raw
// bytes; the caller owns fetching and storing them (§9.4, 016), the HTTP
// response and its CSP/iframe wrapper (016), and the image proxy's URLs and
// HMAC (017).
//
// # The pipeline (SPEC §13.2)
//
//  1. Parse the message with go-message, decoding charsets to UTF-8, and choose
//     the body part: the text/html alternative when present, otherwise
//     text/plain converted to HTML.
//  2. Sanitize CSS before the HTML allowlist pass, because bluemonday deletes
//     <style> and its text. <style> blocks and style= attribute values are
//     tokenized with the tdewolff CSS parser (never a regex): @import and
//     @font-face sources are dropped, expression(), behavior and -moz-binding
//     are dropped, and every url() — plus the bare string/ident URL forms
//     image-set()/src()/cross-fade()/custom-properties accept — is CSS-decoded,
//     normalized as the URL parser does (ASCII tab/LF/CR/FF stripped, leading
//     and trailing C0 controls and DEL trimmed, backslashes folded to slashes
//     for special URLs, a backslash-newline treated as a line continuation),
//     and rewritten through the caller's resolver or removed. Without that
//     normalization a scheme split by a whitespace escape (`h\9 ttp://…`), a
//     leading control (`\1 http://…`), or a backslash-as-slash host
//     (`\\host`) would load but escape the resolver. In a resource-loading
//     position (a url() argument or a direct string argument of image-set(),
//     -webkit-image-set(), cross-fade() or src()) even a relative filename is a
//     load against Velo's origin and is removed and counted, never emitted. A
//     var() reference in a resource position is substituted with the custom
//     property's declared value (recursively, with its fallback) and the result
//     is handled exactly the same way, so a URL laundered through a custom
//     property cannot slip past the resolver or the hidden count. A custom
//     property whose own value is a resource reference (a url() or a decoded
//     resource function such as image-set(var(--y) 1x), including an escaped
//     function name) is a substitution position at its declaration, so a
//     two-property indirection chain is closed there too; a var() used for
//     presentation (color:var(--accent)) is left untouched. The recursion bound
//     fails closed: a reference too deeply nested to resolve that still sits in
//     a resource-loading position is dropped and counted rather than emitted as
//     a live var() the browser would resolve to a same-origin load.
//  3. Run the explicit bluemonday allowlist (SPEC §13.2). Scripts, event
//     handlers, iframe/object/embed/form/base/meta/link, SVG, MathML and every
//     scheme other than http/https/mailto/cid are removed.
//  4. Reinsert the sanitized CSS as one <style> element and run the x/net/html
//     rewrite pass: resource references (img[src], background, CSS url()) have
//     already gone through the resolver; a[href] navigation links are
//     scheme-validated and gain target="_blank" rel="noopener noreferrer";
//     quoted history is wrapped in a stable marker the SPA collapses.
//
// # The URL seam (§13.3)
//
// Render never builds a URL. A single LinkResolver answers for it:
// cid: references go to PartURL (017 will serve /api/messages/{id}/parts/…),
// and remote http(s) images go to RemoteImage (the HMAC image proxy). A
// reference the resolver declines is removed and counted in
// Result.HiddenImages. Navigation links are deliberately not proxied — they
// stay real remote URLs so clicking one works, with target/rel added.
//
// # Why the CSS invariant matters
//
// The step-4 rewrite and quote passes do not sanitize. If retained CSS still
// contained "<" (as "</style", "<!--", comment-spliced or backslash-escaped),
// the final parse would close the <style> element early and emit unsanitized
// trailing markup. Retained CSS therefore contains no "<": the CSS pass drops
// any token run that carries one, and Render asserts the invariant rather than
// emit HTML that skipped a guarantee.
//
// # data: URLs
//
// SPEC §13.2 forbids every scheme but http/https/mailto/cid, and that wins
// over §13.4's img-src data: (which is for Velo's own frame, not sender
// content). Sender data: URLs are stripped from resource references and never
// counted as a remote image.
//
// # Error semantics
//
// Malformed messages must not take down the body endpoint: Render returns an
// error the caller maps to "can't display this message" and never a panic or a
// partial-but-unsanitized string. An unknown or missing charset is a
// renderable case, not an error: the declared charset is decoded through
// go-message, and an absent or undecodable one falls back to a bounded chardet
// sniff.
package render
