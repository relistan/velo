package imapc

import (
	"context"
	"errors"
	"sort"
	"sync"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
)

// conn is a live IMAP connection backed by go-imap. It implements both Conn
// (the sign-in boundary) and Session (the worker surface), so a single value is
// handed around after dial.
type conn struct {
	client *imapclient.Client

	mu     sync.Mutex
	closed bool

	// handlerMu guards handler, the UpdateHandler a running IDLE has
	// registered, and activeIdle, the handle Close must join. The library
	// installs the unilateral callbacks only at client construction, so this
	// forwarding shim (unilateralHandler) reads the current handler under the
	// mutex (plan-review note 2).
	handlerMu  sync.Mutex
	handler    UpdateHandler
	activeIdle *idleHandle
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
//
// A running IDLE is stopped and joined first, so Close never leaves the IDLE
// watcher or command goroutine behind (plan §2.2, goleak is the evidence).
func (c *conn) Close() error {
	c.mu.Lock()
	if c.closed {
		c.mu.Unlock()

		return nil
	}

	c.closed = true

	c.mu.Unlock()

	c.handlerMu.Lock()
	h := c.activeIdle
	c.activeIdle = nil
	c.handlerMu.Unlock()

	if h != nil {
		_ = h.Stop()
	}

	return c.client.Close()
}

// setHandler stores (or clears) the UpdateHandler an IDLE run forwards to.
func (c *conn) setHandler(h UpdateHandler) {
	c.handlerMu.Lock()
	c.handler = h
	c.handlerMu.Unlock()
}

// emit forwards one unilateral update to the registered handler, if any. It
// reads the handler under the mutex so a concurrently ending IDLE cannot race.
func (c *conn) emit(u Update) {
	c.handlerMu.Lock()
	h := c.handler
	c.handlerMu.Unlock()

	if h != nil {
		h(u)
	}
}

// unilateralHandler builds the shim installed in imapclient.Options at dial
// time. The library invokes these callbacks from its own goroutine and blocks
// the connection while they run; the shim is deliberately cheap and just
// forwards to whatever handler an IDLE has registered.
func (c *conn) unilateralHandler() *imapclient.UnilateralDataHandler {
	return &imapclient.UnilateralDataHandler{
		Expunge: func(seqNum uint32) {
			c.emit(Update{Kind: UpdateExpunge, SeqNum: seqNum})
		},
		Mailbox: func(data *imapclient.UnilateralDataMailbox) {
			if data.NumMessages != nil {
				c.emit(Update{Kind: UpdateExists, NumMessages: *data.NumMessages})
			}
		},
		Fetch: func(msg *imapclient.FetchMessageData) {
			buf, err := msg.Collect()
			if err != nil {
				return
			}

			c.emit(Update{
				Kind:   UpdateFlags,
				SeqNum: buf.SeqNum,
				UID:    UID(buf.UID),
				Flags:  toFlags(buf.Flags),
			})
		},
	}
}

// idleHandle controls a running IDLE. Stop is idempotent and joins both the
// command goroutine and the context watcher.
type idleHandle struct {
	conn   *conn
	cmd    *imapclient.IdleCommand
	stopCh chan struct{}
	doneCh chan struct{}
	once   sync.Once
	err    error
}

// Idle registers handler, starts IDLE and returns a handle. Updates arrive
// through handler until Stop or ctx cancellation. go-imap restarts IDLE
// internally (~28 min); the handle survives that restarts transparently.
func (c *conn) Idle(ctx context.Context, handler UpdateHandler) (IdleHandle, error) {
	c.setHandler(handler)

	cmd, err := c.client.Idle()
	if err != nil {
		c.setHandler(nil)

		return nil, mapError(err)
	}

	h := &idleHandle{
		conn:   c,
		cmd:    cmd,
		stopCh: make(chan struct{}),
		doneCh: make(chan struct{}),
	}

	c.handlerMu.Lock()
	c.activeIdle = h
	c.handlerMu.Unlock()

	go h.watch(ctx)

	return h, nil
}

// watch stops IDLE when ctx is cancelled, and exits when Stop closes stopCh.
func (h *idleHandle) watch(ctx context.Context) {
	defer close(h.doneCh)

	select {
	case <-ctx.Done():
		h.stop()
	case <-h.stopCh:
		// Stop was called; it will join this goroutine.
	}
}

// stop performs the actual IDLE shutdown once. It closes stopCh, clears the
// handler and the active-handle slot, stops the command and waits for its
// tagged response so no command remains pending on the client.
func (h *idleHandle) stop() {
	h.once.Do(func() {
		close(h.stopCh)
		h.conn.setHandler(nil)

		h.conn.handlerMu.Lock()
		if h.conn.activeIdle == h {
			h.conn.activeIdle = nil
		}
		h.conn.handlerMu.Unlock()

		h.err = h.cmd.Close()
		_ = h.cmd.Wait()
	})
}

// Stop stops IDLE and joins the watcher. It is idempotent.
func (h *idleHandle) Stop() error {
	h.stop()
	<-h.doneCh

	return h.err
}
