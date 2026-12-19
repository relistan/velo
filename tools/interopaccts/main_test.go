package main

import (
	"bufio"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

// TestRunWritesKnownAccountPool proves the generator writes a unique,
// deterministic pool and a matching passwd-file, so the interop harness can hand
// one account to each contract row (036 B1) and refuse an unknown username
// (036 B2).
func TestRunWritesKnownAccountPool(t *testing.T) {
	t.Parallel()

	dir := t.TempDir()
	if err := run(dir); err != nil {
		t.Fatalf("run: %v", err)
	}

	names := readLines(t, filepath.Join(dir, "accounts.txt"))
	if len(names) != poolSize {
		t.Fatalf("accounts.txt has %d names, want %d", len(names), poolSize)
	}

	seen := make(map[string]struct{}, len(names))

	for i, name := range names {
		if want := accountName(i); name != want {
			t.Fatalf("accounts.txt[%d] = %q, want %q", i, name, want)
		}

		if _, dup := seen[name]; dup {
			t.Fatalf("duplicate account %q", name)
		}

		seen[name] = struct{}{}
	}

	passwd := readLines(t, filepath.Join(dir, "passwd"))
	if len(passwd) != len(names) {
		t.Fatalf("passwd has %d entries, want %d", len(passwd), len(names))
	}

	if got, want := passwd[0], passwdLine(names[0]); got != strings.TrimSuffix(want, "\n") {
		t.Fatalf("passwd[0] = %q, want %q", got, strings.TrimSuffix(want, "\n"))
	}

	if !strings.Contains(passwd[0], "{PLAIN}"+canaryPassword+":") {
		t.Fatalf("passwd entry does not carry the canary password: %q", passwd[0])
	}

	// "nobody" is what the shared auth contract's unknown-user row logs in as;
	// it must never be a known account.
	if _, known := seen["nobody"]; known {
		t.Fatal("pool must not include the contract's unknown user")
	}
}

func readLines(t *testing.T, path string) []string {
	t.Helper()

	f, err := os.Open(path)
	if err != nil {
		t.Fatalf("open %s: %v", path, err)
	}

	defer func() { _ = f.Close() }()

	var out []string

	sc := bufio.NewScanner(f)
	for sc.Scan() {
		if line := strings.TrimSpace(sc.Text()); line != "" {
			out = append(out, line)
		}
	}

	if err := sc.Err(); err != nil {
		t.Fatalf("scan %s: %v", path, err)
	}

	return out
}
