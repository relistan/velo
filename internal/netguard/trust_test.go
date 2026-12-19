package netguard

import (
	"crypto/x509"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"velo/internal/testsupport/testca"
)

// x509PoolWithCert returns a trust pool holding one real certificate, so tests
// can assert the connector carries the exact pool it was given.
func x509PoolWithCert(t *testing.T) *x509.CertPool {
	t.Helper()

	return testca.New(t).Pool()
}

// verifies reports whether leaf chains to a root in pool. It checks pool
// contents through the verifier, because CertPool exposes no non-deprecated way
// to count or compare certificates.
func verifies(t *testing.T, pool *x509.CertPool, leaf *x509.Certificate) bool {
	t.Helper()

	_, err := leaf.Verify(x509.VerifyOptions{Roots: pool})

	return err == nil
}

// TestNewTrust clones the base and appends the CA file's certificates without
// mutating the base, and rejects garbage or a missing file so a typo cannot
// silently degrade trust.
func TestNewTrust(t *testing.T) {
	t.Parallel()

	ca := testca.New(t)
	caFile := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(caFile, ca.PEM(), 0o600); err != nil {
		t.Fatalf("write CA file: %v", err)
	}

	garbageFile := filepath.Join(t.TempDir(), "garbage.pem")
	if err := os.WriteFile(garbageFile, []byte("not a certificate"), 0o600); err != nil {
		t.Fatalf("write garbage file: %v", err)
	}

	// The CA's own certificate is what a leaf chains to; verifying it against a
	// pool proves the pool holds the CA.
	leaf := ca.Leaf(t, "imap.example.test")

	t.Run("adds a CA and leaves the base untouched", func(t *testing.T) {
		t.Parallel()

		base := x509.NewCertPool()
		pool, err := NewTrust(base, caFile)
		if err != nil {
			t.Fatalf("NewTrust: %v", err)
		}
		if pool == base {
			t.Error("NewTrust returned the base pool; it must clone")
		}
		if verifies(t, base, leaf.Leaf) {
			t.Error("base pool was mutated by NewTrust")
		}
		if !verifies(t, pool, leaf.Leaf) {
			t.Error("pool built from the CA file does not verify the CA's leaf")
		}
	})

	t.Run("empty caFile returns the clone", func(t *testing.T) {
		t.Parallel()

		base := ca.Pool()
		pool, err := NewTrust(base, "")
		if err != nil {
			t.Fatalf("NewTrust: %v", err)
		}
		if pool == base {
			t.Error("NewTrust returned the base pool; it must clone")
		}
		if !verifies(t, pool, leaf.Leaf) {
			t.Error("empty caFile lost the base pool's trust")
		}
	})

	t.Run("nil base becomes an empty pool", func(t *testing.T) {
		t.Parallel()

		pool, err := NewTrust(nil, "")
		if err != nil {
			t.Fatalf("NewTrust: %v", err)
		}
		if pool == nil {
			t.Fatal(`NewTrust(nil, "") returned a nil pool`)
		}
		if verifies(t, pool, leaf.Leaf) {
			t.Error("nil base produced a pool that trusts the test CA")
		}
	})

	t.Run("garbage file is an error", func(t *testing.T) {
		t.Parallel()

		if _, err := NewTrust(nil, garbageFile); !errors.Is(err, ErrTrust) {
			t.Errorf("NewTrust(garbage) = %v, want ErrTrust", err)
		}
	})

	t.Run("missing file is an error", func(t *testing.T) {
		t.Parallel()

		if _, err := NewTrust(nil, filepath.Join(t.TempDir(), "absent.pem")); !errors.Is(err, ErrTrust) {
			t.Errorf("NewTrust(missing) error = %v, want ErrTrust", err)
		}
	})
}
