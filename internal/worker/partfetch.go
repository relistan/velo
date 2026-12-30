package worker

import (
	"context"
	"errors"
	"sync"
	"time"

	"velo/internal/imapc"
)

// partIdleClose is how long part-fetch connections stay open after the last
// part fetch finishes (SPEC §6.5). A reader flipping between messages with
// inline images reuses them; a reader who stopped opening images does not keep
// six extra connections against the server's per-user limit.
const partIdleClose = 30 * time.Second

// errWorkerStopped tells Manager the worker shut down before a part fetch could
// start, so it retries once with a fresh worker, as Submit does for a job.
var errWorkerStopped = errors.New("worker: stopped")

// partState is the worker's part-fetch bookkeeping. Part fetches run on their
// callers' goroutines, not the loop, so it has its own mutex. Search passes
// share it: they also run off the loop, on part connections.
type partState struct {
	mu sync.Mutex
	// pool is the user's connection pool, built on first use by either the loop
	// or a part fetch (connPool). It is the one pool; w.pool aliases it for the
	// loop goroutine.
	pool *imapc.Pool
	// closed is set once the worker is shutting down: no new part fetch starts.
	closed bool
	// inFlight counts part fetches between begin and end.
	inFlight int
	// idleAt is when the loop should close the parked part connections; zero
	// while a fetch is in flight or nothing is parked.
	idleAt time.Time
	// wg joins in-flight part fetches, so the cache is not closed under one.
	wg sync.WaitGroup
}

// connPool returns the user's pool, building it on first use. The password is
// resolved here, once, and goes only to the pool (P2).
func (w *worker) connPool() (*imapc.Pool, error) {
	w.parts.mu.Lock()
	defer w.parts.mu.Unlock()

	if w.parts.pool != nil {
		return w.parts.pool, nil
	}

	if w.parts.closed {
		return nil, errWorkerStopped
	}

	pass, err := w.params.Password()
	if err != nil {
		return nil, err
	}

	w.parts.pool = imapc.NewPool(w.cfg.Opener, w.params.IMAP, w.params.UserKey.Username, pass)

	return w.parts.pool, nil
}

// runPart runs a part-bytes job on the caller's goroutine, outside the job loop:
// the loop may be mid-sync or running a draft, and a page of inline images must
// not queue behind it, nor it behind them. The pool's semaphore bounds how many
// run at once (imapc.MaxPartConns). It returns errWorkerStopped when the worker
// is already shutting down and ctx's error when the caller gave up.
func (w *worker) runPart(ctx context.Context, j *Job) (JobResult, error) {
	if !w.beginPart() {
		return JobResult{}, errWorkerStopped
	}

	defer w.endPart()

	// The fetch ends when the caller gives up or the worker is cancelled.
	fctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()

	res := w.fetchPart(fctx, j.MessageID, j.Part)

	if err := ctx.Err(); err != nil {
		return JobResult{}, err
	}

	if res.Err != nil && w.ctx.Err() != nil {
		return JobResult{}, ErrNoWorker
	}

	return res, nil
}

// beginPart registers a part fetch, or reports that the worker is shutting down.
func (w *worker) beginPart() bool {
	w.parts.mu.Lock()
	defer w.parts.mu.Unlock()

	if w.parts.closed {
		return false
	}

	w.parts.wg.Add(1)
	w.parts.inFlight++
	w.parts.idleAt = time.Time{}

	// A part fetch is user activity: the worker must not idle-stop under it.
	w.markActivity()

	return true
}

// endPart unregisters a part fetch. The last one out schedules the idle close
// and wakes the loop so its next timer includes the deadline.
func (w *worker) endPart() {
	w.parts.mu.Lock()
	w.parts.inFlight--

	if w.parts.inFlight == 0 {
		w.parts.idleAt = w.cfg.Clock.Now().Add(partIdleClose)
	}

	w.parts.mu.Unlock()

	w.parts.wg.Done()
	w.touch()
}

// partIdleDeadline returns when parked part connections are due to close, or
// the zero time when none are scheduled.
func (w *worker) partIdleDeadline() time.Time {
	w.parts.mu.Lock()
	defer w.parts.mu.Unlock()

	return w.parts.idleAt
}

// reapIdleParts closes the parked part connections once their idle deadline has
// passed. It runs on the loop goroutine, off the injected clock.
func (w *worker) reapIdleParts(now time.Time) {
	w.parts.mu.Lock()

	due := !w.parts.idleAt.IsZero() && !now.Before(w.parts.idleAt) && w.parts.inFlight == 0
	if due {
		w.parts.idleAt = time.Time{}
	}

	pool := w.parts.pool
	w.parts.mu.Unlock()

	if due && pool != nil {
		pool.CloseIdleParts()
	}
}

// stopParts refuses new part fetches and cancels the running ones, so the pool
// can close under them.
func (w *worker) stopParts() {
	w.parts.mu.Lock()
	w.parts.closed = true
	w.parts.mu.Unlock()

	w.cancel()
}

// joinParts waits for in-flight part fetches to return. It is deferred before
// the pool's close, so it runs after it, and before the cache closes.
func (w *worker) joinParts() {
	w.stopParts()
	w.parts.wg.Wait()
}

// withPartConn runs fn on a part-fetch connection. If the server will not give
// an extra connection (a per-user limit, say), the fetch falls back to the
// foreground lane: slower, serialised, but it works, as it did before part
// connections existed. A closed pool or a cancelled caller is not retried.
func (w *worker) withPartConn(ctx context.Context, fn func(imapc.Session) error) error {
	pool, err := w.connPool()
	if err != nil {
		return err
	}

	lease, err := pool.AcquirePart(ctx)
	if err != nil {
		if errors.Is(err, imapc.ErrPoolClosed) || ctx.Err() != nil {
			return err
		}

		w.log.Debug("worker: part connection unavailable, using foreground lane", "user_hash", w.hash)

		return w.withForegroundOn(ctx, pool, fn)
	}

	defer lease.Release()

	if err := fn(lease.Session()); err != nil {
		// A vanished message is the server answering, not a broken connection.
		if !errors.Is(err, ErrMessageGone) {
			lease.Poison()
		}

		return err
	}

	return nil
}
