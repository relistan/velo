package render

import (
	"strings"
	"testing"
)

// passResolve keeps every URL and returns a fixed proxy path, counting hidden
// references. It is the internal urlResolver used to exercise the CSS stage
// directly.
func passResolve(raw string) (string, bool, bool) {
	return "/proxy/?u=" + raw, false, true
}

// TestReinsertCSSInvariant proves the last-line-of-defence guard refuses CSS
// carrying "<" rather than emit an element that could close <style> early
// (plan §2.2). This is the belt-and-braces check the CSS pass makes redundant;
// the test pins it so a future refactor cannot quietly remove it.
func TestReinsertCSSInvariant(t *testing.T) {
	t.Parallel()

	if _, err := reinsertCSS("<p>ok</p>", "a{content:'<script>'}"); err == nil {
		t.Fatal("reinsertCSS accepted CSS with '<', want error")
	}

	got, err := reinsertCSS("<p>ok</p>", "a{color:red}")
	if err != nil {
		t.Fatalf("reinsertCSS safe CSS: %v", err)
	}

	if !strings.HasPrefix(got, "<style>a{color:red}</style><p>ok</p>") {
		t.Errorf("reinsertCSS = %q", got)
	}
}

// TestSanitizeStylesheetStage proves the CSS stage itself drops the dangerous
// constructs and keeps safe ones, independent of the HTML pipeline.
func TestSanitizeStylesheetStage(t *testing.T) {
	t.Parallel()

	src := `@import url("http://e/x.css");
@font-face { font-family: x; src: url("http://e/f.woff"); }
@media screen { td { background: url("http://e/bg.png"); color: red; } }
a { behavior: url(#x); -moz-binding: url(y); width: expression(alert(1)); color: blue; }`

	res := sanitizeStylesheet(src, newCSSContext(passResolve))

	for _, gone := range []string{"@import", "@font-face", "behavior", "-moz-binding", "expression"} {
		if strings.Contains(strings.ToLower(res.css), gone) {
			t.Errorf("sanitizeStylesheet kept %q: %s", gone, res.css)
		}
	}

	if !strings.Contains(res.css, "color:red") || !strings.Contains(res.css, "color:blue") {
		t.Errorf("safe declarations dropped: %s", res.css)
	}

	if !strings.Contains(res.css, `url("/proxy/?u=http://e/bg.png")`) {
		t.Errorf("safe url() not rewritten: %s", res.css)
	}

	if containsLT([]byte(res.css)) {
		t.Errorf("sanitized CSS contains '<': %s", res.css)
	}

	if res.hidden != 0 {
		t.Errorf("hidden = %d, want 0 (resolver kept all)", res.hidden)
	}
}

// TestSanitizeInlineStyleStage proves a style= declaration list is sanitized
// and reports emptiness when nothing survives.
func TestSanitizeInlineStyleStage(t *testing.T) {
	t.Parallel()

	css, hidden, ok := sanitizeInlineStyle("background:url(http://e/p.png);behavior:url(#x)", newCSSContext(passResolve))
	if !ok {
		t.Fatal("inline style dropped entirely, want the background kept")
	}

	if strings.Contains(strings.ToLower(css), "behavior") {
		t.Errorf("behavior survived inline: %q", css)
	}

	if hidden != 0 {
		t.Errorf("hidden = %d, want 0", hidden)
	}

	_, _, empty := sanitizeInlineStyle("behavior:url(#x)", newCSSContext(passResolve))
	if empty {
		t.Error("inline style with only a dropped declaration reported non-empty")
	}
}

// TestStripImportant proves a trailing !important is removed from a substituted
// custom-property value so it cannot be routed as a second reference or leave a
// stray "!" inside a resource function (review: single count).
func TestStripImportant(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		`"imp.gif" !important`:       `"imp.gif"`,
		`"imp.gif"!important`:        `"imp.gif"`,
		`"imp.gif" !IMPORTANT`:       `"imp.gif"`,
		`url(http://e/x) !important`: `url(http://e/x)`,
		`"plain.gif"`:                `"plain.gif"`,
		`"notice!important"`:         `"notice!important"`, // no ! separating the keyword
	}

	for in, want := range cases {
		if got := stripImportant(in); got != want {
			t.Errorf("stripImportant(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestCSSDecode proves backslash escapes are decoded so obfuscated names are
// caught (plan §3).
func TestCSSDecode(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		`beha\76 ior`:  "behavior",
		`\62 ehavior`:  "behavior",
		`@\69 mport`:   "@import",
		`\75 \72 \6C `: "url",
		"plain":        "plain",
		// A backslash-newline is a line continuation: both removed (review B2).
		"con" + "\\" + "\n" + "tinued":   "continued",
		"con" + "\\" + "\r\n" + "tinued": "continued",
	}
	for in, want := range cases {
		if got := cssDecode(in); got != want {
			t.Errorf("cssDecode(%q) = %q, want %q", in, got, want)
		}
	}
}

// TestNormalizeURLValue proves the URL-parser whitespace normalization strips
// the ASCII tab/LF/CR/FF a URL parser removes and trims the C0 controls and
// spaces it trims from the ends, so a scheme split or prefixed by a control is
// still recognized (review B2/B3).
func TestNormalizeURLValue(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"h\tttp://e/x":   "http://e/x",
		"h\nttp://e/x":   "http://e/x",
		"h\rttp://e/x":   "http://e/x",
		"h\fttp://e/x":   "http://e/x",
		"\x01http://e/x": "http://e/x",
		"\x1f\x1f/x":     "/x",
		"  //host ":      "//host",
		"Note: hi":       "Note: hi",
		"Foo:Bar":        "Foo:Bar",
	}
	for in, want := range cases {
		if got := normalizeURLValue(in); got != want {
			t.Errorf("normalizeURLValue(%q) = %q, want %q", in, got, want)
		}
	}

	// An escape decoding to whitespace is normalized before the scheme test, so
	// a string-form URL split across it is recognized.
	if !isResourceURL(normalizeURLValue(cssDecode(`h\9 ttp://evil.example/x`))) {
		t.Error("tab-escape string not recognized as a resource URL")
	}

	// A leading C0 control or backslash-as-slash is recognized too (review B3).
	for _, in := range []string{
		`\1 http://evil.example/x`,
		`\1 /same-origin/x`,
		`../../up`,
		`\\evil.example/x`,
		`\/\/evil.example/x`,
	} {
		if !isResourceURL(normalizeURLValue(cssDecode(in))) {
			t.Errorf("%q not recognized as a resource URL", in)
		}
	}

	// A presentational string is still not a URL.
	if isResourceURL("Note: hi") {
		t.Error("presentational string classified as a resource URL")
	}
}
