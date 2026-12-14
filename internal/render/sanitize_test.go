package render_test

import (
	"fmt"
	"strings"
	"testing"

	"velo/internal/render"
	"velo/internal/render/rendertest"
)

// assertSafe runs the output oracle on a rendered result. A resource URL is
// allowed when it is the fake resolver's proxy or part path (which embeds the
// original URL as a query value).
func assertSafe(t *testing.T, out render.Result) {
	t.Helper()

	proxyOK := func(v string) bool {
		return strings.HasPrefix(v, "/api/img?u=") || strings.HasPrefix(v, "/api/messages/1/parts/")
	}

	if bad := rendertest.CheckSafe(out.HTML, proxyOK); len(bad) > 0 {
		t.Fatalf("unsafe output: %v\n%s", bad, out.HTML)
	}

	if err := rendertest.CheckCSSInvariant(out.HTML); err != nil {
		t.Fatalf("css invariant: %v\n%s", err, out.HTML)
	}
}

// assertNoDirectURL asserts no resource attribute or CSS url() points straight
// at a remote URL — every resource reference must be the resolver's proxy.
func assertNoDirectURL(t *testing.T, html string) {
	t.Helper()

	for _, bad := range []string{
		`url("http`, `url('http`, "url(http",
		`src="http`, "src='http", "src=http",
		`background="http`, "background='http",
	} {
		if strings.Contains(strings.ToLower(html), bad) {
			t.Errorf("direct remote resource %q in %q", bad, html)
		}
	}
}

// TestSanitizeDropsScripts proves scripts, event handlers and forbidden
// elements and schemes are gone (SPEC §13.2).
func TestSanitizeDropsScripts(t *testing.T) {
	t.Parallel()

	body := `<script>alert(1)</script><img src=x onerror=alert(2)>` +
		`<iframe src="http://e/"></iframe><object data="x"></object>` +
		`<form action="/x"><input></form><base href="http://e/"><meta http-equiv="refresh">` +
		`<svg onload="alert(3)"></svg><a href="javascript:alert(4)">x</a>`

	out := renderOK(t, htmlMessage(body, ""), &fakeResolver{})
	assertSafe(t, out)

	for _, banned := range []string{"<script", "onerror", "onload", "<iframe", "<object", "<form", "<base", "<meta", "<svg", "javascript:"} {
		if strings.Contains(strings.ToLower(out.HTML), banned) {
			t.Errorf("HTML %q still contains %q", out.HTML, banned)
		}
	}
}

// TestCSSExfiltration proves <style> and style= are kept but sanitized:
// @import, @font-face, expression(), behavior, -moz-binding and javascript:
// url()s are removed, while safe properties survive (plan §2.2).
func TestCSSExfiltration(t *testing.T) {
	t.Parallel()

	body := `<style>
		@import url("http://evil/x.css");
		@font-face { font-family: x; src: url("http://evil/f.woff"); }
		a { behavior: url(#x); -moz-binding: url(y); width: expression(alert(1)); color: red; }
		td { background: url("http://evil/t.png"); }
	</style>` +
		`<table><tr><td style="background:url(http://evil/c.png);color:blue">cell</td></tr></table>`

	out := renderOK(t, htmlMessage(body, ""), &fakeResolver{})
	assertSafe(t, out)
	assertNoDirectURL(t, out.HTML)

	lower := strings.ToLower(out.HTML)

	for _, gone := range []string{"@import", "@font-face", "expression(", "behavior:", "-moz-binding"} {
		if strings.Contains(lower, gone) {
			t.Errorf("CSS %q still contains %q", out.HTML, gone)
		}
	}

	// Safe properties and the rewritten url() survive.
	if !strings.Contains(out.HTML, "color:red") && !strings.Contains(out.HTML, "color: red") {
		t.Errorf("safe property dropped: %q", out.HTML)
	}

	if !strings.Contains(out.HTML, `url("/api/img?u=http://evil/t.png")`) {
		t.Errorf("table background url not proxied: %q", out.HTML)
	}

	// The inline style= attribute renders with the double quotes
	// entity-escaped inside the attribute value (valid HTML).
	if !strings.Contains(out.HTML, `url(&#34;/api/img?u=http://evil/c.png&#34;)`) {
		t.Errorf("inline style url not proxied: %q", out.HTML)
	}
}

// TestCSSObfuscated covers escaped and comment-spliced forms that must not
// defeat matching: \62 ehavior, @im/**/port, and an escaped url() (plan §3).
func TestCSSObfuscated(t *testing.T) {
	t.Parallel()

	body := `<style>
		@im/**/port url("http://evil/x.css");
		a { \62 ehavior: url(#x); color: red; }
		p { background-image: \75 \72 \6C (http://evil/z.png); }
		big { content: image-set("http://evil/s.png" 1x); }
	</style>`

	out := renderOK(t, htmlMessage(body, ""), &fakeResolver{})
	assertSafe(t, out)
	assertNoDirectURL(t, out.HTML)

	lower := strings.ToLower(out.HTML)
	for _, gone := range []string{"@import", "behavior"} {
		if strings.Contains(lower, gone) {
			t.Errorf("obfuscated CSS %q still contains %q", out.HTML, gone)
		}
	}

	// The image-set() string URL and escaped url() are gone; only proxied
	// url() remains.
	if strings.Contains(out.HTML, `image-set("http`) {
		t.Errorf("image-set string URL survived: %q", out.HTML)
	}
}

// TestStyleCloseInvariant proves CSS that tries to close <style> early cannot
// emit unsanitized trailing markup (plan §2.2 hazard). The retained CSS carries
// no "<"; the trailing "<script>" is escaped as text.
func TestStyleCloseInvariant(t *testing.T) {
	t.Parallel()

	body := `<style>a{content:"</style><script>alert(1)</script>"}</style><p>after</p>`

	out := renderOK(t, htmlMessage(body, ""), &fakeResolver{})
	assertSafe(t, out)

	if strings.Contains(out.HTML, "<script") {
		t.Errorf("script survived style close: %q", out.HTML)
	}

	if !strings.Contains(out.HTML, "after") {
		t.Errorf("content after style lost: %q", out.HTML)
	}
}

// TestQuotes proves gmail_quote and blockquote[type=cite] become the stable
// velo-quote marker and HasQuotes is set (plan §2.4).
func TestQuotes(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		body string
	}{
		{name: "gmail_quote", body: `<div>reply</div><div class="gmail_quote">old</div>`},
		{name: "blockquote_cite", body: `<p>reply</p><blockquote type="cite">old</blockquote>`},
		{name: "plain_blockquote", body: `<p>reply</p><blockquote>old</blockquote>`},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			out := renderOK(t, htmlMessage(tc.body, ""), &fakeResolver{})
			assertSafe(t, out)

			if !out.HasQuotes {
				t.Errorf("HasQuotes = false, want true; %q", out.HTML)
			}

			if !strings.Contains(out.HTML, `class="velo-quote"`) {
				t.Errorf("quote marker missing: %q", out.HTML)
			}
		})
	}

	// A non-quote div with a plain class keeps no class and is not wrapped.
	plain := renderOK(t, htmlMessage(`<div class="not-a-quote">x</div>`, ""), &fakeResolver{})
	if plain.HasQuotes {
		t.Errorf("HasQuotes = true for a non-quote div: %q", plain.HTML)
	}

	if strings.Contains(plain.HTML, "not-a-quote") {
		t.Errorf("arbitrary class survived: %q", plain.HTML)
	}
}

// TestLinksKeepTargetRel proves kept a[href] links are real URLs with
// target/rel, and the resolver is never asked about navigation (plan §2.3).
func TestLinksKeepTargetRel(t *testing.T) {
	t.Parallel()

	res := &fakeResolver{}
	body := `<a href="http://example.com/x">go</a><a href="mailto:a@b">m</a>` +
		`<a href="/relative">r</a><a href="http://e/" target="_self" rel="opener">t</a>`

	out := renderOK(t, htmlMessage(body, ""), res)
	assertSafe(t, out)

	if len(res.imageCalls) != 0 {
		t.Errorf("resolver asked about navigation links: %v", res.imageCalls)
	}

	for _, want := range []string{
		`href="http://example.com/x"`, `target="_blank"`, `rel="noopener noreferrer"`,
		`href="mailto:a@b"`, `href="http://e/"`,
	} {
		if !strings.Contains(out.HTML, want) {
			t.Errorf("HTML %q missing %q", out.HTML, want)
		}
	}

	if strings.Contains(out.HTML, `/relative`) {
		t.Errorf("relative link survived: %q", out.HTML)
	}

	if strings.Contains(out.HTML, `target="_self"`) || strings.Contains(out.HTML, `rel="opener"`) {
		t.Errorf("sender target/rel survived: %q", out.HTML)
	}
}

// TestHiddenImages proves HiddenImages counts declined resource references and
// the resolver is asked for cid: and http(s) images (plan §2.3).
func TestHiddenImages(t *testing.T) {
	t.Parallel()

	hide := &fakeResolver{hideImages: true}
	body := `<img src="http://e/a.png"><img src="https://e/b.png">` +
		`<table background="http://e/c.png"><tr><td>t</td></tr></table>` +
		`<img src="data:image/png;base64,AA"><img src="cid:part1@x">`

	out := renderOK(t, htmlMessage(body, ""), hide)
	assertSafe(t, out)

	// Three remote images (two img + one background) are hidden; the cid:
	// resolves (PartURL is not hidden) and the data: URL is stripped by the
	// allowlist before the resolver sees it, so it is not counted.
	if out.HiddenImages != 3 {
		t.Errorf("HiddenImages = %d, want 3; %q", out.HiddenImages, out.HTML)
	}

	if len(hide.partCalls) != 1 || hide.partCalls[0] != "part1@x" {
		t.Errorf("partCalls = %v, want [part1@x]", hide.partCalls)
	}

	if len(hide.imageCalls) != 3 {
		t.Errorf("imageCalls = %v, want 3", hide.imageCalls)
	}
}

// TestHiddenParts proves a declined cid: reference is removed and counted.
func TestHiddenParts(t *testing.T) {
	t.Parallel()

	res := &fakeResolver{hideParts: true}
	out := renderOK(t, htmlMessage(`<img src="cid:gone@x">`, ""), res)
	assertSafe(t, out)

	if out.HiddenImages != 1 {
		t.Errorf("HiddenImages = %d, want 1", out.HiddenImages)
	}

	if strings.Contains(out.HTML, "gone@x") {
		t.Errorf("declined cid survived: %q", out.HTML)
	}
}

// TestBodyPresentationHoisted proves a body's page-level background is preserved
// (hoisted onto a wrapper div) and proxied like any resource reference, while a
// body event handler is never copied (plan §2.3).
func TestBodyPresentationHoisted(t *testing.T) {
	t.Parallel()

	res := &fakeResolver{}
	body := `<body background="http://e/b.png" bgcolor="#fff" onload="alert(1)"><p>y</p></body>`

	out := renderOK(t, htmlMessage(body, ""), res)
	assertSafe(t, out)
	assertNoDirectURL(t, out.HTML)

	if !strings.Contains(out.HTML, `background="/api/img?u=http://e/b.png"`) {
		t.Errorf("body background not hoisted/proxied: %q", out.HTML)
	}

	if !strings.Contains(out.HTML, `bgcolor="#fff"`) {
		t.Errorf("body bgcolor not hoisted: %q", out.HTML)
	}

	if strings.Contains(strings.ToLower(out.HTML), "onload") {
		t.Errorf("body event handler copied: %q", out.HTML)
	}
}

// TestFullDocument proves a full html/head/body document renders as its body
// content only, with head-side <style> captured and sanitized (plan §2.2).
func TestFullDocument(t *testing.T) {
	t.Parallel()

	body := `<html><head><style>body{background:url(http://e/bg.png)}</style></head>` +
		`<body><p onclick="alert(1)">x</p></body></html>`

	out := renderOK(t, htmlMessage(body, ""), &fakeResolver{})
	assertSafe(t, out)
	assertNoDirectURL(t, out.HTML)

	if strings.Contains(strings.ToLower(out.HTML), "<html") || strings.Contains(strings.ToLower(out.HTML), "<head") || strings.Contains(strings.ToLower(out.HTML), "<body") {
		t.Errorf("document wrappers survived: %q", out.HTML)
	}

	if !strings.Contains(out.HTML, `url("/api/img?u=http://e/bg.png")`) {
		t.Errorf("head style not captured: %q", out.HTML)
	}
}

// TestCSSStringURLBypass proves an escaped remote URL in a string-form image
// function cannot survive: image-set(), -webkit-image-set(), cross-fade(), a
// custom-property string, and an inline style= are all written back as the
// resolver's proxy (or removed and counted), never verbatim (review B1).
func TestCSSStringURLBypass(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		body     string
		hidden   int
		keepRes  bool // the resolver is asked (proxy returned) vs removed
		wantCall string
	}{
		{
			name:     "image_set_escaped_string",
			body:     `<style>p{background-image:image-set("h\74 tp://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "webkit_image_set",
			body:     `<style>p{background-image:-webkit-image-set("h\74 tp://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "cross_fade",
			body:     `<style>p{background-image:cross-fade("h\74 tp://evil.example/p.gif",50%)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "custom_property",
			body:     `<style>p{--u:"h\74 tp://evil.example/p.gif";background-image:image-set(var(--u) 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "inline_style",
			body:     `<p style="background-image:image-set('h\74 tp://evil.example/p.gif' 1x)">x</p>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:    "protocol_relative_removed",
			body:    `<style>p{background-image:image-set("\2f \2f evil.example/p.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			name:    "data_removed",
			body:    `<style>p{background-image:image-set("data:image/svg+xml;base64,AA" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			name:    "ftp_removed",
			body:    `<style>p{background-image:image-set("ftp://evil.example/x" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			name:    "blob_removed",
			body:    `<style>p{background-image:image-set("blob:https://evil.example/x" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			name:     "escaped_url_wrapper",
			body:     `<style>p{background-image:image-set(url("h\74 tp://evil.example/p.gif") 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "bare_escaped_ident",
			body:     `<style>p{background-image:image-set(h\74 tp://evil.example/p.gif 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			// A backslash escape that decodes to a tab is stripped by the URL
			// parser, so the browser loads http://…; the renderer must too
			// (review B2).
			name:     "tab_escape_string",
			body:     `<style>p{background-image:image-set("h\9 ttp://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "lf_escape_string",
			body:     `<style>p{background-image:image-set("h\a ttp://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "cr_escape_string",
			body:     `<style>p{background-image:image-set("h\d ttp://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "raw_tab_string",
			body:     "<style>p{background-image:image-set(\"h\tttp://evil.example/p.gif\" 1x)}</style>",
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			// A backslash-newline is a CSS line continuation: both characters
			// are removed, yielding a live http:// URL (review B2).
			name:     "line_continuation_string",
			body:     "<style>p{background-image:image-set(\"h\\\nttp://evil.example/p.gif\" 1x)}</style>",
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "tab_escape_url_wrapper",
			body:     `<style>p{background-image:image-set(url("h\9 ttp://evil.example/p.gif") 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "tab_escape_cross_fade",
			body:     `<style>p{background-image:cross-fade("h\9 ttp://evil.example/p.gif",50%)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "tab_escape_custom_property",
			body:     `<style>p{--u:"h\9 ttp://evil.example/p.gif";background-image:image-set(var(--u) 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "tab_escape_inline_style",
			body:     `<p style="background-image:image-set('h\9 ttp://evil.example/p.gif' 1x)">x</p>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:    "tab_escape_protocol_relative_removed",
			body:    `<style>p{background-image:image-set("\2f \9 \2f evil.example/p.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			// A leading C0 control (CSS `\1 ` -> U+0001) is stripped by the URL
			// parser, so the browser loads http://… and the renderer must too
			// (review B3).
			name:     "leading_c0_escape_string",
			body:     `<style>p{background-image:image-set("\1 http://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "leading_raw_c0_string",
			body:     "<style>p{background-image:image-set(\"\x01http://evil.example/p.gif\" 1x)}</style>",
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "leading_del_escape_string",
			body:     `<style>p{background-image:image-set("\7f http://evil.example/p.gif" 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "leading_c0_inline_style",
			body:     `<p style="background-image:image-set('\1 http://evil.example/p.gif' 1x)">x</p>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			name:     "leading_c0_custom_property",
			body:     `<style>p{--u:"\1 http://evil.example/p.gif";background-image:image-set(var(--u) 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/p.gif",
		},
		{
			// A root-relative string URL resolves against Velo's own origin
			// inside the frame; it must be removed and counted (review B3).
			name:    "relative_same_origin_removed",
			body:    `<style>p{background-image:image-set("/same-origin.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			name:    "dotdot_relative_removed",
			body:    `<style>p{background-image:image-set("../../same-origin.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			// The URL parser treats backslashes as slashes, so this is
			// //evil.example; it must be removed and counted (review B3).
			name:    "backslash_protocol_relative_removed",
			body:    `<style>p{background-image:image-set("\\evil.example/p.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			name:    "backslash_slash_protocol_relative_removed",
			body:    `<style>p{background-image:image-set("\/\/evil.example/p.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
		{
			// A bare relative filename inside a resource function is a load
			// against Velo's origin; it must be removed and counted.
			name:    "bare_relative_filename_removed",
			body:    `<style>p{background-image:image-set("plain.gif" 1x)}</style>`,
			hidden:  1,
			keepRes: false,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res := &fakeResolver{}
			out := renderOK(t, htmlMessage(tc.body, ""), res)
			assertSafe(t, out)

			if below := strings.ToLower(out.HTML); strings.Contains(below, "evil.example") &&
				!strings.Contains(below, "/api/img?u=") {
				t.Fatalf("escaped string URL leaked: %q", out.HTML)
			}

			if out.HiddenImages != tc.hidden {
				t.Errorf("HiddenImages = %d, want %d; %q", out.HiddenImages, tc.hidden, out.HTML)
			}

			if tc.keepRes {
				if len(res.imageCalls) != 1 || res.imageCalls[0] != tc.wantCall {
					t.Errorf("imageCalls = %v, want [%s]", res.imageCalls, tc.wantCall)
				}
			} else if len(res.imageCalls) != 0 {
				t.Errorf("resolver asked about a removed URL: %v", res.imageCalls)
			}
		})
	}

	// A harmless presentational string keeps its scheme-looking text (a colon
	// is not a URL) and is not proxied.
	benign := renderOK(t, htmlMessage(`<style>p{content:"Note: hello";font-family:"Foo:Bar"}</style>`, ""), &fakeResolver{})
	if strings.Contains(benign.HTML, "/api/img?u=") {
		t.Errorf("benign content string was treated as a URL: %q", benign.HTML)
	}

	if !strings.Contains(benign.HTML, `content:"Note: hello"`) {
		t.Errorf("benign content string was dropped: %q", benign.HTML)
	}
}

// TestCSSVarLaundering proves a bare relative or traversal URL laundered through
// a CSS custom property and a var() reference cannot survive: the same value
// removed and counted when written directly (image-set("x.gif")) must be removed
// and counted when it reaches the resource position via var() (review B4). A
// remote value behind a custom property is proxied, and a benign non-resource
// custom property is left untouched.
func TestCSSVarLaundering(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		body     string
		hidden   int
		keepRes  bool
		wantCall string
	}{
		{
			// A bare relative filename, laundered through a custom property, is
			// the same same-origin load as image-set("x.gif").
			name:   "bare_relative_via_var",
			body:   `<style>p{--a:"e2e-var-bare.gif";background-image:image-set(var(--a) 1x)}</style>`,
			hidden: 1,
		},
		{
			name:   "dotdot_traversal_via_var",
			body:   `<style>q{--b:"x/../e2e-var-trav.gif";background-image:image-set(var(--b) 1x)}</style>`,
			hidden: 1,
		},
		{
			name:   "root_relative_via_var",
			body:   `<style>--u:"api/threads";p{background-image:image-set(var(--u) 1x)}</style>`,
			hidden: 1,
		},
		{
			name:   "inline_style_via_var",
			body:   `<p style="--u:'plain.gif';background-image:image-set(var(--u) 1x)">x</p>`,
			hidden: 1,
		},
		{
			name:   "cross_fade_via_var",
			body:   `<style>r{--c:"e2e-cross.gif";background:cross-fade(var(--c),50%)}</style>`,
			hidden: 1,
		},
		{
			name:   "src_via_var",
			body:   `<style>r{--c:"e2e-src.gif";src:src(var(--c))}</style>`,
			hidden: 1,
		},
		{
			name:   "root_declaration_via_var",
			body:   `<style>:root{--u:"rootbare.gif"}p{background-image:image-set(var(--u) 1x)}</style>`,
			hidden: 1,
		},
		{
			name:   "fallback_via_var",
			body:   `<style>p{background-image:image-set(var(--missing, "fallbackbare.gif") 1x)}</style>`,
			hidden: 1,
		},
		{
			// A remote URL behind a custom property and var() is proxied, not
			// dropped, so a legitimate CSS background still renders.
			name:     "remote_via_var_proxied",
			body:     `<style>p{--x:"http://evil.example/e.gif";background-image:image-set(var(--x) 1x)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/e.gif",
		},
		{
			// A url()-valued custom property substituted into a resource
			// position is proxied there too.
			name:     "url_value_var_proxied",
			body:     `<style>p{--u:url(http://evil.example/x.gif);background:var(--u)}</style>`,
			keepRes:  true,
			wantCall: "http://evil.example/x.gif",
		},
		{
			// A resource function carried inside a custom property and fed to a
			// plain use site: the property is a substitution position at
			// declaration time, so the inner var() is force-routed and removed.
			name:   "resource_func_in_property_plain_use",
			body:   `<style>p{--a:image-set(var(--y) 1x);--y:"indirect.gif";background:var(--a)}</style>`,
			hidden: 1,
		},
		{
			// A pure indirection chain through two custom properties.
			name:   "pure_indirection_chain",
			body:   `<style>p{--x:var(--y);--y:image-set(var(--z) 1x);--z:"chain.gif";background:var(--x)}</style>`,
			hidden: 1,
		},
		{
			// A nested fallback inside the property resolves to a bare relative
			// filename and is removed.
			name:   "nested_fallback_in_property",
			body:   `<style>p{--x:image-set(var(--a,var(--b,"nestedfb.gif")) 1x);background:var(--x)}</style>`,
			hidden: 1,
		},
		{
			// A use-site fallback holding a resource function (not a
			// custom-property declaration) must still be force-routed.
			name:   "use_site_fallback_resource_func",
			body:   `<style>p{--y:"usefb.gif";background:var(--missing,image-set(var(--y) 1x))}</style>`,
			hidden: 1,
		},
		{
			// The same laundering with cross-fade in a non-resource-looking
			// property.
			name:   "cross_fade_in_property_plain_use",
			body:   `<style>p{--c:cross-fade(var(--y),50%);--y:"cfi.gif";background:var(--c)}</style>`,
			hidden: 1,
		},
		{
			// The same laundering with src() in a non-resource-looking property.
			name:   "src_in_property_plain_use",
			body:   `<style>p{--s:src(var(--y));--y:"srci.gif";background:var(--s)}</style>`,
			hidden: 1,
		},
		{
			// An escaped resource function name (\69 mage-set) must be decoded
			// and routed, not passed through as an unknown function.
			name:   "escaped_resource_func_name",
			body:   `<style>p{--y:"esc.gif";background:\69 mage-set(var(--y) 1x)}</style>`,
			hidden: 1,
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res := &fakeResolver{}
			out := renderOK(t, htmlMessage(tc.body, ""), res)
			assertSafe(t, out)

			if out.HiddenImages != tc.hidden {
				t.Errorf("HiddenImages = %d, want %d; %q", out.HiddenImages, tc.hidden, out.HTML)
			}

			if tc.keepRes {
				if len(res.imageCalls) == 0 || res.imageCalls[0] != tc.wantCall {
					t.Errorf("imageCalls = %v, want %q", res.imageCalls, tc.wantCall)
				}
			} else {
				if len(res.imageCalls) != 0 {
					t.Errorf("resolver asked about a removed URL: %v", res.imageCalls)
				}

				// The custom-property declaration itself is inert text (a bare
				// string is not a load); the guaranteed-safe outcome is that it
				// never reaches a resource-loading position. Check the emptied
				// resource function, and that no leak is wrapped in url().
				for _, leak := range []string{"e2e-var-bare", "e2e-var-trav", "api/threads", "plain.gif", "e2e-cross", "rootbare", "fallbackbare"} {
					for _, pos := range []string{`url("` + leak, `url('` + leak, `image-set("` + leak, `image-set('` + leak, `cross-fade("` + leak} {
						if strings.Contains(out.HTML, pos) {
							t.Errorf("relative custom-property URL %q survived in a resource position: %q", leak, out.HTML)
						}
					}
				}
			}
		})
	}

	// A benign non-resource custom property used for presentation survives and
	// is never treated as a URL.
	benign := renderOK(t, htmlMessage(`<style>p{--c:#f00;--t:"hello";color:var(--c);content:var(--t)}</style>`, ""), &fakeResolver{})
	assertSafe(t, benign)

	for _, want := range []string{"--c:#f00", "color:var(--c)", `--t:"hello"`, "content:var(--t)"} {
		if !strings.Contains(benign.HTML, want) {
			t.Errorf("benign custom property %q dropped: %q", want, benign.HTML)
		}
	}

	if benign.HiddenImages != 0 {
		t.Errorf("HiddenImages = %d for benign custom properties, want 0", benign.HiddenImages)
	}
}

// TestCSSVarDepthBound proves the custom-property recursion bound fails closed
// in a resource-loading position: a chain deep enough to exceed maxVarDepth must
// not leave a live var() the browser would resolve to a bare relative/traversal
// URL (review B5). It must be removed and counted, never emitted uncounted.
func TestCSSVarDepthBound(t *testing.T) {
	t.Parallel()

	// deepChain builds n indirection properties --v0:var(--v1); …; --vN:leaf and
	// feeds var(--v0) into image-set(), so a browser-substituted leaf would be a
	// same-origin load if the reference survived.
	deepChain := func(n int, leaf string) string {
		var b strings.Builder
		b.WriteString("<style>p{")

		for i := 0; i < n; i++ {
			fmt.Fprintf(&b, "--v%d:var(--v%d);", i, i+1)
		}

		fmt.Fprintf(&b, "--v%d:%s;background-image:image-set(var(--v0) 1x)}</style>", n, leaf)

		return b.String()
	}

	cases := []struct {
		name    string
		depth   int
		leaf    string
		remote  string // when set, the resolver must be asked once for this URL
		noLeaks []string
	}{
		{name: "bare_relative_10", depth: 10, leaf: `"deep.gif"`},
		{name: "bare_relative_12", depth: 12, leaf: `"deep12.gif"`},
		{name: "traversal_10", depth: 10, leaf: `"x/../trav.gif"`},
		{name: "remote_10", depth: 10, leaf: `"http://evil.example/deep.gif"`, remote: "http://evil.example/deep.gif"},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			res := &fakeResolver{}
			out := renderOK(t, htmlMessage(deepChain(tc.depth, tc.leaf), ""), res)
			assertSafe(t, out)

			if out.HiddenImages < 1 {
				t.Errorf("HiddenImages = %d, want >= 1 (the depth-bound reference is declined); %q",
					out.HiddenImages, out.HTML)
			}

			// No live var() must survive inside a resource-loading position, or
			// the browser would resolve the deep leaf at computed-value time.
			if strings.Contains(out.HTML, "image-set(var(") {
				t.Errorf("a live image-set(var(...)) survived past the depth bound: %q", out.HTML)
			}

			if tc.remote == "" {
				if len(res.imageCalls) != 0 {
					t.Errorf("resolver asked about a removed relative URL: %v", res.imageCalls)
				}
			} else {
				var count int

				for _, raw := range res.imageCalls {
					if raw == tc.remote {
						count++
					}
				}

				if count != 1 {
					t.Errorf("resolver asked %d times about %q, want once; calls = %v", count, tc.remote, res.imageCalls)
				}
			}
		})
	}

	// A benign deep chain in a plain, non-loading position is not a resource
	// reference and must survive for the browser to resolve.
	plain := deepChain(10, `"deep.gif"`)
	plain = strings.Replace(plain, "background-image:image-set(var(--v0) 1x)", "color:var(--v0)", 1)

	res := &fakeResolver{}
	out := renderOK(t, htmlMessage(plain, ""), res)
	assertSafe(t, out)

	if !strings.Contains(out.HTML, "color:var(--v0)") {
		t.Errorf("benign deep plain chain dropped: %q", out.HTML)
	}

	if out.HiddenImages != 0 {
		t.Errorf("HiddenImages = %d for a plain-position deep chain, want 0", out.HiddenImages)
	}
}

// TestCSSVarImportantSingleCount proves a custom property carrying !important
// is substituted without the priority keyword becoming a second routed value, so
// HiddenImages counts the one reference and the resource function is not
// corrupted (review: single count / no double route).
func TestCSSVarImportantSingleCount(t *testing.T) {
	t.Parallel()

	res := &fakeResolver{}
	out := renderOK(t, htmlMessage(`<style>p{--a:"imp.gif" !important;background-image:image-set(var(--a) 1x)}</style>`, ""), res)
	assertSafe(t, out)

	if out.HiddenImages != 1 {
		t.Errorf("HiddenImages = %d, want 1 (one declined reference); %q", out.HiddenImages, out.HTML)
	}

	if len(res.imageCalls) != 0 {
		t.Errorf("resolver asked about a removed relative URL: %v", res.imageCalls)
	}

	if strings.Contains(out.HTML, "image-set( !") {
		t.Errorf("!important leaked a stray '!' into the resource function: %q", out.HTML)
	}
}
