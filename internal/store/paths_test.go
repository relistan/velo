package store

import (
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestUserKeyHashStable proves the hash is a pure function of the key: the same
// key always yields the same hash, and it is 64 lowercase hex characters.
func TestUserKeyHashStable(t *testing.T) {
	t.Parallel()

	key := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "Ann.User"}
	first := key.Hash()

	if len(first) != 64 {
		t.Fatalf("hash length = %d, want 64", len(first))
	}

	if strings.ToLower(string(first)) != string(first) {
		t.Errorf("hash %q is not lowercase hex", first)
	}

	if _, err := ParseUserHash(string(first)); err != nil {
		t.Errorf("ParseUserHash(%q): %v", first, err)
	}

	if again := key.Hash(); again != first {
		t.Errorf("hash is not stable: %q then %q", first, again)
	}
}

// TestUserKeyHashSeparation proves the canonical form separates the parts that
// matter: host case folds, but port and username changes produce new hashes and
// the username is never lowercased.
func TestUserKeyHashSeparation(t *testing.T) {
	t.Parallel()

	base := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}

	sameHost := UserKey{IMAPHost: "IMAP.EXAMPLE.COM", IMAPPort: 993, Username: "ann"}
	if base.Hash() != sameHost.Hash() {
		t.Error("host case should fold to the same hash")
	}

	differentPort := UserKey{IMAPHost: "imap.example.com", IMAPPort: 143, Username: "ann"}
	if base.Hash() == differentPort.Hash() {
		t.Error("different port should change the hash")
	}

	differentName := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "Ann"}
	if base.Hash() == differentName.Hash() {
		t.Error("username case must not fold: it is verbatim")
	}

	differentHost := UserKey{IMAPHost: "imap.other.com", IMAPPort: 993, Username: "ann"}
	if base.Hash() == differentHost.Hash() {
		t.Error("different host should change the hash")
	}

	// Separator safety: none of these ambiguous pairs collide.
	if (UserKey{IMAPHost: "a", IMAPPort: 1, Username: "b\x002"}).Hash() ==
		(UserKey{IMAPHost: "a", IMAPPort: 1, Username: "b"}).Hash() {
		t.Error("username containing the separator must not collide")
	}
}

// TestParseUserHashRejectsTraversal proves only 64 lowercase hex digits are
// accepted, so a forged value can never become a path (P4).
func TestParseUserHashRejectsTraversal(t *testing.T) {
	t.Parallel()

	valid := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}.Hash()

	if _, err := ParseUserHash(string(valid)); err != nil {
		t.Errorf("ParseUserHash(valid): %v", err)
	}

	for _, bad := range []string{
		"",
		"../../etc/passwd",
		strings.ToUpper(string(valid)),
		string(valid)[:63],
		string(valid) + "0",
		"zz" + string(valid)[2:],
		strings.Repeat("g", 64),
	} {
		if _, err := ParseUserHash(bad); err == nil {
			t.Errorf("ParseUserHash(%q) = nil error, want error", bad)
		}
	}
}

// TestPathsLayout proves the data-directory layout: velo.db, users/<hash>/,
// cache.db and uploads/ (SPEC §9.1).
func TestPathsLayout(t *testing.T) {
	t.Parallel()

	root := t.TempDir()
	paths := NewPaths(root)
	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}.Hash()

	if got, want := paths.VeloDB(), filepath.Join(root, "velo.db"); got != want {
		t.Errorf("VeloDB = %q, want %q", got, want)
	}

	wantUser := filepath.Join(root, "users", string(hash))
	if got := paths.UserDir(hash); got != wantUser {
		t.Errorf("UserDir = %q, want %q", got, wantUser)
	}

	if got, want := paths.CacheDB(hash), filepath.Join(wantUser, "cache.db"); got != want {
		t.Errorf("CacheDB = %q, want %q", got, want)
	}

	if got, want := paths.UploadsDir(hash), filepath.Join(wantUser, "uploads"); got != want {
		t.Errorf("UploadsDir = %q, want %q", got, want)
	}
}

// TestEnsureUserDirPrivate proves a created user directory and its uploads/
// carry no group or other bits, and that a second create is a no-op.
func TestEnsureUserDirPrivate(t *testing.T) {
	t.Parallel()

	paths := NewPaths(t.TempDir())
	hash := UserKey{IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann"}.Hash()

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("EnsureUserDir: %v", err)
	}

	for _, dir := range []string{paths.UserDir(hash), paths.UploadsDir(hash)} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}

		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s mode = %o, want no group/other bits", dir, perm)
		}
	}

	if err := paths.EnsureUserDir(hash); err != nil {
		t.Fatalf("second EnsureUserDir: %v", err)
	}
}

// TestEnsureUserDirRefusesForgedHash proves a fabricated hash never reaches the
// filesystem (P4).
func TestEnsureUserDirRefusesForgedHash(t *testing.T) {
	t.Parallel()

	paths := NewPaths(t.TempDir())

	if err := paths.EnsureUserDir(UserHash("../../etc")); err == nil {
		t.Fatal("EnsureUserDir accepted a traversal-shaped hash")
	}
}

// TestOpenCreatesPrivateBase proves Open creates data_dir, users/ and velo.db
// with no group or other bits.
func TestOpenCreatesPrivateBase(t *testing.T) {
	t.Parallel()

	root := filepath.Join(t.TempDir(), "nested", "data dir with spaces")
	v, err := Open(t.Context(), root, nil)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	paths := v.Paths()
	for _, dir := range []string{paths.DataDir(), paths.UsersDir()} {
		info, err := os.Stat(dir)
		if err != nil {
			t.Fatalf("stat %s: %v", dir, err)
		}

		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("%s mode = %o, want no group/other bits", dir, perm)
		}
	}

	// The -wal and -shm files exist while the DB is open; all must be 0600.
	for _, suffix := range []string{"", "-wal", "-shm"} {
		info, err := os.Stat(paths.VeloDB() + suffix)
		if err != nil {
			t.Fatalf("stat velo.db%s: %v", suffix, err)
		}

		if perm := info.Mode().Perm(); perm&0o077 != 0 {
			t.Errorf("velo.db%s mode = %o, want no group/other bits", suffix, perm)
		}
	}
}
