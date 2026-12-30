// Package netguardtest holds the fakes netguard's tests and its consumers use
// for the resolver and dialer boundaries (TESTING.md §5.1). They are
// maintained like production code: a FakeResolver can return mixed answers and
// an IPv4-mapped IPv6 address, and a FakeDialer records the exact address it was
// asked to dial.
package netguardtest

import (
	"context"
	"net"
	"net/netip"
	"sync"
)

// FakeResolver is a netguard.Resolver with a scripted answer per host. An
// unknown host resolves to Err, if set, or to an empty answer.
type FakeResolver struct {
	mu      sync.Mutex
	answers map[string][]netip.Addr
	err     error
	calls   []string
}

// NewFakeResolver returns a FakeResolver with an empty answer table.
func NewFakeResolver() *FakeResolver {
	return &FakeResolver{answers: map[string][]netip.Addr{}}
}

// Set makes host resolve to addrs. It is safe to call before the test runs.
func (r *FakeResolver) Set(host string, addrs ...netip.Addr) *FakeResolver {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.answers[host] = addrs

	return r
}

// SetError makes every lookup fail with err.
func (r *FakeResolver) SetError(err error) *FakeResolver {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.err = err

	return r
}

// Calls returns the hosts looked up so far.
func (r *FakeResolver) Calls() []string {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]string(nil), r.calls...)
}

// LookupNetIP implements netguard.Resolver.
func (r *FakeResolver) LookupNetIP(_ context.Context, _, host string) ([]netip.Addr, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.calls = append(r.calls, host)

	if r.err != nil {
		return nil, r.err
	}

	addrs, ok := r.answers[host]
	if !ok {
		return nil, nil
	}

	return append([]netip.Addr(nil), addrs...), nil
}

// FakeDialer is a netguard.Dialer that records the address it was asked to dial
// and returns a conn from the supplied factory. With no factory it returns a
// net.Pipe's client end, which is in-memory and dials nothing.
type FakeDialer struct {
	mu       sync.Mutex
	dialed   []string
	connFunc func() (net.Conn, error)
	err      error
}

// NewFakeDialer returns a FakeDialer whose dials hand back one end of a
// net.Pipe.
func NewFakeDialer() *FakeDialer {
	return &FakeDialer{}
}

// SetConnFactory makes each dial return the conn the factory produces.
func (d *FakeDialer) SetConnFactory(f func() (net.Conn, error)) *FakeDialer {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.connFunc = f

	return d
}

// SetError makes every dial fail with err.
func (d *FakeDialer) SetError(err error) *FakeDialer {
	d.mu.Lock()
	defer d.mu.Unlock()

	d.err = err

	return d
}

// Dialed returns the addresses dialed so far.
func (d *FakeDialer) Dialed() []string {
	d.mu.Lock()
	defer d.mu.Unlock()

	return append([]string(nil), d.dialed...)
}

// DialContext implements netguard.Dialer.
func (d *FakeDialer) DialContext(_ context.Context, _, address string) (net.Conn, error) {
	d.mu.Lock()
	d.dialed = append(d.dialed, address)
	factory := d.connFunc
	err := d.err
	d.mu.Unlock()

	if err != nil {
		return nil, err
	}

	if factory != nil {
		return factory()
	}

	client, server := net.Pipe()

	// Close the far end so a caller that writes or handshakes does not block;
	// unit tests that need a live peer provide their own factory.
	_ = server.Close()

	return client, nil
}

// LookupSRV implements discover.Resolver: no host advertises a service.
func (r *FakeResolver) LookupSRV(_ context.Context, _, _, name string) (string, []*net.SRV, error) {
	return "", nil, &net.DNSError{Err: "no such host", Name: name, IsNotFound: true}
}
