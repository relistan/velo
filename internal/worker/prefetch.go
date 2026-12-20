package worker

import (
	"context"
	"errors"

	"velo/internal/store"
)

// Prefetch bounds (velo-c25, velo-qin, velo-39k). One queue serves the visible
// uncached messages of any list page: at most one page (25 messages) queued.
// The worker loop fetches them one at a time between user jobs and ahead of
// background sync (the cache has a single writer), so concurrency is bounded
// at one.
const prefetchMaxPending = 25

// prefetchQueue is the shared, ordered queue of message row ids to prefetch.
// It dedupes ids, keeps insertion order (newest visible messages first), and is
// bounded at prefetchMaxPending. A new list page or folder replaces the whole
// pending set, which cancels work for the view the user left (velo-qin).
type prefetchQueue struct {
	pending []int64
	queued  map[int64]struct{}
	limit   int
}

// newPrefetchQueue returns an empty queue bounded at limit (<= 0 uses
// prefetchMaxPending).
func newPrefetchQueue(limit int) *prefetchQueue {
	if limit <= 0 {
		limit = prefetchMaxPending
	}

	return &prefetchQueue{queued: make(map[int64]struct{}), limit: limit}
}

// replace cancels the pending set and enqueues ids in order. It skips ids that
// are already queued (dedupe), ids the skip callback reports already cached,
// and stops at the bound.
func (q *prefetchQueue) replace(ids []int64, skip func(int64) bool) {
	q.pending = q.pending[:0]
	q.queued = make(map[int64]struct{})

	for _, id := range ids {
		if len(q.pending) >= q.limit {
			break
		}

		if id == 0 {
			continue
		}

		if _, ok := q.queued[id]; ok {
			continue
		}

		if skip != nil && skip(id) {
			continue
		}

		q.queued[id] = struct{}{}
		q.pending = append(q.pending, id)
	}
}

// next pops the next id to fetch. It reports false when the queue is empty.
func (q *prefetchQueue) next() (int64, bool) {
	if len(q.pending) == 0 {
		return 0, false
	}

	id := q.pending[0]
	q.pending = q.pending[1:]
	delete(q.queued, id)

	return id, true
}

// promote moves a queued id to the front (the user opened it, so its on-open
// fetch is served next instead of behind older queued prefetches, velo-39k).
func (q *prefetchQueue) promote(id int64) {
	if _, ok := q.queued[id]; !ok {
		return
	}

	for i, pending := range q.pending {
		if pending != id {
			continue
		}

		copy(q.pending[1:i+1], q.pending[:i])
		q.pending[0] = id

		return
	}
}

// cancel drops one id from the pending set (the user opened it, so its on-open
// fetch supersedes the prefetch).
func (q *prefetchQueue) cancel(id int64) {
	if _, ok := q.queued[id]; !ok {
		return
	}

	delete(q.queued, id)

	for i, pending := range q.pending {
		if pending == id {
			q.pending = append(q.pending[:i], q.pending[i+1:]...)

			break
		}
	}
}

// cancelAll clears the queue (the user left the view).
func (q *prefetchQueue) cancelAll() {
	q.pending = q.pending[:0]
	q.queued = make(map[int64]struct{})
}

// len reports how many ids are waiting.
func (q *prefetchQueue) len() int { return len(q.pending) }

// queuePrefetch replaces the pending set with ids (a new page or folder view)
// and wakes the loop so it can start the next item. It is called on the loop
// goroutine.
func (w *worker) queuePrefetch(ids []int64) {
	if w.prefetch == nil {
		w.prefetch = newPrefetchQueue(prefetchMaxPending)
	}

	w.prefetch.replace(ids, w.bodyAlreadyCached)

	select {
	case w.prefetchWake <- struct{}{}:
	default:
	}
}

// bodyAlreadyCached reports whether a message already has a stored body, so
// prefetch skips it (velo-qin).
func (w *worker) bodyAlreadyCached(id int64) bool {
	msg, err := w.cache.Message(context.Background(), id)
	if err != nil {
		return true
	}

	return msg.BodyState == store.BodyStateFull || msg.BodyState == store.BodyStateText
}

// promotePrefetch moves an opened message to the front of the pending prefetch
// queue when its body is still queued, so the user's open wins over older
// prefetch work (velo-39k).
func (w *worker) promotePrefetch(id int64) {
	if w.prefetch != nil {
		w.prefetch.promote(id)
	}
}

// runNextPrefetch fetches one queued message body through the same on-open
// path, which stores raw bytes without marking anything read (P1, SPEC §9.4).
// It returns true when it did work. An error is silent: a prefetch is not a
// request the user made (velo-qin).
func (w *worker) runNextPrefetch() bool {
	if w.prefetch == nil {
		return false
	}

	id, ok := w.prefetch.next()
	if !ok {
		return false
	}

	if w.bodyAlreadyCached(id) {
		return true
	}

	res := w.fetchBody(w.ctx, id)
	if res.Err != nil &&
		!errors.Is(res.Err, ErrMessageGone) &&
		!errors.Is(res.Err, ErrMessageNotFound) &&
		!errors.Is(res.Err, ErrBodyTooLarge) {
		// The server or foreground lane failed (transport, auth, disconnect).
		// Dropping the rest of this page's queue avoids a burst of connect
		// timeouts ahead of the sync retry; the next list load re-queues.
		w.prefetch.cancelAll()
	}

	return true
}
