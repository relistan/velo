package rendertest

import (
	"strings"
	"testing"
)

// TestCheckSafeSeesStringFormCSSURLs proves the oracle bites on the escaped and
// string-form resource URLs a url()-only scan is blind to (review B1): a
// remote URL hidden behind a CSS escape inside image-set(), cross-fade(), a
// custom-property string, or a style= attribute must be flagged unless it is
// the resolver's proxy.
func TestCheckSafeSeesStringFormCSSURLs(t *testing.T) {
	t.Parallel()

	proxyOK := func(v string) bool {
		return strings.HasPrefix(v, "/api/img?u=")
	}

	leaks := []string{
		`<style>p{background-image:image-set("h\74 tp://evil.example/p.gif" 1x)}</style>`,
		`<style>p{background-image:cross-fade("h\74 tp://evil.example/p.gif",50%)}</style>`,
		`<style>p{--u:"h\74 tp://evil.example/p.gif";background-image:image-set(var(--u) 1x)}</style>`,
		`<p style="background-image:image-set('h\74 tp://evil.example/p.gif' 1x)">x</p>`,
		`<style>p{background-image:image-set("\2f \2f evil.example/p.gif" 1x)}</style>`,
		`<style>p{background-image:image-set("data:image/svg+xml;base64,AA" 1x)}</style>`,
		`<p style="background:url(http://evil.example/x)">x</p>`,
		// Whitespace-escape and continuation shapes the oracle used to miss (B2).
		`<style>p{background-image:image-set("h\9 ttp://evil.example/p.gif" 1x)}</style>`,
		`<style>p{background-image:image-set("h\a ttp://evil.example/p.gif" 1x)}</style>`,
		`<style>p{background-image:image-set("h\d ttp://evil.example/p.gif" 1x)}</style>`,
		"<style>p{background-image:image-set(\"h\tttp://evil.example/p.gif\" 1x)}</style>",
		"<style>p{background-image:cross-fade(\"h\\\nttp://evil.example/p.gif\",50%)}</style>",
		`<p style="background-image:image-set('h\9 ttp://evil.example/p.gif' 1x)">x</p>`,
		`<style>p{background-image:image-set("\2f \9 \2f evil.example/p.gif" 1x)}</style>`,
		// Leading C0 controls, relative paths and backslash-as-slash in a
		// resource position the URL parser normalizes into a live load (B3).
		`<style>p{background-image:image-set("\1 http://evil.example/p.gif" 1x)}</style>`,
		"<style>p{background-image:image-set(\"\x01http://evil.example/p.gif\" 1x)}</style>",
		`<p style="background-image:image-set('\1 http://evil.example/p.gif' 1x)">x</p>`,
		`<style>p{--u:"\1 http://evil.example/p.gif";background-image:image-set(var(--u) 1x)}</style>`,
		`<style>p{background-image:image-set("/same-origin.gif" 1x)}</style>`,
		`<style>p{background-image:image-set("../../up.gif" 1x)}</style>`,
		`<style>p{background-image:image-set("\\evil.example/p.gif" 1x)}</style>`,
		`<style>p{background-image:image-set("\/\/evil.example/p.gif" 1x)}</style>`,
		// A bare relative filename in a resource function is a load too.
		`<style>p{background-image:image-set("plain.gif" 1x)}</style>`,
		// A bare relative or traversal URL laundered through a custom property
		// and var() into a resource position is the same load (B4).
		`<style>p{--a:"e2e-var-bare.gif";background-image:image-set(var(--a) 1x)}</style>`,
		`<style>q{--b:"x/../e2e-var-trav.gif";background-image:image-set(var(--b) 1x)}</style>`,
		`<style>--u:"api/threads";p{background-image:image-set(var(--u) 1x)}</style>`,
		`<p style="--u:'plain.gif';background-image:image-set(var(--u) 1x)">x</p>`,
		`<style>r{--c:"e2e-cross.gif";background:cross-fade(var(--c),50%)}</style>`,
		`<style>:root{--u:"rootbare.gif"}p{background-image:image-set(var(--u) 1x)}</style>`,
		`<style>p{background-image:image-set(var(--missing, "fallbackbare.gif") 1x)}</style>`,
		`<style>p{--u:"http://evil.example/x.gif";background-image:image-set(var(--u) 1x)}</style>`,
		// A resource function carried inside a custom property and fed to a
		// plain use site, a pure indirection chain, a nested fallback and a
		// use-site fallback all launder a bare relative URL (B4 residual).
		`<style>p{--a:image-set(var(--y) 1x);--y:"indirect.gif";background:var(--a)}</style>`,
		`<style>p{--x:var(--y);--y:image-set(var(--z) 1x);--z:"chain.gif";background:var(--x)}</style>`,
		`<style>p{--x:image-set(var(--a,var(--b,"nestedfb.gif")) 1x);background:var(--x)}</style>`,
		`<style>p{--y:"usefb.gif";background:var(--missing,image-set(var(--y) 1x))}</style>`,
		`<style>p{--c:cross-fade(var(--y),50%);--y:"cfi.gif";background:var(--c)}</style>`,
		`<style>p{--s:src(var(--y));--y:"srci.gif";background:var(--s)}</style>`,
		// An escaped resource-function name must be decoded before matching, so
		// the oracle is not blind to `\69 mage-set(` or `image\-set(` (B4).
		`<style>p{--y:"esc.gif";background:\69 mage-set(var(--y) 1x)}</style>`,
		`<style>p{--y:"esc2.gif";background:image\-set(var(--y) 1x)}</style>`,
		// A chain deep enough to exceed the recursion bound, left live in a
		// resource position by the pre-fix fail-open bound, is a bare relative
		// load (review B5). The oracle must flag it so a regression cannot pass.
		`<style>p{--v0:var(--v1);--v1:var(--v2);--v2:var(--v3);--v3:var(--v4);--v4:var(--v5);--v5:var(--v6);--v6:var(--v7);--v7:var(--v8);--v8:var(--v9);--v9:"deep.gif";background-image:image-set(var(--v9) 1x)}</style>`,
	}

	for _, leak := range leaks {
		if bad := CheckSafe(leak, proxyOK); len(bad) == 0 {
			t.Errorf("CheckSafe did not flag escaped/string-form leak: %s", leak)
		}
	}

	// Proxied forms and harmless presentational strings are not flagged.
	safe := []string{
		`<style>p{background-image:image-set(url("/api/img?u=http://evil.example/p.gif") 1x)}</style>`,
		`<p style="background-image:url('/api/img?u=http://evil.example/p.gif')">x</p>`,
		`<style>p{content:"Note: hello";font-family:"Foo:Bar"}</style>`,
		// A benign non-resource custom property used for presentation is safe.
		`<style>p{--c:#f00;color:var(--c)}</style>`,
		`<style>p{--t:"hello";content:var(--t)}</style>`,
		`<style>p{--u:"/api/img?u=http://e/1.gif";background-image:image-set(var(--u) 1x)}</style>`,
		// A dead, unused custom property that is not a load is still safe.
		`<style>p{--accent:#369;color:var(--accent);--g:linear-gradient(var(--a),var(--b))}</style>`,
	}
	for _, ok := range safe {
		if bad := CheckSafe(ok, proxyOK); len(bad) != 0 {
			t.Errorf("CheckSafe flagged a safe fragment %s: %v", ok, bad)
		}
	}
}

// TestCSSResourceValues proves the CSS resource scanner finds the URL values a
// browser would load — url() arguments and strings inside a resource function —
// decodes escapes and normalizes controls, and ignores presentational strings
// outside such a function.
func TestCSSResourceValues(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		`image-set("h\74 tp://evil.example/p.gif" 1x)`:    "http://evil.example/p.gif",
		`image-set("h\9 ttp://evil.example/p.gif" 1x)`:    "http://evil.example/p.gif",
		"image-set(\"h\\\nttp://evil.example/p.gif\" 1x)": "http://evil.example/p.gif",
		`image-set("\1 http://evil.example/p.gif" 1x)`:    "http://evil.example/p.gif",
		`image-set("/same-origin.gif" 1x)`:                "/same-origin.gif",
		`cross-fade("https://evil.example/p.gif", 50%)`:   "https://evil.example/p.gif",
		`url(http://evil.example/p.gif)`:                  "http://evil.example/p.gif",
	}

	for in, want := range cases {
		got := cssResourceValues(in, nil)
		found := false

		for _, v := range got {
			if v.val == want {
				found = true
			}
		}

		if !found {
			t.Errorf("cssResourceValues(%q) = %+v, want to contain %q", in, got, want)
		}
	}

	// A quoted string that is not in a resource-loading position is still
	// extracted (so a URL-shaped custom property is caught), but flagged as not
	// a load, so a presentational string is not a leak.
	for _, v := range cssResourceValues(`content:"Note: hello"`, nil) {
		if v.load {
			t.Errorf("presentational string marked as a load: %q", v.val)
		}
	}
}

// TestCSSCustomProps proves the oracle collects custom-property declarations
// from <style> and style= text and resolves a var() reference to the value a
// browser would substitute, so a laundered relative/traversal URL is flagged
// even though the declaration itself is inert (review B4).
func TestCSSCustomProps(t *testing.T) {
	t.Parallel()

	decls := cssCustomProps(`p{--a:"e2e-var-bare.gif";--b:'x/../trav.gif';--c:url(http://e/x.gif)}`)
	cases := map[string]string{
		"--a": "e2e-var-bare.gif",
		"--b": "x/../trav.gif",
		"--c": "url(http://e/x.gif)",
	}

	for name, want := range cases {
		if got := decls[name]; got != want {
			t.Errorf("cssCustomProps[%q] = %q, want %q", name, got, want)
		}
	}

	// A var() in a resource position resolves to the declaration; a missing name
	// uses the fallback.
	if v, ok := resolveVarRef("--a", decls); !ok || v != "e2e-var-bare.gif" {
		t.Errorf("resolveVarRef(--a) = %q, %v", v, ok)
	}

	if v, ok := resolveVarRef(`--missing, "fallback.gif"`, decls); !ok || v != "fallback.gif" {
		t.Errorf("resolveVarRef(fallback) = %q, %v", v, ok)
	}

	// A var() outside a resource position is not a load and must not be flagged.
	if bad := CheckSafe(`<style>p{--c:#f00;color:var(--c)}</style>`, nil); len(bad) != 0 {
		t.Errorf("benign color:var(--c) flagged: %v", bad)
	}
}
