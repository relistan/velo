// Package vault is Velo's credential vault (SPEC §5.2): it seals a session's
// mail passwords with AES-256-GCM under a per-session key that never leaves the
// browser, and encodes that key into the session cookie.
//
// It also seals a user's separate SMTP password under a per-user key (SPEC
// §5.6). That key lives outside the database, in the user's own mailbox (see
// internal/keystore), so the database holds the lock and the mailbox holds the
// key: a stolen velo.db yields no password without mailbox access.
//
// The package is pure: it takes its random source as a dependency, reads no
// clock, owns no goroutine, imports neither net nor net/http, and never logs. A
// stolen database without the cookie yields no password; a stolen cookie
// without the database yields none either, because the row key is
// sha256(sid) and the ciphertext only opens under the cookie's key.
package vault

import (
	"bytes"
	"crypto/aes"
	"crypto/cipher"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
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
	// PurposeUserSMTP seals a user's separate SMTP password under the per-user
	// vault key, for users.smtp_blob (SPEC §5.6). It is distinct from PurposeSMTP
	// so a session blob and a user blob can never be swapped.
	PurposeUserSMTP Purpose = "user-smtp"
)

const (
	// sidLen and keyLen are the sizes SPEC §5.2 fixes: a 32-byte session id and
	// a 32-byte AES-256 key.
	sidLen = 32
	keyLen = 32

	// keyIDLen is how many bytes of sha256(key) name a user key: 8 bytes, 16 hex
	// characters. It identifies a key, it is not a secret.
	keyIDLen = 8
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

// Key is a user-level vault key: 32 random bytes that seal one user's separate
// SMTP password (SPEC §5.6). Unlike a Session key it is not in the cookie; the
// caller keeps it in the user's mailbox. Its String redacts the bytes so a %v of a
// Key cannot leak it (P2).
type Key struct {
	key []byte
	id  string
}

// NewKey draws a fresh 32-byte user key from r.
func NewKey(r io.Reader) (Key, error) {
	if r == nil {
		return Key{}, errors.New("vault: new key: nil random source")
	}

	raw := make([]byte, keyLen)
	if _, err := io.ReadFull(r, raw); err != nil {
		return Key{}, fmt.Errorf("vault: new key: %w", err)
	}

	return ParseKey(raw)
}

// ParseKey builds a Key from its 32 raw bytes, as read back from the mailbox.
// Any other length is ErrDecrypt, the same opaque answer a wrong key gives.
func ParseKey(raw []byte) (Key, error) {
	if len(raw) != keyLen {
		return Key{}, ErrDecrypt
	}

	key := bytes.Clone(raw)
	sum := sha256.Sum256(key)

	return Key{key: key, id: hex.EncodeToString(sum[:keyIDLen])}, nil
}

// ID is the key's public name: the first 8 bytes of sha256(key), hex. The store
// keeps it beside the sealed blob so a replaced key is detected, not mis-decrypted.
func (k Key) ID() string { return k.id }

// Bytes returns a copy of the raw key, for writing it to the mailbox. Nothing
// else should render it.
func (k Key) Bytes() []byte { return bytes.Clone(k.key) }

// IsZero reports whether k holds no key.
func (k Key) IsZero() bool { return len(k.key) == 0 }

// String renders the key id and redacts the key, so a %v cannot leak it.
func (k Key) String() string { return "vault.Key{ID:" + k.id + ",Key:<redacted>}" }

// GoString is String, so a %#v is redacted too.
func (k Key) GoString() string { return k.String() }

// SealWithKey encrypts pt under the user key with a fresh nonce prepended to the
// ciphertext. The additional data binds the blob to the purpose, the user id and
// the key id, so it cannot move between users or columns, or be opened under a
// replaced key.
func SealWithKey(k Key, pt []byte, p Purpose, userID int64, r io.Reader) ([]byte, error) {
	if len(k.key) != keyLen {
		return nil, ErrDecrypt
	}

	if r == nil {
		return nil, errors.New("vault: seal: no random source")
	}

	gcm, err := userAEAD(k)
	if err != nil {
		return nil, err
	}

	nonce := make([]byte, gcm.NonceSize())
	if _, err := io.ReadFull(r, nonce); err != nil {
		return nil, fmt.Errorf("vault: seal: nonce: %w", err)
	}

	return gcm.Seal(nonce, nonce, pt, userAdditionalData(p, userID, k.id)), nil
}

// OpenWithKey decrypts blob, which must have been sealed under k for this user id
// and purpose. keyID is the id the store recorded beside the blob; it must be k's
// id, so a blob from a replaced key fails here rather than at the cipher. Every
// failure is ErrDecrypt.
func OpenWithKey(k Key, blob []byte, p Purpose, userID int64, keyID string) ([]byte, error) {
	if len(k.key) != keyLen || keyID != k.id {
		return nil, ErrDecrypt
	}

	gcm, err := userAEAD(k)
	if err != nil {
		return nil, ErrDecrypt
	}

	if len(blob) < gcm.NonceSize() {
		return nil, ErrDecrypt
	}

	nonce, ciphertext := blob[:gcm.NonceSize()], blob[gcm.NonceSize():]

	pt, err := gcm.Open(nil, nonce, ciphertext, userAdditionalData(p, userID, keyID))
	if err != nil {
		return nil, ErrDecrypt
	}

	return pt, nil
}

// userAEAD builds the AES-256-GCM cipher for a user key.
func userAEAD(k Key) (cipher.AEAD, error) {
	block, err := aes.NewCipher(k.key)
	if err != nil {
		return nil, fmt.Errorf("vault: cipher: %w", err)
	}

	gcm, err := cipher.NewGCM(block)
	if err != nil {
		return nil, fmt.Errorf("vault: gcm: %w", err)
	}

	return gcm, nil
}

// userAdditionalData is key_id || 0x00 || user_id || purpose. The key id is hex,
// so the zero byte cannot occur in it and the fields cannot run into each other.
func userAdditionalData(p Purpose, userID int64, keyID string) []byte {
	out := make([]byte, 0, len(keyID)+1+8+len(p))
	out = append(out, keyID...)
	out = append(out, 0)

	var uid [8]byte
	binary.BigEndian.PutUint64(uid[:], uint64(userID))
	out = append(out, uid[:]...)

	return append(out, []byte(p)...)
}
