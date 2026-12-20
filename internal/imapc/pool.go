package imapc

import (
	"context"
	"errors"
	"fmt"
	"sync"
)

// Role names a connection lane. Velo keeps three long-lived IMAP connections per
// user, in exactly these three lanes, plus the bounded part-fetch connections of
// pool_parts.go (SPEC.md §6.5).
type Role int

const (
	// RoleIdle holds SELECT INBOX + IDLE.
	RoleIdle Role = iota
	// RoleForeground serves user-driven work; it never waits behind background.
	RoleForeground
	// RoleBackground does initial sync, backfill and body fetching.
	RoleBackground
)

// String names a role for logs and tests.
func (r Role) String() string {
	switch r {
	case RoleIdle:
		return "idle"
	case RoleForeground:
		return "foreground"
	case RoleBackground:
		return "background"
	default:
		return fmt.Sprintf("role(%d)", int(r))
	}
}

// numRoles is the fixed lane count; part fetches never use a lane, so a part
// fetch can neither wait behind nor delay one.
const numRoles = 3

// Pool is a user's IMAP connection budget (SPEC.md §6.5): three lanes plus up to
// MaxPartConns part-fetch connections (AcquirePart). Each lane
// is a lazily dialled, lazily authenticated, exclusive lease with its own
// mutex, so a foreground acquire never blocks behind background work. A dropped
// lane is redialled on the next acquire; there is no backoff here (011's) and
// the pool reads no clock (TESTING.md §11.5). It is safe for concurrent use.
type Pool struct {
	opener Opener
	cfg    Config
	user   string
	pass   string

	lanes [numRoles]*lane

	// parts is the bounded part-fetch connection set (pool_parts.go).
	parts partSet

	// done is closed by Close, waking every AcquirePart waiter.
	done chan struct{}

	// closeMu guards closed and the conns registry. conns holds every live
	// connection, lane or part, so Close drains them all.
	closeMu sync.Mutex
	closed  bool
	conns   map[Session]struct{}
}

// lane holds one role's connection state and its own mutex. The mutex is locked
// for the whole lifetime of a lease (Acquire locks it, Release unlocks it), so a
// lane is exclusive: a second acquire for the same role blocks until Release,
// and each lane's mutex is independent, so foreground never waits behind
// background.
type lane struct {
	role Role
	mu   sync.Mutex
	sess Session
}

// Lease is one exclusive checkout of a lane. Release returns it; Poison marks
// the lane's connection dead so the next acquire redials.
type Lease struct {
	pool     *Pool
	lane     *lane
	sess     Session
	poisoned bool
}

// NewPool builds a pool for one user. It dials nothing until the first Acquire.
// user/pass are held only for reconnect and never logged (P2).
func NewPool(op Opener, cfg Config, user, pass string) *Pool {
	p := &Pool{
		opener: op,
		cfg:    cfg,
		user:   user,
		pass:   pass,
		conns:  make(map[Session]struct{}),
		done:   make(chan struct{}),
		parts:  newPartSet(),
	}
	for i := range p.lanes {
		p.lanes[i] = &lane{role: Role(i)}
	}

	return p
}

// Acquire checks out the lane for role. The first acquire dials, logs in and
// applies CheckRequired; later acquires reuse the live connection. A lane is
// exclusive: a second acquire for the same role blocks until Release. An auth
// refusal returns ErrAuthFailed; a transport failure drops the lane and returns
// the error (redial happens on the next acquire).
func (p *Pool) Acquire(ctx context.Context, role Role) (*Lease, error) {
	if int(role) < 0 || int(role) >= numRoles {
		return nil, fmt.Errorf("imapc: unknown role %d", int(role))
	}

	l := p.lanes[role]

	// The lane mutex stays held until Release, which is what makes the lane
	// exclusive for the duration of the checkout.
	l.mu.Lock()

	if p.isClosed() {
		l.mu.Unlock()

		return nil, ErrPoolClosed
	}

	if l.sess == nil {
		sess, err := p.connect(ctx)
		if err != nil {
			l.mu.Unlock()

			return nil, err
		}

		l.sess = sess
	}

	return &Lease{pool: p, lane: l, sess: l.sess}, nil
}

// connect dials, logs in and gates a fresh connection. It is called with the
// lane mutex held; on any failure nothing is registered.
func (p *Pool) connect(ctx context.Context) (Session, error) {
	sess, err := p.opener.Open(ctx, p.cfg)
	if err != nil {
		return nil, err
	}

	if err := sess.Login(ctx, p.user, p.pass); err != nil {
		_ = sess.Close()

		return nil, err
	}

	if err := CheckRequired(sess.Capabilities()); err != nil {
		_ = sess.Close()

		return nil, err
	}

	if !p.register(sess) {
		_ = sess.Close()

		return nil, ErrPoolClosed
	}

	return sess, nil
}

// Session returns the lease's live session.
func (l *Lease) Session() Session { return l.sess }

// Release returns the lane, unlocking it for the next acquire. If the lease was
// poisoned, the lane's connection is dropped so the next acquire redials.
func (l *Lease) Release() {
	if l.poisoned && l.lane.sess != nil {
		l.pool.drop(l.lane.sess)
		l.lane.sess = nil
	}

	l.lane.mu.Unlock()
}

// Poison marks the lane's connection dead: the next acquire redials. It does not
// close the connection immediately; Release does (so the caller can still read
// a final error from it).
func (l *Lease) Poison() { l.poisoned = true }

// ErrPoolClosed reports an Acquire or AcquirePart after Close.
var ErrPoolClosed = errors.New("imapc: pool closed")

// Close closes every lane and part connection and joins any running IDLE, then
// marks the pool closed, waking any AcquirePart waiters with ErrPoolClosed. It
// is safe to call more than once. It does not take the per-lane mutexes (a held
// lease owns one); it drains the connection registry instead, so it never blocks
// on an outstanding lease.
func (p *Pool) Close() error {
	p.closeMu.Lock()

	if p.closed {
		p.closeMu.Unlock()

		return nil
	}

	p.closed = true
	close(p.done)

	conns := p.conns
	p.conns = make(map[Session]struct{})

	p.closeMu.Unlock()

	p.parts.clear()

	var errs []error

	for sess := range conns {
		if err := sess.Close(); err != nil {
			errs = append(errs, err)
		}
	}

	return errors.Join(errs...)
}

// isClosed reports whether Close has run.
func (p *Pool) isClosed() bool {
	p.closeMu.Lock()
	defer p.closeMu.Unlock()

	return p.closed
}

// register records sess for Close to drain. It returns false if the pool closed
// concurrently.
func (p *Pool) register(sess Session) bool {
	p.closeMu.Lock()
	defer p.closeMu.Unlock()

	if p.closed {
		return false
	}

	p.conns[sess] = struct{}{}

	return true
}

// drop closes and forgets a lane's connection.
func (p *Pool) drop(sess Session) {
	p.closeMu.Lock()
	delete(p.conns, sess)
	p.closeMu.Unlock()

	_ = sess.Close()
}
