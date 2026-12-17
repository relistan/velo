package testca

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"math/big"
)

// Material is one minted CA and a leaf certificate/key pair, all as PEM. It is
// what the interop container harness writes to disk so Dovecot and the SMTP
// sink can present a certificate the interop tests trust (TESTING §2.3, §5.1,
// SPEC §6.2). Unlike New/Leaf it does not take a testing.TB, because a build
// tool mints the deployment material before any test runs.
type Material struct {
	// CAPEM is the CA certificate, the trust anchor the tests load.
	CAPEM []byte
	// CertPEM is the leaf certificate followed by the CA, the chain a server
	// presents.
	CertPEM []byte
	// KeyPEM is the leaf's PKCS#8 private key, unencrypted.
	KeyPEM []byte
}

// ErrMint reports a certificate-generation failure.
var ErrMint = errors.New("testca: mint")

// Mint generates a fresh ECDSA P-256 CA and one leaf certificate valid for
// every name in dnsNames, with the fixed validity window the rest of the package
// uses so minting never reads the clock.
func Mint(dnsNames []string) (*Material, error) {
	if len(dnsNames) == 0 {
		return nil, ErrMint
	}

	caKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, ErrMint
	}

	caTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		Subject:               pkix.Name{CommonName: "Velo interop CA", Organization: []string{"Velo tests"}},
		NotBefore:             notBefore(),
		NotAfter:              notAfter(),
		KeyUsage:              x509.KeyUsageCertSign | x509.KeyUsageCRLSign | x509.KeyUsageDigitalSignature,
		BasicConstraintsValid: true,
		IsCA:                  true,
	}

	caDER, err := x509.CreateCertificate(rand.Reader, caTmpl, caTmpl, &caKey.PublicKey, caKey)
	if err != nil {
		return nil, ErrMint
	}

	caCert, err := x509.ParseCertificate(caDER)
	if err != nil {
		return nil, ErrMint
	}

	leafKey, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		return nil, ErrMint
	}

	leafTmpl := &x509.Certificate{
		SerialNumber:          big.NewInt(2),
		Subject:               pkix.Name{CommonName: dnsNames[0]},
		DNSNames:              dnsNames,
		NotBefore:             notBefore(),
		NotAfter:              notAfter(),
		KeyUsage:              x509.KeyUsageDigitalSignature | x509.KeyUsageKeyEncipherment,
		ExtKeyUsage:           []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
		BasicConstraintsValid: true,
	}

	leafDER, err := x509.CreateCertificate(rand.Reader, leafTmpl, caCert, &leafKey.PublicKey, caKey)
	if err != nil {
		return nil, ErrMint
	}

	keyDER, err := x509.MarshalPKCS8PrivateKey(leafKey)
	if err != nil {
		return nil, ErrMint
	}

	caPEM := pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: caDER})
	certPEM := append(pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: leafDER}),
		caPEM...)
	keyPEM := pem.EncodeToMemory(&pem.Block{Type: "PRIVATE KEY", Bytes: keyDER})

	return &Material{CAPEM: caPEM, CertPEM: certPEM, KeyPEM: keyPEM}, nil
}
