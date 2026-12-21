package imgfetch

import (
	"context"
	"crypto/tls"
	"errors"
	"net"
	"net/netip"
	"strings"
	"sync"
	"testing"

	"velo/internal/netguard"
	"velo/internal/netguard/netguardtest"
	"velo/internal/testsupport"
	"velo/internal/testsupport/testca"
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

// newRedirectFetcher builds a configured fetcher and its dialer from one CA.
// Each dial receives its zero-based hop number, so one fake server can script
// the whole redirect chain. A negative hops value uses New's default budget.
func newRedirectFetcher(t *testing.T, hops int, response func(hop int, c net.Conn)) (*Fetcher, *netguardtest.FakeDialer) {
	t.Helper()

	ca := testca.New(t)
	serverConfig := &tls.Config{
		Certificates: []tls.Certificate{
			ca.Leaf(t, "img.example.test"),
			ca.Leaf(t, "cdn.example.test"),
		},
		MinVersion: tls.VersionTLS12,
	}
	var (
		wg     sync.WaitGroup
		clock  = testsupport.NewClock(t)
		mu     sync.Mutex
		call   int
		dialer *netguardtest.FakeDialer
	)
	t.Cleanup(wg.Wait)

	dialer = netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		client, server := net.Pipe()
		mu.Lock()
		hop := call
		call++
		mu.Unlock()

		wg.Add(1)

		go func() {
			defer wg.Done()

			tlsServer := tls.Server(server, serverConfig)
			if err := tlsServer.Handshake(); err != nil {
				_ = tlsServer.Close()

				return
			}

			defer func() { _ = server.Close() }()
			response(hop, tlsServer)
		}()

		return client, nil
	})

	resolver := netguardtest.NewFakeResolver().
		Set("img.example.test", netip.MustParseAddr("93.184.216.34")).
		Set("cdn.example.test", netip.MustParseAddr("93.184.216.35")).
		Set("private.example.test", netip.MustParseAddr("10.0.0.1"))
	conn := netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer, RootCAs: ca.Pool()})

	if hops < 0 {
		return New(conn, clock), dialer
	}

	return WithRedirectHops(conn, clock, hops), dialer
}

// redirectTLSResponder answers the first hop with a same-scheme redirect to
// cdn.example.test. A supplied final body is returned as an image on hop one;
// otherwise hop one redirects again so the hop budget can be exceeded.
func redirectTLSResponder(finalBody []byte) func(hop int, c net.Conn) {
	return func(hop int, c net.Conn) {
		readRequest(c, func(c net.Conn) {
			if hop == 0 {
				_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))

				return
			}

			if len(finalBody) == 0 {
				_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://cdn.example.test/c.png\r\nContent-Length: 0\r\n\r\n"))

				return
			}

			_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 12\r\n\r\n" + string(finalBody)))
		})
	}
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

// TestFetchRefusesRedirectWithZeroBudget proves a 3xx is refused when the
// operator sets the hop budget to zero.
func TestFetchRefusesRedirectWithZeroBudget(t *testing.T) {
	t.Parallel()

	f, dialer := newRedirectFetcher(t, 0, func(_ int, c net.Conn) {
		readRequest(c, func(c net.Conn) {
			_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))
		})
	})

	_, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png")
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("Fetch(redirect) = %v, want ErrRefused", err)
	}

	if got := err.Error(); !strings.Contains(got, "redirect budget exhausted") || strings.Contains(got, "example.test") {
		t.Errorf("Fetch(redirect) reason = %q", got)
	}

	if got := dialer.Dialed(); len(got) != 1 {
		t.Errorf("redirect with zero budget dialed %v, want only the initial request", got)
	}
}

// TestFetchFollowsRedirectThroughGuard proves a configured redirect is a fresh
// guarded request: the new host is resolved, vetted and dialed by address.
func TestFetchFollowsRedirectThroughGuard(t *testing.T) {
	t.Parallel()

	png := []byte("\x89PNG\r\n\x1a\n....")
	f, _ := newRedirectFetcher(t, 1, redirectTLSResponder(png))

	body, contentType, err := f.Fetch(context.Background(), "https://img.example.test/a.png")
	if err != nil {
		t.Fatalf("Fetch(redirect) = %v", err)
	}

	if string(body) != string(png) || contentType != "image/png" {
		t.Errorf("Fetch = (%q, %q), want the png", body, contentType)
	}
}

// TestFetchFollowsDefaultRedirectBudget proves New follows two redirects and
// refuses a third: three requests are made and the fourth 3xx is not followed.
func TestFetchFollowsDefaultRedirectBudget(t *testing.T) {
	t.Parallel()

	f, dialer := newRedirectFetcher(t, -1, func(hop int, c net.Conn) {
		readRequest(c, func(c net.Conn) {
			if hop < 3 {
				_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))

				return
			}

			_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://cdn.example.test/c.png\r\nContent-Length: 0\r\n\r\n"))
		})
	})

	_, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png")
	if !errors.Is(err, ErrRefused) {
		t.Fatalf("Fetch(default redirect budget) = %v, want ErrRefused", err)
	}

	if got := err.Error(); !strings.Contains(got, "redirect budget exhausted") || strings.Contains(got, "example.test") {
		t.Errorf("reason = %q", got)
	}

	if got := dialer.Dialed(); len(got) != 3 {
		t.Errorf("default redirect budget dialed %v, want three requests", got)
	}
}

// TestFetchFollowsPlainHTTPRedirect proves http redirects go through the plain
// guarded dialer, including across hosts.
func TestFetchFollowsPlainHTTPRedirect(t *testing.T) {
	t.Parallel()

	png := []byte("\x89PNG\r\n\x1a\n....")
	var dialer *netguardtest.FakeDialer
	dialer = netguardtest.NewFakeDialer().SetConnFactory(func() (net.Conn, error) {
		client, server := net.Pipe()

		go func() {
			defer func() { _ = server.Close() }()

			readRequest(server, func(c net.Conn) {
				if len(dialer.Dialed()) == 1 {
					_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: http://cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))

					return
				}

				_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 12\r\n\r\n" + string(png)))
			})
		}()

		return client, nil
	})

	resolver := netguardtest.NewFakeResolver().
		Set("img.example.test", netip.MustParseAddr("93.184.216.34")).
		Set("cdn.example.test", netip.MustParseAddr("93.184.216.35"))
	f := New(netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer}), testsupport.NewClock(t))

	body, contentType, err := f.Fetch(context.Background(), "http://img.example.test/a.png")
	if err != nil {
		t.Fatalf("Fetch(http redirect) = %v", err)
	}

	if string(body) != string(png) || contentType != "image/png" {
		t.Errorf("Fetch = (%q, %q), want the png", body, contentType)
	}

	if got := dialer.Dialed(); len(got) != 2 || got[0] != "93.184.216.34:80" || got[1] != "93.184.216.35:80" {
		t.Errorf("plain redirect dialed %v, want both public addresses on port 80", got)
	}
}

// TestFetchRefusesRedirectSchemeDowngrade proves https never falls back to http.
func TestFetchRefusesRedirectSchemeDowngrade(t *testing.T) {
	t.Parallel()

	f, _ := newRedirectFetcher(t, 2, func(hop int, c net.Conn) {
		readRequest(c, func(c net.Conn) {
			if hop == 0 {
				_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: http://cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))
			}
		})
	})

	if _, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png"); !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch(downgrade) = %v, want ErrRefused", err)
	}
}

// TestFetchRefusesRedirectSchemeUpgrade proves http never upgrades to https.
func TestFetchRefusesRedirectSchemeUpgrade(t *testing.T) {
	t.Parallel()

	dialer := serve(t, func(c net.Conn) {
		readRequest(c, func(c net.Conn) {
			_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))
		})
	})
	resolver := netguardtest.NewFakeResolver().
		Set("img.example.test", netip.MustParseAddr("93.184.216.34")).
		Set("cdn.example.test", netip.MustParseAddr("93.184.216.35"))
	f := New(netguard.New(netguard.Config{Resolver: resolver, Dialer: dialer}), testsupport.NewClock(t))

	_, _, err := f.Fetch(context.Background(), "http://img.example.test/a.png")
	if !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch(upgrade) = %v, want ErrRefused", err)
	}

	if got := err.Error(); !strings.Contains(got, "redirect scheme change") || strings.Contains(got, "example.test") {
		t.Errorf("Fetch(upgrade) reason = %q", got)
	}

	if got := dialer.Dialed(); len(got) != 1 {
		t.Errorf("redirect upgrade dialed %v, want only the initial request", got)
	}
}

// TestFetchRefusesBadRedirectLocations proves redirects with missing,
// non-http, non-default-port, or protocol-relative targets are refused before
// any follow-up dial, with a reason that names neither URL nor host.
func TestFetchRefusesBadRedirectLocations(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"missing location":  "",
		"non-http scheme":   "ftp://cdn.example.test/b.png",
		"non-default port":  "https://cdn.example.test:8443/b.png",
		"protocol-relative": "//cdn.example.test/b.png",
	}

	for name, location := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			f, dialer := newRedirectFetcher(t, 2, func(hop int, c net.Conn) {
				readRequest(c, func(c net.Conn) {
					if hop != 0 {
						return
					}

					if location == "" {
						_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nContent-Length: 0\r\n\r\n"))

						return
					}

					_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: " + location + "\r\nContent-Length: 0\r\n\r\n"))
				})
			})

			_, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png")
			if !errors.Is(err, ErrRefused) {
				t.Fatalf("Fetch(%s) = %v, want ErrRefused", name, err)
			}

			wantReason := "redirect unsupported target"
			if location == "" {
				wantReason = "redirect missing location"
			}

			if got := err.Error(); !strings.Contains(got, wantReason) || strings.Contains(got, "example.test") {
				t.Errorf("Fetch(%s) reason = %q", name, got)
			}

			if got := dialer.Dialed(); len(got) != 1 {
				t.Errorf("Fetch(%s) dialed %v, want only the initial request", name, got)
			}
		})
	}
}

// TestFetchStripsRedirectUserinfo proves userinfo on a Location target cannot
// inject an Authorization header into the follow-up request.
func TestFetchStripsRedirectUserinfo(t *testing.T) {
	t.Parallel()

	png := []byte("\x89PNG\r\n\x1a\n....")
	seen := make(chan string, 1)
	f, _ := newRedirectFetcher(t, 1, func(hop int, c net.Conn) {
		buf := make([]byte, 4096)
		n := 0

		for {
			got, err := c.Read(buf[n:])
			if err != nil {
				return
			}

			n += got
			if containsHeaderEnd(buf[:n]) {
				break
			}
		}

		if hop == 0 {
			_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://user:pass@cdn.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))

			return
		}

		seen <- string(buf[:n])
		_, _ = c.Write([]byte("HTTP/1.1 200 OK\r\nContent-Length: 12\r\n\r\n" + string(png)))
	})

	if _, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png"); err != nil {
		t.Fatalf("Fetch(userinfo redirect) = %v", err)
	}

	req := <-seen
	if strings.Contains(strings.ToLower(req), "authorization:") {
		t.Errorf("redirect target injected Authorization header:\n%s", req)
	}
}

// TestFetchRefusesPrivateRedirect proves the redirect target still goes through
// the guard, which refuses a private address unconditionally.
func TestFetchRefusesPrivateRedirect(t *testing.T) {
	t.Parallel()

	f, dialer := newRedirectFetcher(t, 2, func(hop int, c net.Conn) {
		readRequest(c, func(c net.Conn) {
			if hop == 0 {
				_, _ = c.Write([]byte("HTTP/1.1 302 Found\r\nLocation: https://private.example.test/b.png\r\nContent-Length: 0\r\n\r\n"))
			}
		})
	})

	if _, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png"); !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch(private redirect) = %v, want ErrRefused", err)
	}

	if got := dialer.Dialed(); len(got) != 1 {
		t.Errorf("private redirect dialed %v, want only the initial public request", got)
	}
}

// TestFetchRedirectHopsZeroRefuses proves the operator knob disables following.
func TestFetchRedirectHopsZeroRefuses(t *testing.T) {
	t.Parallel()

	f, _ := newRedirectFetcher(t, 0, redirectTLSResponder(nil))

	if _, _, err := f.Fetch(context.Background(), "https://img.example.test/a.png"); !errors.Is(err, ErrRefused) {
		t.Errorf("Fetch(zero hops) = %v, want ErrRefused", err)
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
