// Package vault is Velo's credential vault (SPEC §5.2): it seals a session's
// mail passwords with AES-256-GCM under a per-session key that never leaves the
// browser, and encodes that key into the session cookie.
//
// The package is pure: it takes its random source as a dependency, reads no
// clock, owns no goroutine, imports neither net nor net/http, and never logs. A
// stolen database without the cookie yields no password; a stolen cookie
// without the database yields none either, because the row key is
// sha256(sid) and the ciphertext only opens under the cookie's key.
package vault

import (
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"errors"
	"fmt"
	"io"
	"strings"
)

// Purpose labels which credential a sealed blob holds. It is mixed into the
// GCM additional data so a blob cannot be moved between a session row's
// imap_secret and smtp_secret columns (SPEC §5.2, §5.6).
type Purpose string

const (
	// PurposeIMAP seals the IMAP login password.
	PurposeIMAP Purpose = "imap"
	// PurposeSMTP seals a separate SMTP password (SPEC §5.6).
	PurposeSMTP Purpose = "smtp"
)

const (
	// sidLen and keyLen are the sizes SPEC §5.2 fixes: a 32-byte session id and
	// a 32-byte AES-256 key.
	sidLen = 32
	keyLen = 32
)

// ErrDecrypt reports that a blob did not open: the key, purpose, user id or
// ciphertext was wrong. Every Open failure is this one error, so a caller
// cannot tell which part was wrong.
var ErrDecrypt = errors.New("vault: decrypt failed")

// ErrMalformedCookie reports a cookie value that is not exactly two canonical
// unpadded base64url fields of 32 bytes each.
var ErrMalformedCookie = errors.New("vault: malformed cookie")

// Session is one credential-vault session: the random 32-byte sid (whose hash
// keys the store row) and the 32-byte AES-256 key k (which lives only in the
// cookie). rand supplies GCM nonces; a session parsed from a cookie has none,
// since it only needs to Open.
type Session struct {
	sid  []byte
	key  []byte
	rand io.Reader
}

// NewSession draws a fresh 32-byte sid and 32-byte key from r.
func NewSession(r io.Reader) (Session, error) {
	if r == nil {
		return Session{}, errors.New("vault: new session: nil random source")
	}

	sid := make([]byte, sidLen)
	if _, err := io.ReadFull(r, sid); err != nil {
		return Session{}, fmt.Errorf("vault: new session: sid: %w", err)
	}

	key := make([]byte, keyLen)
	if _, err := io.ReadFull(r, key); err != nil {
		return Session{}, fmt.Errorf("vault: new session: key: %w", err)
	}

	return Session{sid: sid, key: key, rand: r}, nil
}

// WithRandom returns a copy of s that can also Seal, using r for GCM nonces. A
// session parsed from a cookie carries no random source because a read needs
// only Open; re-sealing a session's secret (SPEC §5.6's in-Settings update) needs
// one, and it must not mint a new sid or key — that would rotate the cookie. The
// copy keeps sid and key, so the row key and the browser's cookie are unchanged.
func (s Session) WithRandom(r io.Reader) Session {
	s.rand = r

	return s
}

// IDHash returns sha256(sid): the only key the store holds a session under.
func (s Session) IDHash() []byte {
	h := sha256.Sum256(s.sid)

	return h[:]
}

// Seal encrypts pt under the session key with a fresh nonce prepended to the
// ciphertext. The additional data binds the blob to this session, the user id
// and the purpose.
func (s Session) Seal(pt []byte, p Purpose, userID int64) ([]byte, error) {
	if len(s.key) != keyLen {
		return nil, ErrDecrypt
	}

	if s.rand == nil {
		return nil, errors.New("vault: seal: session has no random source")
	}

	gcm, err := s.aead()
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(s.rand, nonce); err != nil {
		return nil, fmt.Errorf("vault: seal: nonce: %w", err)
	}

	return gcm.Seal(nonce, nonce, pt, s.additionalData(p, userID)), nil
}

// Open decrypts blob, which must have been sealed for this session, user id and
// purpose. Every failure is ErrDecrypt.
func (s Session) Open(blob []byte, p Purpose, userID int64) ([]byte, error) {
	gcm, err := s.aead()
	if err != nil {
		return nil, ErrDecrypt
	}

	if len(blob) < gcm.NonceSize() {
		return nil, ErrDecrypt
	}

	nonce, ciphertext := blob[:gcm.NonceSize()], blob[gcm.NonceSize():]

	pt, err := gcm.Open(nil, nonce, ciphertext, s.additionalData(p, userID))
	if err != nil {
		return nil, ErrDecrypt
	}

	return pt, nil
}

// CookieValue renders the cookie body: base64url(sid) "." base64url(k), both
// unpadded.
func (s Session) CookieValue() string {
	return base64.RawURLEncoding.EncodeToString(s.sid) + "." +
		base64.RawURLEncoding.EncodeToString(s.key)
}

// ParseCookieValue parses a cookie body back into a Session. Anything but two
// canonical unpadded base64url fields of 32 bytes each is ErrMalformedCookie.
func ParseCookieValue(raw string) (Session, error) {
	parts := strings.Split(raw, ".")
	if len(parts) != 2 {
		return Session{}, ErrMalformedCookie
	}

	sid, err := decodeField(parts[0])
	if err != nil {
		return Session{}, err
	}

	key, err := decodeField(parts[1])
	if err != nil {
		return Session{}, err
	}

	return Session{sid: sid, key: key}, nil
}

// aead builds the AES-256-GCM cipher for this session's key.
func (s Session) aead() (cipher.AEAD, error) {
	block, err := aes.NewCipher(s.key)
	if err != nil {
		return nil, fmt.Errorf("vault: cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: gcm: %w", err)
	}

	return gcm, nil
}

// additionalData is sha256(sid) || user_id || purpose. Binding the purpose and
// user id stops a blob being moved to another row or column (P2).
func (s Session) additionalData(p Purpose, userID int64) []byte {
	idHash := s.IDHash()
	out := make([]byte, 0, len(idHash)+8+len(p))
	out = append(out, idHash...)

	var uid [8]byte
	binary.BigEndian.PutUint64(uid[:], uint64(userID))
	out = append(out, uid[:]...)

	return append(out, []byte(p)...)
}

// decodeField decodes one canonical unpadded base64url field of exactly 32
// bytes. Re-encoding and comparing rejects non-canonical spellings.
func decodeField(field string) ([]byte, error) {
	raw, err := base64.RawURLEncoding.DecodeString(field)
	if err != nil || len(raw) != keyLen {
		return nil, ErrMalformedCookie
	}

	if base64.RawURLEncoding.EncodeToString(raw) != field {
		return nil, ErrMalformedCookie
	}

	return raw, nil
}
