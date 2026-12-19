package store

import (
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestOpenIdempotent proves Open creates a current-schema database and that
// reopening it changes nothing.
func TestOpenIdempotent(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	dir := t.TempDir()

	first, err := Open(ctx, dir, nil)
	if err != nil {
		t.Fatalf("first Open: %v", err)
	}

	if err := first.Close(); err != nil {
		t.Fatalf("first Close: %v", err)
	}

	second, err := Open(ctx, dir, nil)
	if err != nil {
		t.Fatalf("second Open: %v", err)
	}

	t.Cleanup(func() {
		if err := second.Close(); err != nil {
			t.Errorf("second Close: %v", err)
		}
	})

	version, err := currentVersion(ctx, second.db)
	if err != nil {
		t.Fatalf("currentVersion: %v", err)
	}

	if version != schemaVersion {
		t.Errorf("schema version = %d, want %d", version, schemaVersion)
	}
}

// TestOpenRejectsEmptyDir proves Open refuses a blank data directory rather
// than writing to the working directory.
func TestOpenRejectsEmptyDir(t *testing.T) {
	t.Parallel()

	if _, err := Open(context.Background(), "", nil); err == nil {
		t.Fatal("Open(\"\") = nil error, want error")
	}
}

// TestOpenDSNEscaping proves a data directory containing spaces, '?', '#', '%'
// and non-ASCII still opens (the DSN is built with net/url, not concatenation).
func TestOpenDSNEscaping(t *testing.T) {
	t.Parallel()

	dir := filepath.Join(t.TempDir(), "weird ?#% dir", "café")
	v, err := Open(context.Background(), dir, nil)
	if err != nil {
		t.Fatalf("Open(%q): %v", dir, err)
	}

	t.Cleanup(func() {
		if err := v.Close(); err != nil {
			t.Errorf("Close: %v", err)
		}
	})

	if _, err := os.Stat(filepath.Join(dir, "velo.db")); err != nil {
		t.Fatalf("velo.db missing under escaped path: %v", err)
	}

	// A write proves the connection really points at that file.
	if _, err := v.UpsertUser(context.Background(), UserKey{
		IMAPHost: "imap.example.com", IMAPPort: 993, Username: "ann",
	}, testNow()); err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}
}

// TestOpenPragmas proves the connection has foreign keys on and WAL enabled.
func TestOpenPragmas(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)

	var foreignKeys int
	if err := v.db.QueryRow(`PRAGMA foreign_keys`).Scan(&foreignKeys); err != nil {
		t.Fatalf("PRAGMA foreign_keys: %v", err)
	}

	if foreignKeys != 1 {
		t.Errorf("foreign_keys = %d, want 1", foreignKeys)
	}

	var journal string
	if err := v.db.QueryRow(`PRAGMA journal_mode`).Scan(&journal); err != nil {
		t.Fatalf("PRAGMA journal_mode: %v", err)
	}

	if !strings.EqualFold(journal, "wal") {
		t.Errorf("journal_mode = %q, want wal", journal)
	}
}

// TestDataSourceNameEscapes proves the DSN is a file URI with the path escaped
// and the pragmas attached, so a hostile data_dir cannot break out of it.
func TestDataSourceNameEscapes(t *testing.T) {
	t.Parallel()

	dsn := dataSourceName("/tmp/data dir/?#%/café/velo.db")

	if !strings.HasPrefix(dsn, "file:///") {
		t.Errorf("DSN = %q, want an absolute file URI", dsn)
	}

	pathPart, _, _ := strings.Cut(dsn, "?")

	for _, raw := range []string{" ", "#", "café"} {
		if strings.Contains(pathPart, raw) {
			t.Errorf("DSN path is not escaped: %q", dsn)
		}
	}

	for _, want := range []string{"_pragma=", "foreign_keys", "journal_mode", "_txlock=immediate"} {
		if !strings.Contains(dsn, want) {
			t.Errorf("DSN %q missing %q", dsn, want)
		}
	}

	// A relative path is resolved before it becomes a URI, or SQLite would read
	// the first segment as an authority.
	if rel := dataSourceName("rel/dir/velo.db"); !strings.HasPrefix(rel, "file:///") {
		t.Errorf("relative DSN = %q, want an absolute file URI", rel)
	}
}
