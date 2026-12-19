package imgfetch

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"testing"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
	"velo/internal/testsupport"
)

// This file drives the guarded image fetcher (017, plan §5): the clock-driven
// timeout, scheme/port rules, redirect refusal and image-only responses. It uses
// an in-memory net.Pipe, never a socket.

// serve returns a FakeDialer whose server goroutine answers with raw HTTP bytes.
func serve(t *testing.T, response func(net.Conn)) *netguardtest.FakeDialer {
	t.Helper()

	return netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		client, server := net.Pipe()

		go func() {
			defer func() { _ = server.Close() }()
			response(server)
		}()

		return client, nil
	})
}

// newFetcher builds a Fetcher over a global resolver for img.example.test.
func newFetcher(t *testing.T, dialer netguard.Dialer) *Fetcher {
	t.Helper()

	resolver := netguardtest.NewFakeResolver().Set("img.example.test", netip.MustParseAddr("93.184.216.34"))
	conn := netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer})

	return New(conn, testsupport.NewClock(t))
}

// readRequest drains the client request (through the blank line) then lets the
// responder write.
func readRequest(c net.Conn, write func(net.Conn)) {
	buf := make([]byte, 4096)
	for {
		n, err := c.Read(buf)
		if err != nil {
			return
		}

		if n > 0 && (containsHeaderEnd(buf[:n])) {
			break
		}
	}

	write(c)
}

func containsHeaderEnd(b []byte) bool {
	for i := 0; i+3 < len(b); i++ {
		if b[i] == '\r' && b[i+1] == '\n' && b[i+2] == '\r' && b[i+3] == '\n' {
			return true
		}
	}

	return false
}

// TestFetchRefusesNonDefaultPort proves an explicit non-default port and a
// non-http(s) scheme are refused before any dial (plan §2.3).
func TestFetchRefusesNonDefaultPort(t *testing.T) {
	t.Parallel()

	f := newFetcher(t, netguardtest.NewFakeDialer())

	for _, raw := range []string{
		"https://img.example.test:8443/a.png",
		"http://img.example.test:8080/a.png",
		"ftp://img.example.test/a.png",
		"https:///a.png",
	} {
		if _, _, err := f.Fetch(context.Background(), raw); !errors.Is(err, ErrRefused) {
			t.Errorf("Fetch(%q) = %v, want ErrRefused", raw, err)
		}
	}
}

// TestFetchReturnsOnlyImages proves an image response is returned with its
// sniffed type and a non-image body is refused (plan §5).
func TestFetchReturnsOnlyImages(t *testing.T) {
	t.Parallel()

	png := []byte("\x89PNG\r\n\x1a\n....")
	dialer := serve(t, func(c net.Conn) {
		readRequest(c, func(c net.Conn) {
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 12\r\n\r\n" + string(png)))
		})
	})

	f := newFetcher(t, dialer)

	body, ct, err := f.Fetch(context.Background(), "http://img.example.test/a.png")
	if err != nil {
		t.Fatalf("Fetch(image) = %v", err)
	}

	if string(body) != string(png) || ct != "image/png" {
		t.Errorf("Fetch = (%q, %q), want the png", body, ct)
	}

	htmlDialer := serve(t, func(c net.Conn) {
		readRequest(c, func(c net.Conn) {
			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 17\r\n\r\n<html>not image</html>"))
		})
	})

	if _, _, err := newFetcher(t, htmlDialer).Fetch(context.Background(), "http://img.example.test/a"); !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch(non-image) = %v, want ErrRefused", err)
	}
}

// TestFetchRefusesRedirect proves a 3xx is refused and not followed (plan §2.3).
func TestFetchRefusesRedirect(t *testing.T) {
	t.Parallel()

	dialer := serve(t, func(c net.Conn) {
		readRequest(c, func(c net.Conn) {
			_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: http://evil.example.test/x\r\nContent-Length: 0\r\n\r\n"))
		})
	})

	_, _, err := newFetcher(t, dialer).Fetch(context.Background(), "http://img.example.test/a.png")
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("Fetch(redirect) = %v, want ErrRefused", err)
	}

	// The reason names the redirect for the operator's log, and never the host.
	if got := err.Error(); !strings.Contains(got, "redirect not followed (status 302)") || strings.Contains(got, "example.test") {
		t.Errorf("Fetch(redirect) reason = %q", got)
	}
}

// TestFetchTimeoutAdvancingClock proves the deadline is clock-driven: advancing
// the shared fake clock cancels the fetch without waiting on real time (plan §5).
func TestFetchTimeoutAdvancingClock(t *testing.T) {
	t.Parallel()

	// The server accepts the connection but never answers, so only the clock
	// deadline can end the fetch.
	dialer := serve(t, func(c net.Conn) {
		buf := make([]byte, 4096)
		for {
			if _, err := c.Read(buf); err != nil {
				return
			}
		}
	})

	clock := testsupport.NewClock(t)
	resolver := netguardtest.NewFakeResolver().Set("img.example.test", netip.MustParseAddr("93.184.216.34"))
	f := New(netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer}), clock)

	done := make(chan error, 1)

	go func() {
		_, _, err := f.Fetch(context.Background(), "http://img.example.test/a.png")
		done <- err
	}()

	// Wait until the fetcher has armed its timer, then advance past the deadline.
	waitTimer(t, clock)
	clock.Advance(Timeout + 1)

	if err := testsupport.Await(t, done, testsupport.DefaultTimeout); !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch(timeout) = %v, want ErrRefused", err)
	}
}

// waitTimer blocks until the fake clock has at least one waiter (the armed
// fetch timer), without sleeping.
func waitTimer(t *testing.T, clock interface {
	BlockUntilContext(context.Context, int) error
}) {
	t.Helper()

	done := make(chan struct{})

	go func() {
		_ = clock.BlockUntilContext(context.Background(), 1)
		close(done)
	}()

	testsupport.Await(t, done, testsupport.DefaultTimeout)
}
