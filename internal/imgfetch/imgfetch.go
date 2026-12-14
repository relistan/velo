// Package imgfetch is the guarded remote-image fetcher behind /api/img (017,
// SPEC §13.3). It is the only package besides netguard that opens an outbound
// HTTP connection, and it does so through netguard's fetch-scoped dial: the
// guard's address rules only (never the mail-server allowlists), resolve once,
// dial the vetted address, verify TLS with the operator's trust pool.
//
// It fetches GET only, sends no cookies or referrer, refuses redirects and
// non-default ports, enforces a clock-driven 10 s deadline and a 10 MiB cap, and
// returns only responses whose sniffed type is an image.
package imgfetch

import (
	"context"
	"errors"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/url"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/netguard"
)

// Timeout is the SPEC §13.3 fetch budget.
const Timeout = 10 * time.Second

// MaxBytes is the SPEC §13.3 response cap; an over-cap body fails, never
// truncates.
const MaxBytes = 10 << 20

// Clock is the time seam the fetcher needs: a current instant and a timer the
// unit test advances deterministically (like worker.Clock, TESTING §3.1/§4.5).
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) clockwork.Timer
}

// ErrRefused closes every fetch failure to one opaque outcome, so a caller
// cannot use the proxy to probe internal hosts.
var ErrRefused = errors.New("imgfetch: refused")

// Fetcher fetches guarded remote images through one netguard connector.
type Fetcher struct {
	conn  *netguard.Connector
	clock Clock
}

// New builds a Fetcher. A nil connector or clock fails closed on every fetch.
func New(conn *netguard.Connector, clock Clock) *Fetcher {
	return &Fetcher{conn: conn, clock: clock}
}

// Fetch retrieves rawURL and returns its bytes and sniffed content type. Every
// failure is ErrRefused; a non-image response is refused.
func (f *Fetcher) Fetch(ctx context.Context, rawURL string) ([]byte, string, error) {
	if f.conn == nil || f.clock == nil {
		return nil, "", ErrRefused
	}

	u, err := url.Parse(rawURL)
	if err != nil || u.Hostname() == "" {
		return nil, "", ErrRefused
	}

	port, secure, ok := endpointPort(u)
	if !ok {
		return nil, "", ErrRefused
	}

	ctx, cancel := context.WithCancel(ctx)
	defer cancel()

	timer := f.clock.NewTimer(Timeout)
	defer timer.Stop()

	go func() {
		select {
		case <-timer.Chan():
			cancel()
		case <-ctx.Done():
		}
	}()

	body, contentType, err := f.do(ctx, u, port, secure)
	if err != nil {
		return nil, "", ErrRefused
	}

	return body, contentType, nil
}

// endpointPort returns the port and TLS mode for u, refusing an explicit port
// that is not the scheme default (SPEC §13.3: 80/443 by construction).
func endpointPort(u *url.URL) (port int, secure, ok bool) {
	switch u.Scheme {
	case "https":
		port, secure = 443, true
	case "http":
		port, secure = 80, false
	default:
		return 0, false, false
	}

	if p := u.Port(); p != "" {
		var n int
		if _, err := fmt.Sscanf(p, "%d", &n); err != nil || n != port {
			return 0, false, false
		}
	}

	return port, secure, true
}

// do performs the GET through a transport whose dial goes through the guard.
func (f *Fetcher) do(ctx context.Context, u *url.URL, port int, secure bool) ([]byte, string, error) {
	host := u.Hostname()

	transport := &http.Transport{
		DisableKeepAlives:      true,
		DisableCompression:     true,
		MaxResponseHeaderBytes: 1 << 16,
	}

	if secure {
		// DialFetch performs the verified TLS handshake itself, so the
		// transport must not wrap the connection again.
		transport.DialTLSContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return f.conn.DialFetch(ctx, host, port)
		}
	} else {
		transport.DialContext = func(ctx context.Context, _, _ string) (net.Conn, error) {
			return f.conn.DialFetchPlain(ctx, host, port)
		}
	}

	client := &http.Client{
		Transport: transport,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
	}

	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, "", ErrRefused
	}

	req.Header.Set("User-Agent", "")
	req.Header.Set("Accept", "image/*")
	req.Header.Set("Referer", "")

	resp, err := client.Do(req)
	if err != nil {
		return nil, "", ErrRefused
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode < 200 || resp.StatusCode >= 300 {
		return nil, "", ErrRefused
	}

	limited := io.LimitReader(resp.Body, MaxBytes+1)

	body, err := io.ReadAll(limited)
	if err != nil || len(body) > MaxBytes {
		return nil, "", ErrRefused
	}

	contentType := http.DetectContentType(body)
	if len(contentType) < len("image/") || contentType[:len("image/")] != "image/" {
		return nil, "", ErrRefused
	}

	return body, contentType, nil
}
