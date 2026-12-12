package imapc

import (
	"context"
	"errors"
	"fmt"
	"net"
	"sort"
	"sync"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"

	"velo/internal/netguard"
)

// Factory dials an IMAP server through the network guard. It is the real
// implementation of Factory; tests use a fake that replaces the whole boundary
// (TESTING.md §5.2).
type factory struct {
	conn *netguard.Connector
}

// NewFactory builds the real Factory over a network-guard connector. cmd/velo
// constructs the connector with the operator's policy and trust pool.
func NewFactory(conn *netguard.Connector) Factory {
	return &factory{conn: conn}
}

// Dial connects, secures the connection per cfg.Security, reads the greeting and
// returns the live connection. Trust is always established before any
// authentication byte is written (SPEC.md §6.1): on the STARTTLS path the
// connection is upgraded before a Conn exists to log in on.
func (f *factory) Dial(ctx context.Context, cfg Config) (Conn, error) {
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
func (f *factory) dialTLS(ctx context.Context, cfg Config) (Conn, error) {
	raw, err := f.conn.DialTLS(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	if err != nil {
		return nil, err
	}

	return f.newClient(raw, cfg.Host)
}

// dialStartTLS dials plaintext, then hands the connection to go-imap's STARTTLS
// upgrade with netguard's fixed tls.Config. Nothing is authenticated before the
// upgrade; a server that does not offer STARTTLS fails here with ErrNoSTARTTLS
// and no LOGIN is written.
func (f *factory) dialStartTLS(ctx context.Context, cfg Config) (Conn, error) {
	raw, err := f.conn.DialVetted(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	if err != nil {
		return nil, err
	}

	// DebugWriter stays nil: it would tee the LOGIN command and password
	// (SPEC.md §5.2, TESTING.md §8.2).
	client, err := imapclient.NewStartTLS(raw, &imapclient.Options{TLSConfig: f.conn.TLSConfig(cfg.Host)})
	if err != nil {
		_ = raw.Close()

		return nil, classifyStartTLS(err)
	}

	if err := client.WaitGreeting(); err != nil {
		_ = client.Close()

		return nil, err
	}

	return &conn{client: client}, nil
}

// dialPlain connects plaintext with no upgrade. Only the dev + loopback path
// reaches it (SPEC.md §4); it is still guard-checked.
func (f *factory) dialPlain(ctx context.Context, cfg Config) (Conn, error) {
	raw, err := f.conn.DialVetted(ctx, cfg.Host, cfg.Port, cfg.Trusted)
	if err != nil {
		return nil, err
	}

	return f.newClient(raw, cfg.Host)
}

// newClient wraps an already-secured net.Conn and reads the greeting.
func (f *factory) newClient(raw net.Conn, host string) (Conn, error) {
	// DebugWriter stays nil unconditionally (it prints LOGIN).
	client := imapclient.New(raw, &imapclient.Options{})

	if err := client.WaitGreeting(); err != nil {
		_ = client.Close()

		return nil, err
	}

	return &conn{client: client}, nil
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

// conn is a live IMAP connection backed by go-imap.
type conn struct {
	client *imapclient.Client

	mu     sync.Mutex
	closed bool
}

// Login sends LOGIN and waits for the result. A server refusal collapses to
// ErrAuthFailed; transport errors are returned unchanged.
func (c *conn) Login(ctx context.Context, username, password string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	if err := c.client.Login(username, password).Wait(); err != nil {
		var imapErr *imap.Error
		if errors.As(err, &imapErr) {
			return ErrAuthFailed
		}

		return err
	}

	return nil
}

// Capabilities converts the library's capability set into Velo's slice.
func (c *conn) Capabilities() Capabilities {
	set := c.client.Caps()

	raw := make([]string, 0, len(set))
	for cap := range set {
		raw = append(raw, string(cap))
	}

	sort.Strings(raw)

	return fromRaw(raw)
}

// Close closes the connection. go-imap's Close already ignores the expected
// closed-pipe errors; anything else surfaces. A second call is a no-op that
// returns nil, so callers can defer Close without tracking whether they already
// closed (the sign-in service closes explicitly and the goroutine may too).
func (c *conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()

		return nil
	}

	c.closed = true

	c.mu.Unlock()

	return c.client.Close()
}
