package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"velo/internal/imapc"
	"velo/internal/store"
)

// The §7 error policy: a retryable failure waits 1 s, doubling to 60 s, and a
// success resets the ladder.
const (
	backoffInitial = 1 * time.Second
	backoffMax     = 60 * time.Second
)

// worker is one user's account worker (SPEC §7). It owns the user's cache
// writer and its IMAP pool; only the worker writes the cache. Every timer comes
// from the injected clock.
type worker struct {
	cfg    Config
	params StartParams
	cache  *store.Cache
	log    *slog.Logger
	hash   string

	ctx    context.Context
	cancel context.CancelFunc
	done   chan struct{}

	// mu guards lastActivity, which Touch writes from any goroutine and the loop
	// reads. A Touch before a deadline therefore extends it even before the wake
	// is processed.
	mu           sync.Mutex
	lastActivity time.Time

	// touchCh and syncCh wake the loop; both are size-1 and written without
	// blocking, so a burst coalesces to one wake (plan §2.5).
	touchCh chan struct{}
	syncCh  chan struct{}

	// jobs carries folder mutations for the loop to run on the foreground lane
	// between passes (013, plan §2.4). jobNotify is its size-1 wake signal, so a
	// submission never blocks the loop and a burst coalesces. pool is the
	// worker's connection budget, set once the loop builds it; only the loop
	// goroutine reads pool after that.
	jobs      chan *Job
	jobNotify chan struct{}
	pool      *imapc.Pool

	// window and inboxWindow bound header/backfill fetch windows. They are the
	// §9.3 defaults and exist as fields so a test can shrink them to exercise
	// multi-window backfill cheaply (TESTING §4.5).
	window      int
	inboxWindow int

	// synced reports whether this worker has completed a sync pass, so `sync`
	// progress is published only for the first one (020, plan §2). passChanges
	// accumulates the folders and threads the current pass touched, so the
	// worker publishes one `changed` hint on success (plan §2). Both are written
	// only on the loop goroutine.
	synced      bool
	passChanges *passTracker

	// undo is the per-worker, in-memory, single-use undo registry (021, SPEC
	// §8.5), keyed by action id. It is written and read only on the loop
	// goroutine, so it never races a sync write. actionSeq is the fallback id
	// counter when no random source is injected.
	undo      map[string]*undoEntry
	actionSeq uint64
}

// newWorker builds an unstarted worker over an already-open cache.
func newWorker(cfg Config, p StartParams, cache *store.Cache) *worker {
	ctx, cancel := context.WithCancel(context.Background())

	hash := string(p.UserKey.Hash())
	if len(hash) > 12 {
		hash = hash[:12]
	}

	return &worker{
		cfg:          cfg,
		params:       p,
		cache:        cache,
		log:          cfg.Logger,
		hash:         hash,
		ctx:          ctx,
		cancel:       cancel,
		done:         make(chan struct{}),
		lastActivity: cfg.Clock.Now(),
		touchCh:      make(chan struct{}, 1),
		syncCh:       make(chan struct{}, 1),
		jobs:         make(chan *Job, 16),
		jobNotify:    make(chan struct{}, 1),
		window:       defaultWindow,
		inboxWindow:  inboxFirstWindow,
		undo:         make(map[string]*undoEntry),
	}
}

// touch records activity, pushing the idle deadline back, and wakes the loop.
func (w *worker) touch() {
	w.markActivity()

	select {
	case w.touchCh <- struct{}{}:
	default:
	}
}

// requestSync asks for an immediate sync, coalescing with any pending request.
func (w *worker) requestSync() {
	select {
	case w.syncCh <- struct{}{}:
	default:
	}
}

// markActivity stamps the last-activity instant.
func (w *worker) markActivity() {
	w.mu.Lock()
	w.lastActivity = w.cfg.Clock.Now()
	w.mu.Unlock()
}

// activity returns the last-activity instant.
func (w *worker) activity() time.Time {
	w.mu.Lock()
	defer w.mu.Unlock()

	return w.lastActivity
}

// stop cancels the worker and waits for it to finish, or for ctx to cancel.
func (w *worker) stop(ctx context.Context) error {
	w.cancel()

	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// loopState is the loop's mutable state kept across iterations.
type loopState struct {
	pendingSync bool
	nextRetry   time.Time
	backoff     time.Duration
}

// run is the worker loop: fetch the password once, build the pool, then sync on
// start, on every trigger, and after each backoff until the worker goes idle or
// its credentials are refused.
func (w *worker) run() {
	defer close(w.done)
	defer func() {
		if err := w.cache.Close(); err != nil {
			w.log.Warn("worker: close cache", "user_hash", w.hash, "error", err)
		}
	}()

	pass, err := w.params.Password()
	if err != nil {
		// Never render the password (there is none) or its error chain (P2).
		w.log.Error("worker: imap password unavailable", "user_hash", w.hash)

		return
	}

	pool := imapc.NewPool(w.cfg.Opener, w.params.IMAP, w.params.UserKey.Username, pass)
	w.pool = pool

	defer func() {
		if cerr := pool.Close(); cerr != nil {
			w.log.Warn("worker: close pool", "user_hash", w.hash, "error", cerr)
		}
	}()

	st := loopState{pendingSync: true, backoff: backoffInitial}

	for {
		now := w.cfg.Clock.Now()
		idleDeadline := w.activity().Add(w.cfg.IdleStop)

		// Idle stop wins: ten minutes after the last activity the worker exits,
		// ending any pending retry (SPEC §7).
		if !now.Before(idleDeadline) {
			return
		}

		// Folder mutations run on the foreground lane between passes and are
		// treated as activity, so a burst of edits does not race an idle stop
		// (013, plan §2.4).
		if w.drainJobs() {
			w.markActivity()

			continue
		}

		if st.pendingSync && (st.nextRetry.IsZero() || !now.Before(st.nextRetry)) {
			err := w.syncOnce(w.ctx, pool)
			w.notify(err)

			switch {
			case err == nil:
				st.pendingSync = false
				st.nextRetry = time.Time{}
				st.backoff = backoffInitial
			case errors.Is(err, imapc.ErrAuthFailed):
				// §5.5: the password was refused, so end the user's sessions and
				// stop. This is the only fatal class.
				if w.cfg.OnAuthFailure != nil {
					w.cfg.OnAuthFailure(w.ctx, w.params.UserID)
				}

				return
			default:
				st.nextRetry = now.Add(st.backoff)
				st.backoff = nextBackoff(st.backoff)
				st.pendingSync = true

				w.log.Warn("worker: sync failed", "user_hash", w.hash)
			}

			continue
		}

		wakeAt := idleDeadline
		if st.pendingSync && !st.nextRetry.IsZero() && st.nextRetry.Before(wakeAt) {
			wakeAt = st.nextRetry
		}

		if !now.Before(wakeAt) {
			continue
		}

		switch w.wait(wakeAt) {
		case wakeStop:
			return
		case wakeSync:
			w.markActivity()
			st.pendingSync = true
			st.nextRetry = time.Time{}
			// A trigger asks for an immediate sync but is not a success, so it
			// does not reset the backoff ladder. Only a synced pass does (§7),
			// otherwise a user action while disconnected would silently restart
			// the 1 s→60 s escalation and a flapping link could never settle.
		case wakeTimer, wakeTouch:
			// Loop recomputes; a touch already moved lastActivity.
		case wakeJob:
			// A folder mutation arrived; the loop drains it next iteration.
		}
	}
}

// drainJobs runs every queued folder mutation, then reports whether any ran.
// It is only called from the loop goroutine, and each job's result channel is
// buffered, so a caller that gave up never blocks the worker (013, plan §3).
func (w *worker) drainJobs() bool {
	drained := false

	for {
		select {
		case j := <-w.jobs:
			j.result <- w.executeJob(w.ctx, j)
			drained = true
		default:
			return drained
		}
	}
}

// drainJobsDuringSync is the sync-pass checkpoint (016 §2.7): it runs any queued
// job between fetch/backfill windows so an on-open body fetch is not stuck
// behind a long backfill pass. It runs on the loop goroutine (syncOnly is
// called from the loop), so it never races drainJobs; a fetch-body job still
// runs on the foreground lane, only its scheduling moves.
func (w *worker) drainJobsDuringSync() {
	_ = w.drainJobs()
}

// wake is what ended a wait.
type wake int

const (
	wakeTimer wake = iota
	wakeTouch
	wakeSync
	wakeStop
	wakeJob
)

// wait blocks until the absolute instant wakeAt is reached on the injected
// clock, a touch or sync request arrives, or the worker is cancelled. Taking an
// absolute deadline rather than a duration keeps it deterministic when the
// clock jumps between the loop's Now() and the timer arming.
func (w *worker) wait(wakeAt time.Time) wake {
	remaining := wakeAt.Sub(w.cfg.Clock.Now())
	if remaining <= 0 {
		return wakeTimer
	}

	timer := w.cfg.Clock.NewTimer(remaining)
	defer timer.Stop()

	// The clock may have advanced between Now() and NewTimer (a test advancing
	// the fake clock, or a suspended machine). NewTimer arms relative to the
	// later instant, so the timer would fire a jump too late. If the deadline is
	// already reached, treat it as fired rather than sleeping past it
	// (TESTING §3.1, §4.5).
	if !w.cfg.Clock.Now().Before(wakeAt) {
		return wakeTimer
	}

	select {
	case <-w.ctx.Done():
		return wakeStop
	case <-w.touchCh:
		return wakeTouch
	case <-w.syncCh:
		return wakeSync
	case <-w.jobNotify:
		return wakeJob
	case <-timer.Chan():
		return wakeTimer
	}
}

// notify emits the optional OnSyncResult hook for a finished sync attempt.
func (w *worker) notify(err error) {
	if w.cfg.OnSyncResult != nil {
		w.cfg.OnSyncResult(w.params.UserID, w.cfg.Clock.Now(), err)
	}
}

// syncOnce runs one full sync pass on the background lease. It returns nil on
// success, imapc.ErrAuthFailed for a credential refusal (§5.5), and any other
// error as retryable (transport or a server NO, plan-review note 1).
func (w *worker) syncOnce(ctx context.Context, pool *imapc.Pool) error {
	lease, err := pool.Acquire(ctx, imapc.RoleBackground)
	if err != nil {
		return err
	}

	defer lease.Release()

	if err := w.syncPassWith(ctx, lease.Session(), w.drainJobsDuringSync); err != nil {
		// Poison so the next acquire redials a questionable connection.
		lease.Poison()

		return err
	}

	// Keep the cache's idle marker warm so a later daily sweep can tell a live
	// cache from an idle one (plan-review note 6, SPEC §9.5).
	if err := w.cache.Touch(ctx, w.cfg.Clock.Now()); err != nil {
		w.log.Warn("worker: touch cache", "user_hash", w.hash, "error", err)
	}

	return nil
}

// nextBackoff doubles d, capped at backoffMax.
func nextBackoff(d time.Duration) time.Duration {
	d *= 2
	if d > backoffMax {
		return backoffMax
	}

	return d
}
