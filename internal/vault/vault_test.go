package vault

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"testing"

	"velo/internal/testsupport"
)

// newSession builds a session from r, a test's seeded random source. Two
// sessions that must differ are drawn from the same source in sequence.
func newSession(t *testing.T, r io.Reader) Session {
	t.Helper()

	s, err := NewSession(r)
	if err != nil {
		t.Fatalf("NewSession: %v", err)
	}

	return s
}

// TestSessionIDHash proves the store key is sha256(sid), not the sid itself.
func TestSessionIDHash(t *testing.T) {
	t.Parallel()

	s := newSession(t, testsupport.Random(t))
	want := sha256.Sum256(s.sid)

	if !bytes.Equal(s.IDHash(), want[:]) {
		t.Errorf("IDHash = %x, want sha256(sid) = %x", s.IDHash(), want)
	}

	if bytes.Equal(s.IDHash(), s.sid) {
		t.Error("IDHash equals the raw sid; the store key must be a hash")
	}
}

// TestNewSessionDistinct proves two sessions drawn in a row differ in both id
// and key.
func TestNewSessionDistinct(t *testing.T) {
	t.Parallel()

	r := testsupport.Random(t)
	a := newSession(t, r)
	b := newSession(t, r)

	if bytes.Equal(a.sid, b.sid) {
		t.Error("two sessions share a sid")
	}

	if bytes.Equal(a.key, b.key) {
		t.Error("two sessions share a key")
	}
}

// TestNewSessionRandomSourceFails proves a failing random source surfaces
// rather than producing a zero session.
func TestNewSessionRandomSourceFails(t *testing.T) {
	t.Parallel()

	if _, err := NewSession(failingReader{}); err == nil {
		t.Fatal("NewSession with a failing reader = nil error, want error")
	}

	if _, err := NewSession(nil); err == nil {
		t.Fatal("NewSession(nil) = nil error, want error")
	}
}

// TestSealOpenRoundTrip proves a blob round-trips for both purposes and that
// the ciphertext is not the plaintext.
func TestSealOpenRoundTrip(t *testing.T) {
	t.Parallel()

	s := newSession(t, testsupport.Random(t))
	pt := []byte("hunter2-canary-password")

	for _, p := range []Purpose{PurposeIMAP, PurposeSMTP} {
		blob, err := s.Seal(pt, p, 42)
		if err != nil {
			t.Fatalf("Seal(%s): %v", p, err)
		}

		if bytes.Contains(blob, pt) {
			t.Errorf("Seal(%s) left the plaintext visible", p)
		}

		got, err := s.Open(blob, p, 42)
		if err != nil {
			t.Fatalf("Open(%s): %v", p, err)
		}

		if !bytes.Equal(got, pt) {
			t.Errorf("Open(%s) = %q, want %q", p, got, pt)
		}
	}
}

// TestSealFreshNonce proves sealing the same plaintext twice yields different
// blobs (a fresh nonce each time).
func TestSealFreshNonce(t *testing.T) {
	t.Parallel()

	s := newSession(t, testsupport.Random(t))
	pt := []byte("same plaintext")

	a, err := s.Seal(pt, PurposeIMAP, 1)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	b, err := s.Seal(pt, PurposeIMAP, 1)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	if bytes.Equal(a, b) {
		t.Error("two seals of the same plaintext are identical; nonce is not fresh")
	}
}

// TestOpenRejects proves every way a blob can be wrong yields ErrDecrypt: the
// wrong key, another row's id/user id, a swapped purpose, a truncated blob and
// a flipped byte.
func TestOpenRejects(t *testing.T) {
	t.Parallel()

	pt := []byte("hunter2-canary-password")
	r := testsupport.Random(t)
	s := newSession(t, r)
	other := newSession(t, r)

	blob, err := s.Seal(pt, PurposeIMAP, 7)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	flipped := bytes.Clone(blob)
	flipped[len(flipped)-1] ^= 0xff

	cases := map[string]struct {
		session Session
		blob    []byte
		purpose Purpose
		userID  int64
	}{
		"another key":  {other, blob, PurposeIMAP, 7},
		"another user": {s, blob, PurposeIMAP, 8},
		"swapped":      {s, blob, PurposeSMTP, 7},
		"flipped byte": {s, flipped, PurposeIMAP, 7},
		"truncated":    {s, blob[:4], PurposeIMAP, 7},
		"empty":        {s, nil, PurposeIMAP, 7},
		"illegal key":  {Session{key: []byte{1, 2, 3}}, blob, PurposeIMAP, 7},
		"wrong id":     {Session{sid: other.sid, key: s.key}, blob, PurposeIMAP, 7},
	}

	for name, c := range cases {
		if _, err := c.session.Open(c.blob, c.purpose, c.userID); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s: Open error = %v, want ErrDecrypt", name, err)
		}
	}
}

// TestSealNeedsKeyAndRandom proves Seal refuses a session with no usable key or
// no nonce source.
func TestSealNeedsKeyAndRandom(t *testing.T) {
	t.Parallel()

	if _, err := (Session{}).Seal([]byte("x"), PurposeIMAP, 1); !errors.Is(err, ErrDecrypt) {
		t.Errorf("Seal without a key error = %v, want ErrDecrypt", err)
	}

	if _, err := (Session{key: make([]byte, keyLen)}).Seal([]byte("x"), PurposeIMAP, 1); err == nil {
		t.Error("Seal without a random source = nil error, want error")
	}
}

// TestCookieRoundTrip proves the cookie body parses back to the same sid and
// key and opens the same blobs.
func TestCookieRoundTrip(t *testing.T) {
	t.Parallel()

	s := newSession(t, testsupport.Random(t))
	blob, err := s.Seal([]byte("secret"), PurposeIMAP, 3)
	if err != nil {
		t.Fatalf("Seal: %v", err)
	}

	parsed, err := ParseCookieValue(s.CookieValue())
	if err != nil {
		t.Fatalf("ParseCookieValue: %v", err)
	}

	if !bytes.Equal(parsed.sid, s.sid) || !bytes.Equal(parsed.key, s.key) {
		t.Error("parsed cookie did not restore the sid and key")
	}

	if !bytes.Equal(parsed.IDHash(), s.IDHash()) {
		t.Error("parsed cookie hashes to a different store key")
	}

	got, err := parsed.Open(blob, PurposeIMAP, 3)
	if err != nil {
		t.Fatalf("parsed Open: %v", err)
	}

	if string(got) != "secret" {
		t.Errorf("parsed Open = %q, want %q", got, "secret")
	}
}

// TestParseMalformedCookie proves every malformed shape is ErrMalformedCookie.
func TestParseMalformedCookie(t *testing.T) {
	t.Parallel()

	s := newSession(t, testsupport.Random(t))
	field := strings.SplitN(s.CookieValue(), ".", 2)
	sid, key := field[0], field[1]

	padded := sid + "=="

	cases := map[string]string{
		"empty":        "",
		"one field":    sid,
		"three fields": sid + "." + key + "." + key,
		"padded":       padded + "." + key,
		"short":        "AAAA." + key,
		"long field":   sid + "AAAA." + key,
		"non-base64":   "!!!!." + key,
		"space":        " " + sid + "." + key,
		"empty parts":  ".",
	}

	for name, raw := range cases {
		if _, err := ParseCookieValue(raw); !errors.Is(err, ErrMalformedCookie) {
			t.Errorf("%s: ParseCookieValue error = %v, want ErrMalformedCookie", name, err)
		}
	}
}

// newKey builds a user key from r, a test's seeded random source.
func newKey(t *testing.T, r io.Reader) Key {
	t.Helper()

	k, err := NewKey(r)
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}

	return k
}

// TestNewKeyID proves a key's id is the first 8 bytes of sha256(key), hex, and
// that two keys drawn in a row differ.
func TestNewKeyID(t *testing.T) {
	t.Parallel()

	r := testsupport.Random(t)
	a := newKey(t, r)
	b := newKey(t, r)

	sum := sha256.Sum256(a.Bytes())
	if want := hex.EncodeToString(sum[:8]); a.ID() != want {
		t.Errorf("ID = %q, want %q", a.ID(), want)
	}

	if a.ID() == b.ID() || bytes.Equal(a.Bytes(), b.Bytes()) {
		t.Error("two keys drawn in a row are the same")
	}

	if _, err := NewKey(failingReader{}); err == nil {
		t.Error("NewKey with a failing reader = nil error, want error")
	}

	if _, err := NewKey(nil); err == nil {
		t.Error("NewKey(nil) = nil error, want error")
	}
}

// TestParseKey proves a key round-trips through its raw bytes and that any other
// length is refused.
func TestParseKey(t *testing.T) {
	t.Parallel()

	k := newKey(t, testsupport.Random(t))

	got, err := ParseKey(k.Bytes())
	if err != nil {
		t.Fatalf("ParseKey: %v", err)
	}

	if got.ID() != k.ID() || !bytes.Equal(got.Bytes(), k.Bytes()) {
		t.Error("parsed key differs from the original")
	}

	for _, raw := range [][]byte{nil, make([]byte, 31), make([]byte, 33)} {
		if _, err := ParseKey(raw); !errors.Is(err, ErrDecrypt) {
			t.Errorf("ParseKey(%d bytes) error = %v, want ErrDecrypt", len(raw), err)
		}
	}
}

// TestKeyBytesIsACopy proves mutating the returned bytes cannot change the key.
func TestKeyBytesIsACopy(t *testing.T) {
	t.Parallel()

	k := newKey(t, testsupport.Random(t))
	before := k.Bytes()

	k.Bytes()[0] ^= 0xff

	if !bytes.Equal(k.Bytes(), before) {
		t.Error("mutating Bytes() changed the key")
	}
}

// TestKeyRedacts proves neither %v nor %#v renders the key.
func TestKeyRedacts(t *testing.T) {
	t.Parallel()

	k := newKey(t, testsupport.Random(t))
	raw := hex.EncodeToString(k.Bytes())

	for _, rendered := range []string{fmt.Sprintf("%v", k), fmt.Sprintf("%#v", k), fmt.Sprintf("%+v", k)} {
		if strings.Contains(rendered, raw) {
			t.Errorf("rendered key leaked its bytes: %s", rendered)
		}
	}
}

// TestSealOpenWithKeyRoundTrip proves a user blob round-trips and hides its
// plaintext.
func TestSealOpenWithKeyRoundTrip(t *testing.T) {
	t.Parallel()

	r := testsupport.Random(t)
	k := newKey(t, r)
	pt := []byte("smtp-canary-password")

	blob, err := SealWithKey(k, pt, PurposeUserSMTP, 42, r)
	if err != nil {
		t.Fatalf("SealWithKey: %v", err)
	}

	if bytes.Contains(blob, pt) {
		t.Error("SealWithKey left the plaintext visible")
	}

	got, err := OpenWithKey(k, blob, PurposeUserSMTP, 42, k.ID())
	if err != nil {
		t.Fatalf("OpenWithKey: %v", err)
	}

	if !bytes.Equal(got, pt) {
		t.Errorf("OpenWithKey = %q, want %q", got, pt)
	}

	other, err := SealWithKey(k, pt, PurposeUserSMTP, 42, r)
	if err != nil {
		t.Fatalf("SealWithKey: %v", err)
	}

	if bytes.Equal(blob, other) {
		t.Error("two seals of the same plaintext are identical; nonce is not fresh")
	}
}

// TestOpenWithKeyRejects proves every way a user blob can be wrong yields
// ErrDecrypt: the wrong key, user id, key id or purpose, a flipped byte, a
// truncated blob and a zero key.
func TestOpenWithKeyRejects(t *testing.T) {
	t.Parallel()

	r := testsupport.Random(t)
	k := newKey(t, r)
	other := newKey(t, r)

	blob, err := SealWithKey(k, []byte("secret"), PurposeUserSMTP, 7, r)
	if err != nil {
		t.Fatalf("SealWithKey: %v", err)
	}

	flipped := bytes.Clone(blob)
	flipped[len(flipped)-1] ^= 0xff

	cases := map[string]struct {
		key     Key
		blob    []byte
		purpose Purpose
		userID  int64
		keyID   string
	}{
		"wrong key":     {other, blob, PurposeUserSMTP, 7, other.ID()},
		"wrong key id":  {k, blob, PurposeUserSMTP, 7, other.ID()},
		"empty key id":  {k, blob, PurposeUserSMTP, 7, ""},
		"wrong user id": {k, blob, PurposeUserSMTP, 8, k.ID()},
		"wrong purpose": {k, blob, PurposeSMTP, 7, k.ID()},
		"flipped byte":  {k, flipped, PurposeUserSMTP, 7, k.ID()},
		"truncated":     {k, blob[:4], PurposeUserSMTP, 7, k.ID()},
		"empty":         {k, nil, PurposeUserSMTP, 7, k.ID()},
		"zero key":      {Key{}, blob, PurposeUserSMTP, 7, k.ID()},
	}

	for name, c := range cases {
		if _, err := OpenWithKey(c.key, c.blob, c.purpose, c.userID, c.keyID); !errors.Is(err, ErrDecrypt) {
			t.Errorf("%s: OpenWithKey error = %v, want ErrDecrypt", name, err)
		}
	}
}

// TestSealWithKeyRefuses proves SealWithKey needs a key and a random source.
func TestSealWithKeyRefuses(t *testing.T) {
	t.Parallel()

	r := testsupport.Random(t)
	k := newKey(t, r)

	if _, err := SealWithKey(Key{}, []byte("x"), PurposeUserSMTP, 1, r); !errors.Is(err, ErrDecrypt) {
		t.Errorf("SealWithKey without a key error = %v, want ErrDecrypt", err)
	}

	if _, err := SealWithKey(k, []byte("x"), PurposeUserSMTP, 1, nil); err == nil {
		t.Error("SealWithKey without a random source = nil error, want error")
	}

	if _, err := SealWithKey(k, []byte("x"), PurposeUserSMTP, 1, failingReader{}); err == nil {
		t.Error("SealWithKey with a failing reader = nil error, want error")
	}
}

// TestUserBlobCannotOpenAsSessionBlob proves a user blob and a session blob are
// not interchangeable even when the raw key bytes are the same.
func TestUserBlobCannotOpenAsSessionBlob(t *testing.T) {
	t.Parallel()

	r := testsupport.Random(t)
	k := newKey(t, r)
	s := Session{sid: make([]byte, sidLen), key: k.Bytes(), rand: r}

	blob, err := SealWithKey(k, []byte("secret"), PurposeUserSMTP, 3, r)
	if err != nil {
		t.Fatalf("SealWithKey: %v", err)
	}

	for _, p := range []Purpose{PurposeSMTP, PurposeUserSMTP} {
		if _, err := s.Open(blob, p, 3); !errors.Is(err, ErrDecrypt) {
			t.Errorf("session Open(%s) of a user blob error = %v, want ErrDecrypt", p, err)
		}
	}
}

// failingReader always fails, standing in for a broken entropy source.
type failingReader struct{}

func (failingReader) Read([]byte) (int, error) {
	return 0, errors.New("entropy exhausted")
}
