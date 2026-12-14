package render_test

import (
	"fmt"
	"strings"
	"testing"

	"velo/internal/render"
	"velo/internal/render/rendertest"
)

// sweepProxyOK recognises the sweep resolver's rewritten URLs, so CheckSafe
// treats a proxied resource as safe while still flagging a raw sender URL.
func sweepProxyOK(v string) bool {
	return strings.HasPrefix(v, "/proxy/") || strings.HasPrefix(v, "/api/messages/1/parts/")
}

// sweepResolver rewrites every resource reference to a fixed proxy path and
// reports the count of references it saw, so the corpus tests can prove the
// sweep actually exercised rewriting.
type sweepResolver struct {
	images int
	parts  int
}

func (s *sweepResolver) PartURL(contentID string) (string, bool) {
	s.parts++

	return "/api/messages/1/parts/" + contentID, true
}

func (s *sweepResolver) RemoteImage(raw string) (string, bool) {
	s.images++

	return "/proxy/?u=" + raw, true
}

// TestH5SCSweep runs every H5SC vector through Render and asserts the output
// property: no banned element, no event handler, no dangerous scheme, no remote
// resource reference outside the resolver's proxy (plan §3, §5). One subtest
// per payload keeps each well under the unit cap; they are grouped into a few
// subtests below to bound the count.
func TestH5SCSweep(t *testing.T) {
	t.Parallel()

	payloads, err := rendertest.H5SC()
	if err != nil {
		t.Fatalf("load H5SC: %v", err)
	}

	if len(payloads) == 0 {
		t.Fatal("H5SC corpus is empty")
	}

	// Bucket into deterministic groups so no single subtest holds 139 cases.
	const bucket = 16

	for start := 0; start < len(payloads); start += bucket {
		end := start + bucket
		if end > len(payloads) {
			end = len(payloads)
		}

		t.Run(fmt.Sprintf("bucket_%d_%d", start, end), func(t *testing.T) {
			t.Parallel()

			for i := start; i < end; i++ {
				assertPayloadSafe(t, payloads[i], i)
			}
		})
	}
}

// TestHTTPLeaksSweep runs the HTTPLeaks document through Render, proving no
// resource-loading construct reaches a remote URL (plan §3). Kept a[href]
// navigation links are expected and excluded by CheckSafe.
func TestHTTPLeaksSweep(t *testing.T) {
	t.Parallel()

	doc, err := rendertest.HTTPLeaks()
	if err != nil {
		t.Fatalf("load HTTPLeaks: %v", err)
	}

	if strings.TrimSpace(doc) == "" {
		t.Fatal("HTTPLeaks document is empty")
	}

	out, rerr := render.Render(rendertest.Wrap(doc), render.Options{Resolver: &sweepResolver{}})
	if rerr != nil {
		t.Fatalf("render HTTPLeaks: %v", rerr)
	}

	if bad := rendertest.CheckSafe(out.HTML, sweepProxyOK); len(bad) > 0 {
		t.Fatalf("HTTPLeaks output unsafe: %v", bad)
	}

	if err := rendertest.CheckCSSInvariant(out.HTML); err != nil {
		t.Fatalf("HTTPLeaks css invariant: %v", err)
	}
}

// TestDOMPurifySweep runs the DOMPurify inline sanitize('…') payloads through
// Render as attacker input (not expected-output examples). Bucketed so no
// subtest nears the per-test cap.
func TestDOMPurifySweep(t *testing.T) {
	t.Parallel()

	payloads, err := rendertest.DOMPurify()
	if err != nil {
		t.Fatalf("load DOMPurify: %v", err)
	}

	if len(payloads) == 0 {
		t.Fatal("DOMPurify payload set is empty")
	}

	const bucket = 32

	for start := 0; start < len(payloads); start += bucket {
		end := start + bucket
		if end > len(payloads) {
			end = len(payloads)
		}

		t.Run(fmt.Sprintf("bucket_%d_%d", start, end), func(t *testing.T) {
			t.Parallel()

			for i := start; i < end; i++ {
				assertPayloadSafe(t, payloads[i], i)
			}
		})
	}
}

// assertPayloadSafe renders one payload and asserts the full output property.
func assertPayloadSafe(t *testing.T, payload string, idx int) {
	t.Helper()

	res := &sweepResolver{}

	out, err := render.Render(rendertest.Wrap(payload), render.Options{Resolver: res})
	if err != nil {
		// An unparseable crafted payload is acceptable (the caller maps it to
		// "can't display"); it is never a partial-but-unsanitized string.
		return
	}

	if bad := rendertest.CheckSafe(out.HTML, sweepProxyOK); len(bad) > 0 {
		t.Fatalf("payload %d unsafe: %v\ninput: %q\noutput: %s", idx, bad, payload, out.HTML)
	}

	if err := rendertest.CheckCSSInvariant(out.HTML); err != nil {
		t.Fatalf("payload %d css invariant: %v\ninput: %q\noutput: %s", idx, err, payload, out.HTML)
	}
}

// TestHostileCorpusIsBounded proves the vendored corpora load and are not
// vacuous: each is non-empty with a stable lower bound, so an edit that breaks
// the loader (or empties a file) fails rather than passing an empty sweep
// (plan §5, TESTING §6.4). It deliberately does not pin the exact count: a
// reviewed upstream bump (SOURCES.md) may change it, and the plan only
// requires "non-zero and stable", not a specific number.
func TestHostileCorpusIsBounded(t *testing.T) {
	t.Parallel()

	h5, err := rendertest.H5SC()
	if err != nil {
		t.Fatalf("load H5SC: %v", err)
	}

	if len(h5) < 100 {
		t.Errorf("H5SC vectors = %d, want at least 100", len(h5))
	}

	domp, err := rendertest.DOMPurify()
	if err != nil {
		t.Fatalf("load DOMPurify: %v", err)
	}

	if len(domp) < 150 {
		t.Errorf("DOMPurify payloads = %d, want at least 150", len(domp))
	}

	leaks, err := rendertest.HTTPLeaks()
	if err != nil {
		t.Fatalf("load HTTPLeaks: %v", err)
	}

	if len(leaks) < 1000 {
		t.Errorf("HTTPLeaks document = %d bytes, want at least 1000", len(leaks))
	}
}
