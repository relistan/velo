package worker

import (
	"context"
	"time"

	"velo/internal/store"
)

// The two limits on cached bodies (SPEC §9.2). Opening a message always fetches
// and shows it; the limits decide only what is kept and what is prefetched.

// tooOld reports whether a message is older than body_days, so its body is
// neither prefetched nor kept.
func (w *worker) tooOld(date time.Time) bool {
	return w.cfg.BodyDays > 0 && date.Before(w.cfg.Clock.Now().AddDate(0, 0, -w.cfg.BodyDays))
}

// trimBodies applies both limits to the cache. Each sync pass starts with it, so
// bodies age out and a lowered cap takes effect without waiting for a write.
func (w *worker) trimBodies(ctx context.Context) {
	if w.cfg.BodyDays > 0 {
		cutoff := w.cfg.Clock.Now().AddDate(0, 0, -w.cfg.BodyDays)
		if _, err := w.cache.EvictBodiesBefore(ctx, cutoff); err != nil {
			w.log.Warn("worker: expire bodies", "user_hash", w.hash, "error", err)
		}
	}

	w.holdBodyCap(ctx, 0)
}

// holdBodyCapAfter holds the cap after a job that may have stored a body,
// sparing the one a message open just fetched.
func (w *worker) holdBodyCapAfter(j *Job) {
	switch j.Kind {
	case JobFetchBody:
		w.holdBodyCap(w.ctx, j.MessageID)
	case JobDraftRead:
		w.holdBodyCap(w.ctx, 0)
	}
}

// holdBodyCap evicts down to body_disk_mb, sparing keep's body. It runs after
// every body write, on the loop goroutine.
func (w *worker) holdBodyCap(ctx context.Context, keep int64) {
	if w.cfg.BodyDiskBytes <= 0 {
		return
	}

	evicted, err := w.cache.EvictBodies(ctx, w.cfg.BodyDiskBytes, keep)
	if err != nil {
		w.log.Warn("worker: evict bodies", "user_hash", w.hash, "error", err)

		return
	}

	if evicted.Newest.After(w.bodyHorizon) {
		w.bodyHorizon = evicted.Newest
	}
}

// skipPrefetch reports whether a message's body is not worth fetching ahead of
// an open: it is already cached, older than body_days, or no newer than mail the
// cap has already pushed out, which would only be evicted and fetched again.
func (w *worker) skipPrefetch(id int64) bool {
	msg, err := w.cache.Message(context.Background(), id)
	if err != nil {
		return true
	}

	if msg.BodyState == store.BodyStateFull || msg.BodyState == store.BodyStateText {
		return true
	}

	if w.tooOld(msg.InternalDate) {
		return true
	}

	return !w.bodyHorizon.IsZero() && !msg.InternalDate.After(w.bodyHorizon)
}
