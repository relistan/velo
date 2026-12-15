// Package composetest provides deterministic test doubles for internal/compose:
// an IDSource that counts Message-IDs and boundaries, shared fixtures, and the
// golden directory. Tests inject it so goldens are byte-exact (TESTING §4.2,
// plan §6).
package composetest

import (
	"fmt"
	"path/filepath"
	"runtime"

	"velo/internal/compose"
)

// IDs is a deterministic compose.IDSource: "msg<N>@domain" local parts and
// "BOUND-<N>" boundaries, counting from one. Each test creates its own so a
// golden is stable regardless of test order.
type IDs struct {
	msg      int
	boundary int
}

// NewIDs returns a fresh deterministic IDSource counting from one.
func NewIDs() *IDs {
	return &IDs{}
}

// MessageID returns "msg<N>@<domain>" for the Nth call: the local part is a
// counter and the domain is the caller's, so the id is both stable and
// parseable.
func (s *IDs) MessageID(domain string) string {
	s.msg++

	if domain == "" {
		domain = "example.com"
	}

	return fmt.Sprintf("msg%d@%s", s.msg, domain)
}

// Boundary returns "BOUND-<N>" for the Nth call.
func (s *IDs) Boundary() string {
	s.boundary++

	return fmt.Sprintf("BOUND-%d", s.boundary)
}

// Compile-time check that IDs satisfies the interface.
var _ compose.IDSource = (*IDs)(nil)

// GoldensDir returns the compose golden directory (testdata/compose).
func GoldensDir() string {
	_, file, _, _ := runtime.Caller(0)

	return filepath.Join(filepath.Dir(file), "..", "..", "..", "testdata", "compose")
}
