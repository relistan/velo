// Package testca mints an in-memory certificate authority and leaf
// certificates for tests that need real TLS (TESTING.md §5.1). The CA and its
// leaves are ECDSA P-256, and every certificate uses a fixed validity window
// (2000–2100) that spans any plausible test run, so minting never reads the
// clock.
//
// It deliberately imports no network package: leaf certificates carry DNS SANs
// only, never IP SANs, because "net" is banned outside the network packages
// (TESTING.md §11.5). Tests dial 127.0.0.1 while presenting a real host name.
package testca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"math/big"
	"time"
)

// TB is the slice of testing.TB this package needs. Taking the interface rather
// than *testing.T keeps testca a plain library package with no "testing" import.
type TB interface {
	Helper()
	Fatalf(format string, args ...any)
}

// CA is a minted in-memory certificate authority.
type CA struct {
	cert    *x509.Certificate
	certDER []byte
	pem     []byte
	key     *ecdsa.PrivateKey
}

// New mints a fresh CA. Each call produces an independent authority, which is
// how a test gets an unrelated pool for refusal cases (see UnrelatedPool).
func New(t TB) *CA {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("testca: generate CA key: %v", err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Velo test CA", Organization: []string{"Velo tests"}},
		NotBefore:             notBefore(),
		NotAfter:              notAfter(),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, tmpl, &key.PublicKey, key)
	if err != nil {
		t.Fatalf("testca: create CA certificate: %v", err)
	}

	cert, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("testca: parse CA certificate: %v", err)
	}

	return &CA{
		cert:    cert,
		certDER: der,
		pem:     pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}),
		key:     key,
	}
}

// PEM returns the CA certificate as PEM, for tests that feed a CA file to
// NewTrust.
func (c *CA) PEM() []byte {
	return append([]byte(nil), c.pem...)
}

// Pool returns a trust pool holding only this CA, the shape NewTrust's base
// argument takes.
func (c *CA) Pool() *x509.CertPool {
	pool := x509.NewCertPool()
	pool.AddCert(c.cert)

	return pool
}

// Leaf mints a server certificate for dnsName, signed by the CA, with the CA
// included so the TLS server can present the full chain.
func (c *CA) Leaf(t TB, dnsName string) tls.Certificate {
	t.Helper()

	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatalf("testca: generate leaf key: %v", err)
	}

	tmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: dnsName},
		DNSNames:              []string{dnsName},
		NotBefore:             notBefore(),
		NotAfter:              notAfter(),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	der, err := x509.CreateCertificate(rand.Reader, tmpl, c.cert, &key.PublicKey, c.key)
	if err != nil {
		t.Fatalf("testca: create leaf certificate: %v", err)
	}

	leaf, err := x509.ParseCertificate(der)
	if err != nil {
		t.Fatalf("testca: parse leaf certificate: %v", err)
	}

	return tls.Certificate{
		Certificate: [][]byte{der, c.certDER},
		PrivateKey:  key,
		Leaf:        leaf,
	}
}

// ServerConfig returns a TLS server configuration presenting a leaf for
// dnsName, with TLS 1.2 as the floor.
func (c *CA) ServerConfig(t TB, dnsName string) *tls.Config {
	t.Helper()

	return &tls.Config{
		Certificates: []tls.Certificate{c.Leaf(t, dnsName)},
		MinVersion:   tls.VersionTLS12,
	}
}

// UnrelatedPool returns the trust pool of a freshly minted CA. A leaf signed by
// another CA must not verify against it, which is what the refusal tests need.
func UnrelatedPool(t TB) *x509.CertPool {
	t.Helper()

	return New(t).Pool()
}

// notBefore and notAfter are functions, not package-level values, so the
// package holds no mutable globals (gochecknoglobals).
func notBefore() time.Time { return time.Date(2000, 1, 1, 0, 0, 0, 0, time.UTC) }

func notAfter() time.Time { return time.Date(2100, 1, 1, 0, 0, 0, 0, time.UTC) }
