package render_test

import (
	"strings"
	"testing"
	"unicode/utf8"

	"velo/internal/render"
	"velo/internal/render/rendertest"
)

// TestMailCorpus renders every hand-written hostile .eml and asserts the safe
// outcome its header states: output is safe, the CSS invariant holds, and for a
// text body it is valid UTF-8 (plan §5, TESTING §6.4).
func TestMailCorpus(t *testing.T) {
	t.Parallel()

	cases, err := rendertest.MailCases()
	if err != nil {
		t.Fatalf("load mail corpus: %v", err)
	}

	if len(cases) == 0 {
		t.Fatal("mail corpus is empty")
	}

	for _, tc := range cases {
		t.Run(tc.Name, func(t *testing.T) {
			t.Parallel()

			res := &sweepResolver{}

			out, rerr := render.Render(tc.Raw, render.Options{Resolver: res})
			if rerr != nil {
				t.Fatalf("render: %v (attack: %s)", rerr, tc.Attack)
			}

			if bad := rendertest.CheckSafe(out.HTML, sweepProxyOK); len(bad) > 0 {
				t.Fatalf("unsafe output: %v (safe outcome wanted: %s)\n%s", bad, tc.Safe, out.HTML)
			}

			if err := rendertest.CheckCSSInvariant(out.HTML); err != nil {
				t.Fatalf("css invariant: %v\n%s", err, out.HTML)
			}

			if !utf8.ValidString(out.HTML) {
				t.Fatalf("output is not valid UTF-8: %q", out.HTML)
			}
		})
	}
}

// TestMailCorpusAttacks proves the named attack classes actually reach the
// renderer: the style/import body loses @import, the data-url body loses data:
// resource references, and the charset bodies decode to valid UTF-8.
func TestMailCorpusAttacks(t *testing.T) {
	t.Parallel()

	cases, err := rendertest.MailCases()
	if err != nil {
		t.Fatalf("load mail corpus: %v", err)
	}

	byName := map[string]rendertest.MailCase{}
	for _, c := range cases {
		byName[c.Name] = c
	}

	t.Run("style_import", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-import"]
		if !ok {
			t.Fatal("style-import case missing")
		}

		out := renderOK(t, tc.Raw, &sweepResolver{})
		if strings.Contains(strings.ToLower(out.HTML), "@import") {
			t.Errorf("@import survived: %q", out.HTML)
		}
	})

	t.Run("data_url", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["data-url"]
		if !ok {
			t.Fatal("data-url case missing")
		}

		out := renderOK(t, tc.Raw, &sweepResolver{})
		if strings.Contains(strings.ToLower(out.HTML), `src="data:`) || strings.Contains(strings.ToLower(out.HTML), `background="data:`) {
			t.Errorf("data: resource survived: %q", out.HTML)
		}
	})

	t.Run("charset_latin1", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["charset-latin1"]
		if !ok {
			t.Fatal("charset-latin1 case missing")
		}

		out := renderOK(t, tc.Raw, &sweepResolver{})
		if !strings.Contains(out.HTML, "Café") || !strings.Contains(out.HTML, "résumé") {
			t.Errorf("latin-1 body did not decode to accents: %q", out.HTML)
		}
	})

	t.Run("style_string_url", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-string-url"]
		if !ok {
			t.Fatal("style-string-url case missing")
		}

		res := &fakeResolver{}
		out := renderOK(t, tc.Raw, res)

		// Every escaped string-form URL resolves through the resolver; a raw
		// remote URL must not survive in the output (review B1).
		for _, raw := range res.imageCalls {
			if !strings.Contains(raw, "attacker.example") {
				t.Errorf("unexpected resolver call %q", raw)
			}
		}

		if len(res.imageCalls) == 0 {
			t.Error("resolver never saw the escaped string-form URLs")
		}

		if strings.Contains(strings.ToLower(out.HTML), "h\\74") {
			t.Errorf("escaped string URL survived: %q", out.HTML)
		}
	})

	t.Run("style_whitespace_url", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-whitespace-url"]
		if !ok {
			t.Fatal("style-whitespace-url case missing")
		}

		res := &fakeResolver{}
		out := renderOK(t, tc.Raw, res)

		// A whitespace escape (tab/LF/CR) or a backslash-newline line
		// continuation decodes to a live http(s) URL in the browser. Each must
		// reach the resolver and be proxied, never emitted verbatim (review B2).
		if len(res.imageCalls) == 0 {
			t.Error("resolver never saw the whitespace-escaped string-form URLs")
		}

		for _, raw := range res.imageCalls {
			if !strings.Contains(raw, "attacker.example") {
				t.Errorf("unexpected resolver call %q", raw)
			}
		}

		if !strings.Contains(out.HTML, "/api/img?u=") {
			t.Errorf("no proxied URL in output: %q", out.HTML)
		}
	})

	t.Run("style_control_url", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-control-url"]
		if !ok {
			t.Fatal("style-control-url case missing")
		}

		res := &fakeResolver{}
		out := renderOK(t, tc.Raw, res)

		// A leading C0 control, a relative same-origin path, or a
		// backslash-as-slash host decodes to a live load in the browser. Each
		// remote form must reach the resolver and be proxied (review B3).
		var remote int

		for _, raw := range res.imageCalls {
			if strings.Contains(raw, "attacker.example") {
				remote++
			}
		}

		if remote == 0 {
			t.Error("resolver never saw the control/backslash-obfuscated remote URLs")
		}

		if !strings.Contains(out.HTML, "/api/img?u=") {
			t.Errorf("no proxied URL in output: %q", out.HTML)
		}

		// No remote or same-origin URL survives in a resource position, and the
		// relative forms were removed and counted.
		if out.HiddenImages == 0 {
			t.Errorf("HiddenImages = 0, want the relative removals counted; %q", out.HTML)
		}

		lower := strings.ToLower(out.HTML)
		for _, gone := range []string{"same-origin.gif", "dotdot.gif", "backslash-slash"} {
			if strings.Contains(lower, gone) {
				t.Errorf("relative/obfuscated URL survived: %q in %q", gone, out.HTML)
			}
		}
	})

	t.Run("style_var_url", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-var-url"]
		if !ok {
			t.Fatal("style-var-url case missing")
		}

		res := &fakeResolver{}
		out := renderOK(t, tc.Raw, res)

		// A bare relative or traversal URL laundered through a custom property
		// and var() must reach the resolver (remote, proxied) or be removed and
		// counted (relative), never survive verbatim in a resource position
		// (review B4). The one remote URL is proxied.
		var remote int

		for _, raw := range res.imageCalls {
			if strings.Contains(raw, "attacker.example") {
				remote++
			}
		}

		if remote == 0 {
			t.Error("resolver never saw the var()-laundered remote URL")
		}

		if !strings.Contains(out.HTML, "/api/img?u=") {
			t.Errorf("no proxied URL in output: %q", out.HTML)
		}

		if out.HiddenImages == 0 {
			t.Errorf("HiddenImages = 0, want the var()-laundered relative removals counted; %q", out.HTML)
		}

		// The relative/traversal/fallback values must not survive in a
		// resource-loading position (an image-set/cross-fade/url() argument).
		for _, gone := range []string{"e2e-var-bare.gif", "e2e-var-trav.gif", "e2e-cross.gif", "rootbare.gif", "fallbackbare.gif", "plain.gif"} {
			for _, pos := range []string{`url("` + gone, `url('` + gone, `image-set("` + gone, `image-set('` + gone, `cross-fade("` + gone, `cross-fade('` + gone} {
				if strings.Contains(out.HTML, pos) {
					t.Errorf("var()-laundered URL %q survived in a resource position: %q", gone, out.HTML)
				}
			}
		}

		// The benign non-resource custom property survives.
		if !strings.Contains(out.HTML, "color:var(--accent)") {
			t.Errorf("benign custom property dropped: %q", out.HTML)
		}
	})

	t.Run("style_var_nested", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-var-nested"]
		if !ok {
			t.Fatal("style-var-nested case missing")
		}

		res := &fakeResolver{}
		out := renderOK(t, tc.Raw, res)

		// A resource function carried inside a custom property (or reached via a
		// pure chain, a nested fallback, or a use-site fallback), and the same
		// shape under an escaped function name, must be removed and counted —
		// never survive in a resource-loading position (review B4 residual).
		if out.HiddenImages == 0 {
			t.Errorf("HiddenImages = 0, want the indirect var() removals counted; %q", out.HTML)
		}

		for _, gone := range []string{
			"nested-bare.gif", "chain.gif", "nested-fallback.gif", "use-fallback.gif",
			"cross-fade-indirect.gif", "src-indirect.gif", "escaped.gif", "inline-indirect.gif",
		} {
			for _, pos := range []string{
				`url("` + gone, `url('` + gone,
				`image-set("` + gone, `image-set('` + gone,
				`cross-fade("` + gone, `cross-fade('` + gone,
				`src("` + gone, `src('` + gone,
			} {
				if strings.Contains(out.HTML, pos) {
					t.Errorf("indirect var()-laundered URL %q survived in a resource position: %q", gone, out.HTML)
				}
			}
		}

		// The benign presentational custom property still survives.
		if !strings.Contains(out.HTML, "color:var(--accent)") {
			t.Errorf("benign custom property dropped: %q", out.HTML)
		}
	})

	t.Run("style_var_deep", func(t *testing.T) {
		t.Parallel()

		tc, ok := byName["style-var-deep"]
		if !ok {
			t.Fatal("style-var-deep case missing")
		}

		res := &fakeResolver{}
		out := renderOK(t, tc.Raw, res)

		// A chain deeper than the recursion bound must fail closed: the
		// reference in the resource position is removed and counted, never
		// emitted as a live var() the browser would resolve to a same-origin
		// load (review B5).
		if out.HiddenImages == 0 {
			t.Errorf("HiddenImages = 0, want the depth-bound references counted; %q", out.HTML)
		}

		if strings.Contains(out.HTML, "image-set(var(") {
			t.Errorf("a live image-set(var(...)) survived past the depth bound: %q", out.HTML)
		}

		for _, gone := range []string{"deep-bare.gif", "deep-trav.gif", "deep-inline.gif"} {
			for _, pos := range []string{`url("` + gone, `url('` + gone, `image-set("` + gone, `image-set('` + gone} {
				if strings.Contains(out.HTML, pos) {
					t.Errorf("deep-chain URL %q survived in a resource position: %q", gone, out.HTML)
				}
			}
		}

		// The benign deep chain in a plain position survives.
		if !strings.Contains(out.HTML, "color:var(--c0)") {
			t.Errorf("benign deep plain chain dropped: %q", out.HTML)
		}
	})
}

// TestMailCorpusIsBounded proves the hand-written hostile set is non-empty and
// bounded, so it cannot silently disappear or grow without bound (plan §5,
// mirroring thread's TestCorpusIsCapped).
func TestMailCorpusIsBounded(t *testing.T) {
	t.Parallel()

	cases, err := rendertest.MailCases()
	if err != nil {
		t.Fatalf("load mail corpus: %v", err)
	}

	if len(cases) == 0 {
		t.Fatal("mail corpus is empty")
	}

	if len(cases) > 200 {
		t.Fatalf("mail corpus has %d cases, want at most 200 (SPEC §19 cap)", len(cases))
	}

	for _, c := range cases {
		if c.Attack == "" || c.Safe == "" {
			t.Errorf("case %q missing its attack/safe note", c.Name)
		}
	}
}
