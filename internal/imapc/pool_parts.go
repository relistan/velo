package imapc

import (
	"context"
	"sync"
)

// MaxPartConns is the most part-fetch connections a user holds at once (SPEC.md
// §6.5). It matches a browser's six connections per host, so the browser's
// queue of inline-image requests drains in parallel instead of behind one
// connection. With the three lanes a user has at most nine IMAP connections,
// inside Dovecot's default of ten per user and IP.
const MaxPartConns = 6

// partSet is the pool's part-fetch connection set: a counting semaphore capping
// the leases, and a stack of connections that are logged in but unleased. A
// connection is dialled only when a lease finds the stack empty, so a user who
// never opens an attachment or inline image never holds one.
type partSet struct {
	// sem holds one token per outstanding lease; its capacity is the cap.
	sem chan struct{}

	// mu guards idle. It is never held across a dial or a close.
	mu   sync.Mutex
	idle []Session
}

func newPartSet() partSet {
	return partSet{sem: make(chan struct{}, MaxPartConns)}
}

// take pops the most recently used idle connection, if any.
func (ps *partSet) take() Session {
	ps.mu.Lock()
	defer ps.mu.Unlock()

	n := len(ps.idle)
	if n == 0 {
		return nil
	}

	sess := ps.idle[n-1]
	ps.idle[n-1] = nil
	ps.idle = ps.idle[:n-1]

	return sess
}

// clear forgets every idle connection without closing it: Close has already
// drained them through the pool's registry.
func (ps *partSet) clear() {
	ps.mu.Lock()
	ps.idle = nil
	ps.mu.Unlock()
}

// PartLease is one checkout of a part-fetch connection. Unlike a Lease it does
// not own a lane: up to MaxPartConns are outstanding at once, each on its own
// connection. Release returns the connection for reuse; Poison drops it.
type PartLease struct {
	pool     *Pool
	sess     Session
	poisoned bool
	released bool
}

// Session returns the lease's live session, logged in and capability-checked.
func (l *PartLease) Session() Session { return l.sess }

// Poison marks the connection dead: Release closes it instead of reusing it.
func (l *PartLease) Poison() { l.poisoned = true }

// Release returns the lease's token and, unless poisoned or the pool has
// closed, parks the connection for the next AcquirePart. Releasing twice is a
// no-op.
func (l *PartLease) Release() {
	if l.released {
		return
	}

	l.released = true

	p := l.pool

	switch {
	case l.poisoned:
		p.drop(l.sess)
	default:
		// Park under closeMu so a concurrent Close either sees the connection
		// in its registry (and closes it) or this check sees the pool closed.
		p.closeMu.Lock()
		if !p.closed {
			p.parts.mu.Lock()
			p.parts.idle = append(p.parts.idle, l.sess)
			p.parts.mu.Unlock()
		}
		p.closeMu.Unlock()
	}

	<-p.parts.sem
}

// AcquirePart checks out a part-fetch connection. It waits while MaxPartConns
// leases are outstanding (ctx cancellation or Close ends the wait), reuses an
// idle connection when one is parked, and otherwise dials, logs in and gates a
// new one. A dial or login failure releases the slot and returns the error, so
// a refused extra connection never wedges the semaphore. It never touches a
// lane, so lane acquires neither wait for nor delay a part fetch.
func (p *Pool) AcquirePart(ctx context.Context) (*PartLease, error) {
	if p.isClosed() {
		return nil, ErrPoolClosed
	}

	select {
	case p.parts.sem <- struct{}{}:
	case <-ctx.Done():
		return nil, ctx.Err()
	case <-p.done:
		return nil, ErrPoolClosed
	}

	// Close may have raced the token grab; re-check so a closed pool never
	// hands out a lease.
	if p.isClosed() {
		<-p.parts.sem

		return nil, ErrPoolClosed
	}

	sess := p.parts.take()
	if sess == nil {
		var err error

		sess, err = p.connect(ctx)
		if err != nil {
			<-p.parts.sem

			return nil, err
		}
	}

	return &PartLease{pool: p, sess: sess}, nil
}

// CloseIdleParts closes every parked part connection and reports how many it
// closed. Leased connections are untouched. The worker calls it once part
// fetches have been quiet for a while, so a burst of inline images does not
// leave six connections open.
func (p *Pool) CloseIdleParts() int {
	p.parts.mu.Lock()
	idle := p.parts.idle
	p.parts.idle = nil
	p.parts.mu.Unlock()

	for _, sess := range idle {
		p.drop(sess)
	}

	return len(idle)
}

// PartConns reports the part connections currently open: leased plus parked. It
// exists for tests and logs.
func (p *Pool) PartConns() (leased, idle int) {
	p.parts.mu.Lock()
	idle = len(p.parts.idle)
	p.parts.mu.Unlock()

	return len(p.parts.sem), idle
}
