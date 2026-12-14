// Package imgproxy owns the signed URL format of Velo's image proxy (SPEC §13.3,
// plan 016 §2.3). It is the one place that signs and verifies
// /api/img?u=<url>&s=<sig>, so 016 can mint a URL for a rendered message and 017
// can serve it without either item inventing its own format.
//
// The signature is HMAC-SHA256 over a domain-separated message that binds both
// the user id and the exact URL bytes, encoded as unpadded base64url. Binding
// the user id is what stops a URL Velo wrote for one user from being replayed by
// another (SPEC §16, P4); binding the exact URL is what stops the proxy from
// fetching anything Velo did not write. The key is the `image_proxy` server
// secret cmd/velo ensures and passes through api.Deps.
//
// The package is pure: no clock, no I/O, no globals.
package imgproxy

import (
	"crypto/hmac"
	"crypto/sha256"
	"encoding/base64"
	"errors"
	"net/url"
	"strconv"
)

// path is the proxy endpoint the signatures protect (SPEC §14.2).
const path = "/api/img"

// domain separates these signatures from any other use of the same key.
const domain = "velo-image-proxy-v1"

// ErrNoKey reports a signer with an empty key; it declines rather than signing
// with a key nobody else has.
var ErrNoKey = errors.New("imgproxy: empty signing key")

// Signer mints and verifies image-proxy URLs for one server secret. It is
// immutable and safe for concurrent use.
type Signer struct {
	key []byte
}

// NewSigner returns a signer keyed by secret. An empty secret produces a signer
// that declines every URL (ErrNoKey), never one that signs weakly.
func NewSigner(secret []byte) *Signer {
	return &Signer{key: secret}
}

// Sign returns the base64url signature for rawURL on behalf of userID.
func (s *Signer) Sign(userID int64, rawURL string) (string, error) {
	if len(s.key) == 0 {
		return "", ErrNoKey
	}

	mac := hmac.New(sha256.New, s.key)
	mac.Write([]byte(domain))
	mac.Write([]byte{0})
	mac.Write([]byte(strconv.FormatInt(userID, 10)))
	mac.Write([]byte{0})
	mac.Write([]byte(rawURL))

	return base64.RawURLEncoding.EncodeToString(mac.Sum(nil)), nil
}

// URL returns the signed proxy URL for rawURL (/api/img?u=…&s=…). When the
// signer has no key it declines and reports false.
func (s *Signer) URL(userID int64, rawURL string) (string, bool) {
	sig, err := s.Sign(userID, rawURL)
	if err != nil {
		return "", false
	}

	q := url.Values{}
	q.Set("u", rawURL)
	q.Set("s", sig)

	return path + "?" + q.Encode(), true
}

// Verify reports whether sig is the signature this signer would mint for rawURL
// on behalf of userID. It compares in constant time and never panics on a
// malformed signature.
func (s *Signer) Verify(userID int64, rawURL, sig string) bool {
	want, err := s.Sign(userID, rawURL)
	if err != nil {
		return false
	}

	return hmac.Equal([]byte(want), []byte(sig))
}
