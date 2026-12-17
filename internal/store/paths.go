package store

import (
	"crypto/sha256"
	"encoding/hex"
	"fmt"
	"os"
	"path/filepath"
	"strconv"
	"strings"
)

// UserKey identifies a mailbox by its IMAP endpoint and username (SPEC §9.1).
type UserKey struct {
	IMAPHost string
	IMAPPort int
	Username string
}

// UserHash is the hex SHA-256 of a UserKey. Only a UserHash may be turned into
// a path segment, so user input never forms a path (P4).
type UserHash string

// Hash returns the canonical hash of the key: SHA-256 over the lowercased IMAP
// host, the decimal port and the username verbatim, joined with NUL bytes, as
// 64 lowercase hex characters. The username is never lowercased because some
// servers are case-sensitive.
func (k UserKey) Hash() UserHash {
	h := sha256.New()
	h.Write([]byte(strings.ToLower(k.IMAPHost)))
	h.Write([]byte{0})
	h.Write([]byte(strconv.Itoa(k.IMAPPort)))
	h.Write([]byte{0})
	h.Write([]byte(k.Username))

	return UserHash(hex.EncodeToString(h.Sum(nil)))
}

// String returns the hash as its hex text.
func (h UserHash) String() string {
	return string(h)
}

// ParseUserHash validates a hash-shaped string: exactly 64 lowercase hex
// digits. Anything else — including path-traversal shapes — is rejected.
func ParseUserHash(s string) (UserHash, error) {
	if len(s) != 2*sha256.Size {
		return "", fmt.Errorf("store: invalid user hash: got %d characters, want %d", len(s), 2*sha256.Size)
	}

	if strings.ToLower(s) != s {
		return "", fmt.Errorf("store: invalid user hash: must be lowercase hex")
	}

	if _, err := hex.DecodeString(s); err != nil {
		return "", fmt.Errorf("store: invalid user hash: not hexadecimal")
	}

	return UserHash(s), nil
}

// prefix returns the short form used in logs (SPEC §16): never the username or
// host, only a stable fragment of the hash.
func (h UserHash) prefix() string {
	const keep = 12

	s := string(h)
	if len(s) <= keep {
		return s
	}

	return s[:keep]
}

// Paths is the on-disk layout rooted at data_dir (SPEC §9.1):
//
//	data_dir/
//	  velo.db
//	  users/<user-hash>/
//	    cache.db
//	    uploads/
type Paths struct {
	root string
}

// NewPaths roots a layout at dataDir. It creates nothing; Open does.
func NewPaths(dataDir string) Paths {
	return Paths{root: dataDir}
}

// DataDir returns the configured data directory.
func (p Paths) DataDir() string {
	return p.root
}

// VeloDB returns the path of velo.db.
func (p Paths) VeloDB() string {
	return filepath.Join(p.root, "velo.db")
}

// UsersDir returns the path of users/.
func (p Paths) UsersDir() string {
	return filepath.Join(p.root, "users")
}

// UserDir returns the directory holding one user's data.
func (p Paths) UserDir(h UserHash) string {
	return filepath.Join(p.UsersDir(), string(h))
}

// UserCachePath returns the cache.db path for a user identified by its IMAP
// endpoint and username, without opening anything. The e2e seeder uses it to
// clear a cache it is about to rebuild; the hash rule is the same one OpenCache
// uses, so the paths cannot drift.
func (p Paths) UserCachePath(key UserKey) string {
	return p.CacheDB(key.Hash())
}

// CacheDB returns one user's cache.db path (created by 009).
func (p Paths) CacheDB(h UserHash) string {
	return filepath.Join(p.UserDir(h), "cache.db")
}

// UploadsDir returns one user's uploads/ directory (SPEC §12.1).
func (p Paths) UploadsDir(h UserHash) string {
	return filepath.Join(p.UserDir(h), "uploads")
}

// EnsureUserDir creates a user's directory and its uploads/ subdirectory with
// mode 0700. It is a no-op when they already exist. h must be a real hash; a
// forged value is refused before it touches the filesystem.
func (p Paths) EnsureUserDir(h UserHash) error {
	if _, err := ParseUserHash(string(h)); err != nil {
		return fmt.Errorf("store: ensure user dir: %w", err)
	}

	dir := p.UserDir(h)
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return fmt.Errorf("store: create user dir: %w", err)
	}

	if err := os.MkdirAll(p.UploadsDir(h), 0o700); err != nil {
		return fmt.Errorf("store: create uploads dir: %w", err)
	}

	return nil
}

// ensureBase creates data_dir and users/, both 0700.
func (p Paths) ensureBase() error {
	if err := os.MkdirAll(p.root, 0o700); err != nil {
		return fmt.Errorf("store: create data dir: %w", err)
	}

	if err := os.MkdirAll(p.UsersDir(), 0o700); err != nil {
		return fmt.Errorf("store: create users dir: %w", err)
	}

	return nil
}

// ensureVeloDB pre-creates velo.db with mode 0600. SQLite then creates -wal and
// -shm with the same mode; opening it ourselves would let the umask decide.
func (p Paths) ensureVeloDB() error {
	f, err := os.OpenFile(p.VeloDB(), os.O_CREATE|os.O_RDWR, 0o600)
	if err != nil {
		return fmt.Errorf("store: create velo.db: %w", err)
	}

	if err := f.Close(); err != nil {
		return fmt.Errorf("store: close velo.db: %w", err)
	}

	return nil
}
