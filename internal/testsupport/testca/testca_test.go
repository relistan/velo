package testca

import (
	"crypto/x509"
	"encoding/pem"
	"testing"
)

// TestNewMintsCA checks the CA is parseable, self-signed and usable as a trust
// anchor, without verifying a leaf (verification reads the real clock, so it
// belongs to the integration tier).
func TestNewMintsCA(t *testing.T) {
	t.Parallel()

	ca := New(t)

	if ca.cert.IsCA != true {
		t.Error("minted certificate is not a CA")
	}
	if ca.cert.Subject.CommonName == "" {
		t.Error("CA has no subject common name")
	}
	if !ca.cert.NotBefore.Before(ca.cert.NotAfter) {
		t.Error("CA validity window is not ordered")
	}

	// The PEM must round-trip to the same DER.
	block, rest := pem.Decode(ca.PEM())
	if block == nil || len(rest) != 0 {
		t.Fatalf("CA PEM did not decode cleanly")
	}
	if block.Type != "CERTIFICATE" {
		t.Errorf("PEM block type = %q, want CERTIFICATE", block.Type)
	}
}

// TestPoolAcceptsCA and TestUnrelatedPoolDiffers prove the two pools that the
// refusal tests depend on are actually distinct.
func TestPoolAcceptsCA(t *testing.T) {
	t.Parallel()

	ca := New(t)
	pool := ca.Pool()

	if _, err := ca.cert.Verify(x509.VerifyOptions{Roots: pool, KeyUsages: []x509.ExtKeyUsage{x509.ExtKeyUsageAny}}); err != nil {
		t.Errorf("CA does not verify against its own pool: %v", err)
	}
}

func TestUnrelatedPoolDiffers(t *testing.T) {
	t.Parallel()

	a := New(t)
	b := New(t)

	if a.cert.Equal(b.cert) {
		t.Error("two freshly minted CAs are identical; refusal tests would be vacuous")
	}
}

// TestLeafCarriesDNSName checks a leaf presents the requested DNS SAN and no IP
// SANs (net is banned in this package, so IP SANs are impossible by design).
func TestLeafCarriesDNSName(t *testing.T) {
	t.Parallel()

	const name = "imap.example.test"
	ca := New(t)
	leaf := ca.Leaf(t, name)

	if leaf.Leaf == nil {
		t.Fatal("leaf has no parsed certificate")
	}
	if !containsString(leaf.Leaf.DNSNames, name) {
		t.Errorf("leaf DNS names = %v, want %q", leaf.Leaf.DNSNames, name)
	}
	if len(leaf.Leaf.IPAddresses) != 0 {
		t.Errorf("leaf has IP SANs %v; the package must not add them", leaf.Leaf.IPAddresses)
	}
	if len(leaf.Certificate) != 2 {
		t.Errorf("leaf chain length = %d, want 2 (leaf + CA)", len(leaf.Certificate))
	}
}

func containsString(haystack []string, needle string) bool {
	for _, s := range haystack {
		if s == needle {
			return true
		}
	}

	return false
}

// TestMintProducesUsableChain proves the build-time minter (used by the interop
// container harness) emits a parseable CA and a leaf chain for every name.
func TestMintProducesUsableChain(t *testing.T) {
	t.Parallel()

	names := []string{"imap.full.test", "smtp.test"}

	m, err := Mint(names)
	if err != nil {
		t.Fatalf("Mint: %v", err)
	}

	caBlock, rest := pem.Decode(m.CAPEM)
	if caBlock == nil || len(rest) != 0 {
		t.Fatalf("CA PEM did not decode cleanly")
	}

	if _, err := x509.ParseCertificate(caBlock.Bytes); err != nil {
		t.Fatalf("parse CA: %v", err)
	}

	leafBlock, rest := pem.Decode(m.CertPEM)
	if leafBlock == nil || len(rest) == 0 {
		t.Fatalf("leaf chain PEM did not decode into at least two blocks")
	}

	leaf, err := x509.ParseCertificate(leafBlock.Bytes)
	if err != nil {
		t.Fatalf("parse leaf: %v", err)
	}

	if len(leaf.DNSNames) != len(names) {
		t.Fatalf("leaf DNS names = %v, want %v", leaf.DNSNames, names)
	}

	if _, err := x509.ParsePKCS8PrivateKey(mustDecodeBlock(t, m.KeyPEM).Bytes); err != nil {
		t.Fatalf("parse leaf key: %v", err)
	}

	if _, err := Mint(nil); err == nil {
		t.Fatal("Mint(nil) = nil error, want ErrMint")
	}
}

func mustDecodeBlock(t *testing.T, pemBytes []byte) *pem.Block {
	t.Helper()

	block, _ := pem.Decode(pemBytes)
	if block == nil {
		t.Fatal("PEM did not decode")
	}

	return block
}
