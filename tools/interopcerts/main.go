// Command interopcerts mints the deployment certificate material the interop
// containers present (TESTING §2.3, §11.1). `make test-interop` runs it before
// `compose up`, so one harness CA and its leaf certificates are shared by both
// Dovecot profiles and the SMTP sink, and the Go tests trust the same ca.pem.
package main

import (
	"fmt"
	"os"
	"path/filepath"

	"velo/internal/testsupport/testca"
)

// service is one leaf certificate to mint: its file stem and DNS names.
type service struct {
	stem  string
	names []string
}

func main() {
	dir := "deploy/.certs"
	if len(os.Args) > 1 {
		dir = os.Args[1]
	}

	if err := run(dir); err != nil {
		fmt.Fprintln(os.Stderr, "interopcerts:", err)
		os.Exit(1)
	}
}

func run(dir string) error {
	if err := os.MkdirAll(dir, 0o755); err != nil {
		return err
	}

	services := []service{
		{stem: "full", names: []string{"imap.full.test", "localhost"}},
		{stem: "minimal", names: []string{"imap.minimal.test", "localhost"}},
		{stem: "smtp", names: []string{"smtp.test", "localhost"}},
	}

	var caPEM []byte

	for _, s := range services {
		m, err := testca.Mint(s.names)
		if err != nil {
			return fmt.Errorf("mint %s: %w", s.stem, err)
		}

		caPEM = append(caPEM, m.CAPEM...)

		files := map[string][]byte{
			s.stem + "-cert.pem": m.CertPEM,
			s.stem + "-key.pem":  m.KeyPEM,
		}

		for name, data := range files {
			if err := os.WriteFile(filepath.Join(dir, name), data, 0o600); err != nil {
				return err
			}
		}
	}

	return os.WriteFile(filepath.Join(dir, "ca.pem"), caPEM, 0o644)
}
