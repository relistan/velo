// Package random is Velo's one production shim over crypto/rand. Every package
// takes its randomness as an io.Reader dependency (TESTING §4.5); cmd/velo fills
// that dependency with Reader here, so crypto/rand has exactly one importer
// outside internal/testsupport (plan §2.5, depguard's no-direct-randomness rule).
package random

import (
	"crypto/rand"
	"io"
)

// Reader returns the process's cryptographic random source. It is the value
// cmd/velo injects into the store, the vault and the session manager.
func Reader() io.Reader {
	return rand.Reader
}
