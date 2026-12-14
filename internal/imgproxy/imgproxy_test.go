package imgproxy_test

import (
	"net/url"
	"strings"
	"testing"

	"velo/internal/imgproxy"
)

// TestSignVerifyRoundTrip proves a URL Velo mints verifies for the same user and
// URL and fails for any other (plan 016 §5).
func TestSignVerifyRoundTrip(t *testing.T) {
	t.Parallel()

	s := imgproxy.NewSigner([]byte("0123456789abcdef0123456789abcdef"))

	raw := "https://tracker.example/pixel.png?id=7&size=1"
	signed, ok := s.URL(42, raw)
	if !ok {
		t.Fatal("URL declined with a valid key")
	}

	u, err := url.Parse(signed)
	if err != nil {
		t.Fatalf("parse signed URL: %v", err)
	}

	if u.Path != "/api/img" {
		t.Errorf("path = %q, want /api/img", u.Path)
	}

	if got := u.Query().Get("u"); got != raw {
		t.Errorf("u = %q, want the exact URL", got)
	}

	if !s.Verify(42, raw, u.Query().Get("s")) {
		t.Error("Verify = false for the URL it just signed")
	}

	if s.Verify(43, raw, u.Query().Get("s")) {
		t.Error("Verify = true for a different user")
	}

	other := imgproxy.NewSigner([]byte("aaaaaaaaaaaaaaaaaaaaaaaaaaaaaaaa"))
	if other.Verify(42, raw, u.Query().Get("s")) {
		t.Error("Verify = true under a different key")
	}

	if s.Verify(42, raw+"x", u.Query().Get("s")) {
		t.Error("Verify = true for a tampered URL")
	}

	if s.Verify(42, raw, u.Query().Get("s")+"A") {
		t.Error("Verify = true for a tampered signature")
	}
}

// TestSignAwkwardBytes proves the signed URL survives the characters a query
// string and a URL can carry (plan 016 §5).
func TestSignAwkwardBytes(t *testing.T) {
	t.Parallel()

	s := imgproxy.NewSigner([]byte("key-key-key-key-key-key-key-key-key"))

	cases := []string{
		"https://example.test/a?b=c&d=e#frag",
		"https://example.test/%E2%9C%93/naïve.png",
		"https://example.test/a+b;c=d",
		"https://example.test/" + strings.Repeat("x", 512),
	}

	for _, raw := range cases {
		signed, ok := s.URL(7, raw)
		if !ok {
			t.Fatalf("URL(%q) declined", raw)
		}

		u, err := url.Parse(signed)
		if err != nil {
			t.Fatalf("parse %q: %v", raw, err)
		}

		if got := u.Query().Get("u"); got != raw {
			t.Errorf("u round-trip = %q, want %q", got, raw)
		}

		if !s.Verify(7, raw, u.Query().Get("s")) {
			t.Errorf("Verify(%q) = false", raw)
		}
	}
}

// TestEmptyKeyDeclines proves a signer without a key never mints a URL.
func TestEmptyKeyDeclines(t *testing.T) {
	t.Parallel()

	s := imgproxy.NewSigner(nil)

	if _, ok := s.URL(1, "https://example.test/x.png"); ok {
		t.Error("URL = ok with an empty key")
	}

	if s.Verify(1, "https://example.test/x.png", "sig") {
		t.Error("Verify = true with an empty key")
	}
}

// TestSignatureIsURLSafe proves the signature needs no query escaping, so a
// hand-written proxy URL and the parsed one agree.
func TestSignatureIsURLSafe(t *testing.T) {
	t.Parallel()

	s := imgproxy.NewSigner([]byte("another-key-another-key-another-key"))

	sig, err := s.Sign(1, "https://example.test/x.png")
	if err != nil {
		t.Fatalf("Sign: %v", err)
	}

	if strings.ContainsAny(sig, "+/=") {
		t.Errorf("signature %q is not base64url", sig)
	}
}
