package worker

import (
	"context"

	"velo/internal/render"
)

// Search text for cached bodies (SPEC §9.2, §11.2). A body is stored as bytes
// first and indexed afterwards, so no open waits for the extraction. Only what
// is already cached is read: nothing is downloaded for search.

// indexBody extracts and stores the search text of a cached body that has none.
// A failure leaves the body unindexed, for a later worker to try again.
func (w *worker) indexBody(ctx context.Context, messageID int64) {
	raw, ok, err := w.cache.UnindexedBody(ctx, messageID)
	if err == nil && ok {
		err = w.cache.SetBodyText(ctx, messageID, render.SearchText(raw, render.SearchTextLength))
	}

	if err != nil {
		w.log.Warn("worker: index body", "user_hash", w.hash, "error", err)
	}
}

// indexBodyAfter indexes what a job that may have stored a body left behind.
func (w *worker) indexBodyAfter(j *Job) {
	switch j.Kind {
	case JobFetchBody, JobDraftRead:
		w.indexBody(w.ctx, j.MessageID)
	}
}

// loadTextBacklog queues the bodies an earlier worker or release cached without
// search text.
func (w *worker) loadTextBacklog() {
	ids, err := w.cache.UnindexedBodies(w.ctx)
	if err != nil {
		w.log.Warn("worker: list unindexed bodies", "user_hash", w.hash, "error", err)

		return
	}

	w.textBacklog = ids
}

// indexNextBacklog indexes one queued body and holds the cap, which its text
// counts against. It reports whether there was one waiting.
func (w *worker) indexNextBacklog() bool {
	if len(w.textBacklog) == 0 || w.ctx.Err() != nil {
		return false
	}

	id := w.textBacklog[0]
	w.textBacklog = w.textBacklog[1:]

	w.indexBody(w.ctx, id)
	w.holdBodyCap(w.ctx, 0)

	return true
}
