// Package imapctest provides the shared fakes and harness helpers the IMAP
// contract suites use. This file also owns the interop/e2e account pool reader,
// so the interop tier and the e2e seeder allocate from one generated passwd-file
// (TESTING §2.3, §4.2) instead of each inventing a username.
package imapctest

import (
	"bufio"
	"fmt"
	"os"
	"strings"
)

// AccountsFile is the generated pool `make test-interop` writes with
// tools/interopaccts: one known username per line, each accepted by the
// containers with the shared canary password.
type AccountsFile struct {
	names []string
}

// LoadAccounts reads a generated accounts.txt. A missing or empty file is an
// error, so a test never guesses a username the containers would refuse.
func LoadAccounts(path string) (AccountsFile, error) {
	f, err := os.Open(path)
	if err != nil {
		return AccountsFile{}, fmt.Errorf("read accounts file %s: %w", path, err)
	}

	defer func() { _ = f.Close() }()

	var names []string

	scanner := bufio.NewScanner(f)
	for scanner.Scan() {
		name := strings.TrimSpace(scanner.Text())
		if name == "" || strings.HasPrefix(name, "#") {
			continue
		}

		names = append(names, name)
	}

	if err := scanner.Err(); err != nil {
		return AccountsFile{}, fmt.Errorf("read accounts file %s: %w", path, err)
	}

	if len(names) == 0 {
		return AccountsFile{}, fmt.Errorf("accounts file %s is empty", path)
	}

	return AccountsFile{names: names}, nil
}

// Names returns a copy of the known usernames, in allocation order.
func (a AccountsFile) Names() []string {
	out := make([]string, len(a.names))
	copy(out, a.names)

	return out
}

// At returns the username at index i (zero-based) and whether it exists. The
// e2e harness partitions the pool by shard, so parallel workers never share an
// account.
func (a AccountsFile) At(i int) (string, bool) {
	if i < 0 || i >= len(a.names) {
		return "", false
	}

	return a.names[i], true
}

// Len reports how many accounts the file holds.
func (a AccountsFile) Len() int { return len(a.names) }
