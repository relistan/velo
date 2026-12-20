package worker

import (
	"context"

	"velo/internal/imapc"
)

// redialSession is the background session syncOnce hands to a sync pass. It
// embeds the live lease's Session, so every method forwards to the current
// connection. A server response the library cannot decode (a malformed
// BODYSTRUCTURE, velo-4og) tears the connection down inside go-imap; redial
// swaps in a fresh lease so the pass can continue instead of retrying forever
// against a dead socket.
type redialSession struct {
	imapc.Session

	pool  *imapc.Pool
	lease *imapc.Lease
}

// newRedialSession wraps an already-acquired background lease.
func newRedialSession(pool *imapc.Pool, lease *imapc.Lease) *redialSession {
	return &redialSession{Session: lease.Session(), pool: pool, lease: lease}
}

// redial poisons and releases the current lease, then acquires a fresh
// background connection. The caller bounds ctx so a stalled dial, login or
// capability check cannot pin the worker loop indefinitely. On an acquire
// failure the embedded Session is left at the dead value, so the caller
// surfaces the error and the next pass redials.
func (r *redialSession) redial(ctx context.Context) error {
	if r.lease != nil {
		r.lease.Poison()
		r.lease.Release()
		r.lease = nil
	}

	lease, err := r.pool.Acquire(ctx, imapc.RoleBackground)
	if err != nil {
		return err
	}

	r.lease = lease
	r.Session = lease.Session()

	return nil
}

// release returns the current lease to the pool.
func (r *redialSession) release() {
	if r.lease != nil {
		r.lease.Release()
		r.lease = nil
	}
}
