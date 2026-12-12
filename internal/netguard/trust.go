package netguard

import (
	"crypto/tls"
	"crypto/x509"
	"errors"
	"fmt"
	"os"
)

// ErrTrust reports a problem building the trust pool from an extra CA file:
// an unreadable file, or one that contains no certificate. It is distinct from
// ErrCertificate (verification at connect time) so a startup typo is reported
// where it happens.
var ErrTrust = errors.New("netguard: trust pool")

// NewTrust builds the mail-server trust pool: base (the system roots, as
// injected by cmd/velo) plus every certificate in caFile. base is cloned, never
// mutated; a nil base becomes an empty pool (checked before Clone, which panics
// on nil). An empty caFile returns the clone unchanged. A caFile that yields no
// certificate is an error, so a typo cannot silently degrade trust to the base
// pool (SPEC.md §6.2).
func NewTrust(base *x509.CertPool, caFile string) (*x509.CertPool, error) {
	var pool *x509.CertPool
	if base == nil {
		pool = x509.NewCertPool()
	} else {
		pool = base.Clone()
	}

	if caFile == "" {
		return pool, nil
	}

	pemBytes, err := os.ReadFile(caFile)
	if err != nil {
		return nil, fmt.Errorf("%w: read %s: %w", ErrTrust, caFile, err)
	}

	if !pool.AppendCertsFromPEM(pemBytes) {
		return nil, fmt.Errorf("%w: %s contains no certificate", ErrTrust, caFile)
	}

	return pool, nil
}

// TLSConfig builds the client tls.Config for host. Every field here is fixed:
// TLS 1.2 minimum, the configured host as ServerName, the connector's trust
// pool, and nothing that disables verification (SPEC.md §6.2, INTENT P2). It is
// exported so imapc can drive the STARTTLS handshake through go-imap with the
// same rules netguard applies to its own implicit-TLS path.
func (c *Connector) TLSConfig(host string) *tls.Config {
	return &tls.Config{
		MinVersion: tls.VersionTLS12,
		ServerName: host,
		RootCAs:    c.rootCAs,
	}
}
