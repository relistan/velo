// Package discovertest holds a scripted discover.Resolver for the unit tier
// (TESTING.md §5.1, §5.2). It is maintained like production code: the SRV
// records it returns are the same wire shape net.Resolver produces.
package discovertest

import (
	"context"
	"errors"
	"net"
	"sync"
)

// Query is one lookup the fake saw.
type Query struct {
	Service string
	Proto   string
	Name    string
}

// Resolver is a scripted discover.Resolver. Records are keyed by service name
// and returned error-free; an unknown key is an empty answer, and Err scripts a
// DNS failure for every lookup.
type Resolver struct {
	mu      sync.Mutex
	records map[string][]*net.SRV
	err     error
	queries []Query
}

// New returns an empty fake.
func New() *Resolver {
	return &Resolver{records: make(map[string][]*net.SRV)}
}

// Set installs the SRV answer for one service label (e.g. "_imaps").
func (r *Resolver) Set(service string, addrs ...*net.SRV) *Resolver {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.records[service] = addrs

	return r
}

// Fail makes every lookup return err.
func (r *Resolver) Fail(err error) *Resolver {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.err = err

	return r
}

// Queries returns the lookups seen so far, in order.
func (r *Resolver) Queries() []Query {
	r.mu.Lock()
	defer r.mu.Unlock()

	return append([]Query(nil), r.queries...)
}

// LookupSRV implements discover.Resolver.
func (r *Resolver) LookupSRV(_ context.Context, service, proto, name string) (string, []*net.SRV, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	r.queries = append(r.queries, Query{Service: service, Proto: proto, Name: name})

	if r.err != nil {
		return "", nil, r.err
	}

	return "", r.records[service], nil
}

// ErrNoSuchHost is a convenient DNS error for the "unknown domain" tests.
var ErrNoSuchHost = errors.New("discovertest: no such host")
