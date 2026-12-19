package events

import "sync"

// Hub is the per-user, in-memory event bus. A Hub is safe for concurrent use.
//
// Ownership rule (plan §2): only Close closes a subscriber's channel. Cancel
// merely removes the subscriber, so a cancel-then-Close never double-closes and
// a cancelled handler is never left blocked forever.
type Hub struct {
	mu     sync.Mutex
	buf    int
	nextID uint64
	subs   map[int64]map[uint64]chan Event
	closed bool
}

// New returns an empty hub whose subscribers buffer DefaultBuffer events.
func New() *Hub {
	return NewWithBuffer(DefaultBuffer)
}

// NewWithBuffer returns an empty hub with an explicit per-subscriber buffer.
func NewWithBuffer(buf int) *Hub {
	if buf < 0 {
		buf = 0
	}

	return &Hub{buf: buf, subs: make(map[int64]map[uint64]chan Event)}
}

// Subscribe registers one subscriber for userID and returns its channel plus an
// idempotent cancel. The channel is closed only by Close. After Close, Subscribe
// returns an already-closed channel and a no-op cancel so a handler unblocks
// immediately.
func (h *Hub) Subscribe(userID int64) (<-chan Event, func()) {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		ch := make(chan Event)
		close(ch)

		return ch, func() {}
	}

	h.nextID++

	id := h.nextID
	ch := make(chan Event, h.buf)

	if h.subs[userID] == nil {
		h.subs[userID] = make(map[uint64]chan Event)
	}

	h.subs[userID][id] = ch

	cancel := func() {
		h.mu.Lock()
		defer h.mu.Unlock()

		subs, ok := h.subs[userID]
		if !ok {
			return
		}

		delete(subs, id)

		if len(subs) == 0 {
			delete(h.subs, userID)
		}
	}

	return ch, cancel
}

// Publish delivers ev to every subscriber of userID without blocking. On a full
// buffer the event is dropped for that subscriber: events are hints, so a miss
// only leaves a stale screen until the next event (plan §2).
func (h *Hub) Publish(userID int64, ev Event) {
	h.mu.Lock()
	defer h.mu.Unlock()

	for _, ch := range h.subs[userID] {
		select {
		case ch <- ev:
		default:
		}
	}
}

// Close closes every subscriber channel and rejects new subscriptions. It is
// safe to call more than once.
func (h *Hub) Close() {
	h.mu.Lock()
	defer h.mu.Unlock()

	if h.closed {
		return
	}

	h.closed = true

	for userID, subs := range h.subs {
		for _, ch := range subs {
			close(ch)
		}

		delete(h.subs, userID)
	}
}
