package imapc

import (
	"context"
	"errors"
	"fmt"
	"net"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"velo/internal/netguard"
)

// Client is the real implementation of both Factory (005's sign-in dial) and
// Opener (the Session surface later items use). It is defined in session.go.
type factory struct {
	conn *netguard.Connector
}

// NewFactory builds the real client over a network-guard connector. cmd/velo
// constructs the connector with the operator's policy and trust pool. The
// returned value is a Client, which satisfies both imapc.Factory (the sign-in
// parameter type) and imapc.Opener.
func NewFactory(conn *netguard.Connector) Client {
	return &factory{conn: conn}
}

// Dial connects, secures the connection per cfg.Security, reads the greeting and
// returns the live connection. Trust is always established before any
// authentication byte is written (SPEC.md §6.1): on the STARTTLS path the
// connection is upgraded before a Conn exists to log in on.
func (f *factory) Dial(ctx context.Context, cfg Config) (Conn, error) {
	c, err := f.dial(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return c, nil
}

// Open dials, secures and reads the greeting, returning an (unauthenticated)
// Session. The caller logs in through the embedded Conn; the pool's first
// acquire does Login + CheckRequired (plan §2.2).
func (f *factory) Open(ctx context.Context, cfg Config) (Session, error) {
	c, err := f.dial(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return c, nil
}

// dial is the shared dial path; it returns the concrete *conn so both Dial and
// Open can widen it to their interface.
func (f *factory) dial(ctx context.Context, cfg Config) (*conn, error) {
	switch cfg.Security {
	case SecurityTLS:
		return f.dialTLS(ctx, cfg)
	case SecurityStartTLS:
		return f.dialStartTLS(ctx, cfg)
	case SecurityNone:
		return f.dialPlain(ctx, cfg)
	default:
		return nil, fmt.Errorf("imapc: unknown security mode %q", cfg.Security)
	}
}

// dialTLS does implicit TLS through the connector (which handshakes and
// verifies the certificate) and reads the greeting.
func (f *factory) dialTLS(ctx context.Context, cfg Config) (*conn, error) {
	raw, err := f.conn.DialTLS(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	if err != nil {
		return nil, err
	}

	return f.newClient(raw)
}

// dialStartTLS dials plaintext, then hands the connection to go-imap's STARTTLS
// upgrade with netguard's fixed tls.Config. Nothing is authenticated before the
// upgrade; a server that does not offer STARTTLS fails here with ErrNoSTARTTLS
// and no LOGIN is written.
func (f *factory) dialStartTLS(ctx context.Context, cfg Config) (*conn, error) {
	raw, err := f.conn.DialVetted(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	if err != nil {
		return nil, err
	}

	c := &conn{}

	// DebugWriter stays nil: it would tee the LOGIN command and password
	// (SPEC.md §5.2, TESTING.md §8.2). The unilateral handler is installed at
	// construction; the library offers no later-assignment path, so it forwards
	// to whichever handler a later Idle registers (plan-review note 2).
	client, err := imapclient.NewStartTLS(raw, &imapclient.Options{
		TLSConfig:             f.conn.TLSConfig(cfg.Host),
		UnilateralDataHandler: c.unilateralHandler(),
	})
	if err != nil {
		_ = raw.Close()

		return nil, classifyStartTLS(err)
	}

	if err := client.WaitGreeting(); err != nil {
		_ = client.Close()

		return nil, err
	}

	c.client = client

	return c, nil
}

// dialPlain connects plaintext with no upgrade. Only the dev + loopback path
// reaches it (SPEC.md §4); it is still guard-checked.
func (f *factory) dialPlain(ctx context.Context, cfg Config) (*conn, error) {
	raw, err := f.conn.DialVetted(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	if err != nil {
		return nil, err
	}

	return f.newClient(raw)
}

// newClient wraps an already-secured net.Conn and reads the greeting.
func (f *factory) newClient(raw net.Conn) (*conn, error) {
	c := &conn{}

	// DebugWriter stays nil unconditionally (it prints LOGIN). The unilateral
	// handler is installed here because Options is only read at construction.
	client := imapclient.New(raw, &imapclient.Options{
		UnilateralDataHandler: c.unilateralHandler(),
	})

	if err := client.WaitGreeting(); err != nil {
		_ = client.Close()

		return nil, err
	}

	c.client = client

	return c, nil
}

// classifyStartTLS turns a NewStartTLS failure into the right sentinel: a server
// NO is ErrNoSTARTTLS (the STARTTLS command was refused), and a TLS handshake
// failure is classified exactly as netguard classifies its own handshakes, so
// certificate problems stay ErrCertificate.
func classifyStartTLS(err error) error {
	var imapErr *imap.Error
	if errors.As(err, &imapErr) {
		return fmt.Errorf("%w: %w", ErrNoSTARTTLS, err)
	}

	return netguard.ClassifyHandshake(err)
}
