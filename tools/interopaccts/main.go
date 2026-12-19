// Command interopaccts writes the interop tier's Dovecot account database
// (TESTING §2.3, §4.2). `make test-interop` runs it before `compose up`, so both
// profiles share one passwd-file of known accounts: each contract row gets its
// own mailbox, and a username outside the file is refused instead of being
// silently accepted by a static passdb.
//
// It writes two files into the directory:
//
//	accounts.txt  one username per line, in allocation order; the Go harness
//	              hands these out per contract row
//	passwd        the Dovecot passwd-file the profiles mount read-only
package main

import (
	"bufio"
	"fmt"
	"os"
	"path/filepath"
)

// poolSize is how many accounts the harness may allocate in one run. The
// mailbox contracts are the largest consumer (one fresh account per row), so
// this leaves ample headroom for parallel rows plus the P1 tests.
const poolSize = 512

// canaryPassword is the shared password every interop account accepts.
const canaryPassword = "canary-password"

// domain is the account domain the tests build addresses from.
const domain = "interop.test"

// accountName is the username at index i (zero-based), zero-padded so the
// passwd-file sorts and reads predictably.
func accountName(i int) string {
	return fmt.Sprintf("acct-%04d@%s", i+1, domain)
}

// passwdLine is one Dovecot passwd-file entry. passdb reads the password (in
// {PLAIN} scheme) and the harness's userdb the uid/gid/home fields.
func passwdLine(name string) string {
	return fmt.Sprintf("%s:{PLAIN}%s:1000:1000::/srv/vmail/%s::\n", name, canaryPassword, name)
}

func main() {
	dir := "deploy/.accounts"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}

	if err := run(dir); err != nil {
		fmt.Fprintln(os.Stderr, "interopaccts:", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	accounts, err := os.Create(filepath.Join(dir, "accounts.txt"))
	if err != nil {
		return err
	}

	passwd, err := os.Create(filepath.Join(dir, "passwd"))
	if err != nil {
		_ = accounts.Close()

		return err
	}

	accountsBuf := bufio.NewWriter(accounts)
	passwdBuf := bufio.NewWriter(passwd)

	for i := 0; i < poolSize; i++ {
		name := accountName(i)
		if _, err := fmt.Fprintln(accountsBuf, name); err != nil {
			return closeAll(err, accounts, passwd)
		}

		if _, err := passwdBuf.WriteString(passwdLine(name)); err != nil {
			return closeAll(err, accounts, passwd)
		}
	}

	if err := accountsBuf.Flush(); err != nil {
		return closeAll(err, accounts, passwd)
	}

	if err := passwdBuf.Flush(); err != nil {
		return closeAll(err, accounts, passwd)
	}

	if err := accounts.Close(); err != nil {
		_ = passwd.Close()

		return err
	}

	return passwd.Close()
}

// closeAll closes both files and reports err first, so a deferred close cannot
// mask the write failure.
func closeAll(err error, files ...*os.File) error {
	for _, f := range files {
		_ = f.Close()
	}

	return err
}
