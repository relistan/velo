package worker

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"velo/internal/compose"
	"velo/internal/imapc"
	"velo/internal/store"
)

// The §7 error policy: a retryable failure waits 1 s, doubling to 60 s, and a
// success resets the ladder.
const (
	backoffInitial = 1 * time.Second
	backoffMax     = 60 * time.Second
)

// The §9.3 trigger cadence (022). With IDLE the Inbox pushes and every folder is
// polled every two minutes; without IDLE the poll tightens to 30 seconds so a
// flag or expunge is still noticed promptly. IDLE on the Inbox is re-issued every
// 25 minutes (SPEC §6.5) so a server-side idle timeout cannot silently drop it.
const (
	pollInterval        = 2 * time.Minute
	noIdlePollInterval  = 30 * time.Second
	idleReissueInterval = 25 * time.Minute
	idleInbox           = "INBOX"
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

	// idleCh carries an IDLE update from the idle lane's handler to the loop. It
	// is treated like a Trigger: it wakes the loop and requests a pass (022).
	idleCh chan struct{}

	// The IDLE lane state, written only on the loop goroutine: idleLease holds the
	// idle connection while IDLE runs, idleHandle controls it, idleReissue is the
	// next re-issue deadline, idleAttempted records that a start was tried (so a
	// refusing server is not retried every pass), and pollEvery is the current
	// poll cadence (2 min with IDLE, 30 s without).
	idleLease     *imapc.Lease
	idleHandle    imapc.IdleHandle
	idleReissue   time.Time
	idleAttempted bool
	pollEvery     time.Duration

	// jobs carries folder mutations for the loop to run on the foreground lane
	// between passes (013, plan §2.4). jobNotify is its size-1 wake signal, so a
	// submission never blocks the loop and a burst coalesces. pool is the
	// worker's connection budget, set once the loop builds it; only the loop
	// goroutine reads pool after that.
	jobs      chan *Job
	jobNotify chan struct{}
	pool      *imapc.Pool

	// sealed is closed once the worker is stopping and takes no more jobs.
	// Senders hold sealMu for reading while they queue one (seal).
	sealed chan struct{}
	sealMu sync.RWMutex

	// parts is the part-fetch state (partfetch.go): part fetches run off the
	// loop, bounded by the pool's part semaphore, so it has its own lock and
	// owns the pool the loop and the fetches share.
	parts partState

	// window and inboxWindow bound header/backfill fetch windows. They are the
	// §9.3 defaults and exist as fields so a test can shrink them to exercise
	// multi-window backfill cheaply (TESTING §4.5).
	window      int
	inboxWindow int

	// searchHits is the per-pass cap on unseen search hits, a field for the same
	// reason window is (TESTING §4.5). search holds the server's answers and the
	// running pass (search.go).
	searchHits int
	search     searchState

	// synced reports whether this worker has completed a sync pass, so `sync`
	// progress is published only for the first one (020, plan §2). passChanges
	// accumulates the folders and threads the current pass touched, so the
	// worker publishes one `changed` hint per pass (including a failed pass's
	// committed changes, velo-6i3). syncLog holds the pass's throttled progress
	// logging (velo-r7h). All are written only on the loop goroutine.
	synced      bool
	passChanges *passTracker
	// folderDone is each folder's STATUS as of its last completed resync and
	// ingest, so a pass can skip a folder whose STATUS has not moved (quiet.go).
	// It is written only on the loop goroutine and starts empty with the worker.
	folderDone map[int64]folderDone
	syncLog    syncLog
	// syncTotal and syncDone hold the first-sync message progress published on
	// the `sync` event (velo-r7h), written only on the loop goroutine.
	syncTotal int
	syncDone  int

	// prefetch is the shared body-prefetch queue (velo-c25, velo-qin) and
	// prefetchWake wakes the loop for it. Both are written only on the loop
	// goroutine.
	prefetch     *prefetchQueue
	prefetchWake chan struct{}
	// snippetPending holds the messages list pages want snippets for,
	// blankSnippets those found to have no text, and snippetChanges the saved
	// snippets not yet announced (snippets.go). Loop goroutine only.
	snippetPending  []int64
	snippetFailures int
	blankSnippets   map[blankKey]struct{}
	snippetChanges  *passTracker
	// bodyHorizon is the newest internal date the body cap has evicted
	// (bodylimit.go). It is written only on the loop goroutine.
	bodyHorizon time.Time
	// textBacklog holds the cached bodies still to be indexed. Loop-only.
	textBacklog []int64

	// parkCh is closed while the loop is parked in wait() with no wake queued,
	// and replaced with an open channel when one is signalled, the wait timer
	// expires or the loop wakes, guarded by parkMu. A test waits on it to know
	// the loop is idle: the fake clock's timer count cannot say so, since a
	// bounded acquire or redial arms a timer too while the loop is busy, and so
	// does an Undo Send window. parkUntil is when the wait timer expires.
	parkMu    sync.Mutex
	parkCh    chan struct{}
	parkedNow bool
	parkUntil time.Time

	// syncCheckpoint is the active sync pass's yield hook (velo-39k), set only
	// while syncPassWith runs on the loop goroutine. Sync calls yieldSync before
	// each IMAP command so pending user work preempts the pass at command
	// boundaries without a second connection.
	syncCheckpoint func()

	// unselectable holds the folders the server lists but will not open: the
	// \Noselect and \NonExistent containers (Gmail's "[Gmail]") and any folder a
	// STATUS or SELECT found missing. syncFolders rebuilds it every pass, on the
	// loop goroutine, so a folder that appears later is retried next pass.
	unselectable map[string]struct{}

	// undo is the per-worker, in-memory, single-use undo registry (021, SPEC
	// §8.5), keyed by action id. It is written and read only on the loop
	// goroutine, so it never races a sync write. actionSeq is the fallback id
	// counter when no random source is injected.
	undo      map[string]*undoEntry
	actionSeq uint64

	// ids is the worker's one compose IDSource (024), created in newWorker so
	// every draft save draws from the same stream: a per-build source would
	// restart its fallback counter and let two drafts share a Message-ID (024
	// review B1).
	ids compose.IDSource

	// outbox is the per-user in-memory Undo Send outbox (025, SPEC §12.3),
	// keyed by send id; a crash loses it, which is the safe failure (nothing is
	// sent and the draft survives). outboxMu guards the map, each entry's
	// submitted flag and joiningSenders, because an entry's timer goroutine
	// submits it at its deadline even while the loop is inside a sync pass.
	// armWG joins those timer goroutines and sendWG the in-flight senders, so
	// Close is goleak-clean; sendDone carries each finished submission back to the
	// loop to file; flushCh asks the loop to submit pending sends now, carrying the
	// caller's shutdown budget so the submit itself is bounded (review B2).
	outboxMu       sync.Mutex
	outbox         map[string]*outboxEntry
	joiningSenders bool
	armWG          sync.WaitGroup
	sendWG         sync.WaitGroup
	sendDone       chan sendOutcome
	sendNotify     chan struct{}
	flushCh        chan flushRequest

	// smtpMu guards the in-memory SMTP login and password, which PUT/DELETE
	// /api/smtp_credentials replaces from another goroutine (SPEC §5.6).
	// smtpUsername "" means the IMAP username; smtpSet false means the IMAP
	// password.
	smtpMu       sync.Mutex
	smtpUsername string
	smtpPassword string
	smtpSet      bool

	// closeFlushCtx is the manager's Close budget, handed over before the worker
	// is cancelled so the deferred final flush submits under the same deadline as
	// the rest of the drain (SPEC §17, review B2). A zero value means "no budget
	// from the caller", leaving the flush bounded by shutdownFlushTimeout alone.
	closeFlushMu  sync.Mutex
	closeFlushCtx context.Context
}

// newWorker builds an unstarted worker over an already-open cache.
func newWorker(cfg Config, p StartParams, cache *store.Cache) *worker {
	ctx, cancel := context.WithCancel(context.Background())

	hash := string(p.UserKey.Hash())
	if len(hash) > 12 {
		hash = hash[:12]
	}

	w := &worker{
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
		idleCh:       make(chan struct{}, 1),
		jobs:         make(chan *Job, 16),
		jobNotify:    make(chan struct{}, 1),
		sealed:       make(chan struct{}),
		window:       defaultWindow,
		inboxWindow:  inboxFirstWindow,
		searchHits:   searchPassHitCap,
		undo:         make(map[string]*undoEntry),
		ids:          draftIDs(cfg, string(p.UserKey.Hash())),
		outbox:       make(map[string]*outboxEntry),
		folderDone:   make(map[int64]folderDone),
		sendDone:     make(chan sendOutcome, 16),
		sendNotify:   make(chan struct{}, 1),
		flushCh:      make(chan flushRequest),
		prefetchWake: make(chan struct{}, 1),
		parkCh:       make(chan struct{}),
		smtpUsername: p.SMTPUsername,
		smtpSet:      p.SMTPPasswordSet,
	}

	w.initSMTPPassword()

	return w
}

// initSMTPPassword decrypts this session's separate SMTP password once at start,
// so a send never reaches the vault (SPEC §5.6). A failure keeps the "separate
// password is set" flag with an empty password, so the next send is refused by the
// server as an auth failure (with the Update credentials toast) rather than
// silently sending the IMAP password to the sending server or crashing.
func (w *worker) initSMTPPassword() {
	if !w.params.SMTPPasswordSet || w.params.SMTPPassword == nil {
		return
	}

	pass, err := w.params.SMTPPassword()
	if err != nil {
		w.log.Warn("worker: smtp password unavailable", "user_hash", w.hash)

		return
	}

	w.smtpPassword = pass
	w.smtpSet = true
}

// touch records activity, pushing the idle deadline back, and wakes the loop.
func (w *worker) touch() {
	w.markActivity()
	w.signal(w.touchCh)
}

// requestSync asks for an immediate sync, coalescing with any pending request.
func (w *worker) requestSync() {
	w.signal(w.syncCh)
}

// signal queues a wake for the loop without blocking. It clears the parked
// state in the same step, because the loop stays blocked until it is scheduled
// and must not read as idle in the meantime. Every wake channel send goes
// through here.
func (w *worker) signal(ch chan<- struct{}) {
	w.parkMu.Lock()
	defer w.parkMu.Unlock()

	w.setParkedLocked(false)

	select {
	case ch <- struct{}{}:
	default:
	}
}

// wakeQueued reports whether wait() would return at once for a queued wake.
func (w *worker) wakeQueued() bool {
	return len(w.touchCh)+len(w.syncCh)+len(w.idleCh)+
		len(w.jobNotify)+len(w.prefetchWake)+len(w.sendNotify) > 0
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
	nextPoll    time.Time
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

	// Part fetches run on their callers' goroutines and read the cache, so they
	// are joined here: after the pool closes under them, before the cache does.
	defer w.joinParts()

	pool, err := w.connPool()
	if err != nil {
		// Never render the password (there is none) or its error chain (P2).
		w.log.Error("worker: imap password unavailable", "user_hash", w.hash)

		w.seal()
		w.finishJobs(cancelledContext())

		return
	}

	w.pool = pool

	defer func() {
		// Cancel in-flight part fetches first, so closing their connections
		// under them is a clean abort, not a surprise.
		w.stopParts()

		if cerr := pool.Close(); cerr != nil {
			w.log.Warn("worker: close pool", "user_hash", w.hash, "error", cerr)
		}
	}()

	// Stop IDLE and release the idle lease *before* the pool drains connections,
	// so the IDLE goroutine is joined cleanly and never sees a closed connection.
	defer w.stopIdle()

	authRefused := false

	// A worker that ends with sends still pending submits them now (SPEC §12.3:
	// graceful shutdown submits pending sends; a crash cannot run this, and a
	// crash is the save-nothing path). stopIdle has run, so the pool is still up
	// for the Sent append; the cache is still open for filing. The context is
	// resolved at deferral time, not now, so Manager.Close's drain deadline set
	// just before the cancel bounds this flush too (review B2).
	//
	// Every job accepted before the seal is answered here, under the same
	// budget, after the sends that were already waiting.
	defer func() {
		w.seal()

		ctx, cancel := w.flushContext(w.closeFlushContext())
		defer cancel()

		w.flushSendsNow(ctx)

		// Refused credentials are not tried again.
		if authRefused {
			cancel()
		}

		w.finishJobs(ctx)

		// One of those jobs may have armed a send, and its sender must be
		// joined even if the Undo window has already ended.
		w.flushSendsNow(ctx)

		w.stopArmed()
	}()

	// The §9.3 poll cadence depends on IDLE. Capabilities may be zero on a
	// restart start (api.startParams carries none), which safely degrades to the
	// 30-second poll-only path; a failed IDLE attempt always falls back to it too.
	w.pollEvery = pollInterval
	if !w.params.Capabilities.Idle {
		w.pollEvery = noIdlePollInterval
	}

	// Do NOT start IDLE before the loop: the fake (and a real server) would
	// consume the first command, stealing the startup scripted failures the
	// backoff tests rely on the first sync to hit. IDLE is armed after the first
	// successful sync instead.
	st := loopState{
		pendingSync: true,
		backoff:     backoffInitial,
		nextPoll:    w.cfg.Clock.Now().Add(w.pollEvery),
	}

	w.loadTextBacklog()

	for {
		now := w.cfg.Clock.Now()
		idleDeadline := w.activity().Add(w.cfg.IdleStop)

		// Idle stop wins: ten minutes after the last activity the worker exits,
		// ending any pending retry (SPEC §7).
		if !now.Before(idleDeadline) {
			if w.sealIdle() {
				return
			}

			w.markActivity()

			continue
		}

		// Part connections that have sat idle long enough are closed (SPEC §6.5).
		w.reapIdleParts(now)

		// A due poll requests a pass, on its own cadence (022).
		if !now.Before(st.nextPoll) {
			st.pendingSync = true
			st.nextPoll = now.Add(w.pollEvery)
		}

		// Re-issue IDLE before a server-side idle timeout can drop it (SPEC §6.5).
		if w.idleHandle != nil && !now.Before(w.idleReissue) {
			w.restartIdle(pool)
			w.idleReissue = now.Add(idleReissueInterval)
		}

		// Folder mutations run on the foreground lane between passes and are
		// treated as activity, so a burst of edits does not race an idle stop
		// (013, plan §2.4).
		if w.drainJobs() {
			w.markActivity()

			continue
		}

		// The Undo Send outbox: dispatch every due send off the loop, then file
		// any that finished (025, SPEC §12.3).
		w.dispatchDueSends(now)
		if w.drainSendDone() {
			w.markActivity()

			continue
		}

		// A list page's missing snippets are small and shown at once, so they go
		// ahead of whole bodies (SPEC §9.4).
		if w.runNextSnippets() {
			w.markActivity()

			continue
		}

		// Prefetch is user-initiated work for the visible page: fetch it ahead
		// of any background sync pass (velo-39k). The on-open body path stores
		// it without marking it read.
		if w.runNextPrefetch() {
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
				// A Trigger-driven early pass must not leave a poll firing moments
				// later, so a successful pass pushes the poll out a full interval.
				st.nextPoll = now.Add(w.pollEvery)
				w.armIdle(pool)
			case errors.Is(err, imapc.ErrAuthFailed):
				// §5.5: the password was refused, so end the user's sessions and
				// stop. This is the only fatal class.
				if w.cfg.OnAuthFailure != nil {
					w.cfg.OnAuthFailure(w.ctx, w.params.UserID)
				}

				authRefused = true

				return
			default:
				st.nextRetry = now.Add(st.backoff)
				st.backoff = nextBackoff(st.backoff)
				st.pendingSync = true

				w.log.Warn("worker: sync failed", "user_hash", w.hash, "error", err)
			}

			continue
		}

		// Bodies cached without search text are indexed once nothing else
		// waits, one per turn so user work goes first. It is not activity.
		if w.indexNextBacklog() {
			continue
		}

		wakeAt := idleDeadline
		if st.pendingSync && !st.nextRetry.IsZero() && st.nextRetry.Before(wakeAt) {
			wakeAt = st.nextRetry
		}

		if st.nextPoll.Before(wakeAt) {
			wakeAt = st.nextPoll
		}

		if idle := w.partIdleDeadline(); !idle.IsZero() && idle.Before(wakeAt) {
			wakeAt = idle
		}

		if w.idleHandle != nil && w.idleReissue.Before(wakeAt) {
			wakeAt = w.idleReissue
		}

		if send := w.nextSendDeadline(); !send.IsZero() && send.Before(wakeAt) {
			wakeAt = send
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
		case wakeSend:
			// A submission finished; the loop files it next iteration.
		case wakeFlush:
			// A flush was requested; the loop submits the pending sends.
		}
	}
}

// drainJobs runs every queued folder mutation, then reports whether any ran.
// It is only called from the loop goroutine. A cancelled worker leaves the
// queue for finishJobs, whose context still lets a job run.
func (w *worker) drainJobs() bool {
	drained := false

	for w.ctx.Err() == nil {
		select {
		case j := <-w.jobs:
			j.result <- w.executeJob(w.ctx, j)
			// After the reply, so no reader waits for indexing or an eviction.
			// Indexing goes first: the text counts against the cap.
			w.indexBodyAfter(j)
			w.holdBodyCapAfter(j)
			w.publishFetchedSnippets()
			drained = true
		default:
			return drained
		}
	}

	return drained
}

// drainJobsDuringSync is the sync-pass checkpoint (016 §2.7, velo-39k): it runs
// any queued user job and pending prefetch bodies between sync commands so an
// on-open body fetch or visible-page prefetch is never stuck behind a long
// background pass. It runs on the loop goroutine (syncOnce is called from the
// loop), so it never races drainJobs or the prefetch queue; the fetches still
// run on the foreground lane, only their scheduling moves.
func (w *worker) drainJobsDuringSync() {
	for {
		didWork := w.drainJobs()

		if w.runNextSnippets() {
			didWork = true
		}

		if w.runNextPrefetch() {
			didWork = true
		}

		// A send submitted off the loop during this pass is filed here, so its
		// Sent copy, draft delete and `sent` event do not wait for the pass.
		if w.drainSendDone() {
			didWork = true
		}

		if !didWork {
			return
		}

		w.markActivity()
	}
}

// yieldSync runs the active sync pass's checkpoint before the next sync IMAP
// command when user work (a queued job or prefetched body) is pending, so user
// work preempts the pass at command boundaries (velo-39k). With nothing
// pending it does nothing, so a sync pass with no user work has no checkpoint
// overhead.
func (w *worker) yieldSync() {
	if w.syncCheckpoint == nil {
		return
	}

	if len(w.jobs) == 0 && len(w.sendDone) == 0 && len(w.snippetPending) == 0 &&
		(w.prefetch == nil || w.prefetch.len() == 0) {
		return
	}

	w.syncCheckpoint()
}

// wake is what ended a wait.
type wake int

const (
	wakeTimer wake = iota
	wakeTouch
	wakeSync
	wakeStop
	wakeJob
	wakeSend
	wakeFlush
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
	armed := w.cfg.Clock.Now()
	if !armed.Before(wakeAt) {
		return wakeTimer
	}

	// Not wakeAt: a clock that moved before NewTimer makes the timer expire
	// later, and the loop stays parked until it does. A clock that moves between
	// NewTimer and here leaves this later than the real expiry, so a test must
	// only advance a settled worker.
	w.parkMu.Lock()
	w.parkUntil = armed.Add(remaining)
	w.parkMu.Unlock()

	w.setParked(true)
	defer w.setParked(false)

	select {
	case <-w.ctx.Done():
		return wakeStop
	case <-w.touchCh:
		return wakeTouch
	case <-w.syncCh:
		return wakeSync
	case <-w.idleCh:
		// An IDLE update is treated exactly like a Trigger: a pass is requested
		// without resetting the backoff ladder (022).
		return wakeSync
	case <-w.jobNotify:
		return wakeJob
	case <-w.prefetchWake:
		return wakeJob
	case <-w.sendNotify:
		return wakeSend
	case req := <-w.flushCh:
		w.setParked(false)

		// A shutdown flush: submit pending sends now, then acknowledge. The loop
		// is blocked here, so it owns the outbox and no file write races. The
		// submit runs under the caller's budget, so a silent server cannot hold
		// the exit past the §17 shutdown budget (review B2).
		w.serveFlush(req)

		return wakeTimer
	case <-timer.Chan():
		return wakeTimer
	}
}

// setParked records whether the loop is blocked in wait(), swapping parkCh so
// parked() reports the current state. It is idempotent. A loop entering wait()
// with a wake already queued is not parked.
func (w *worker) setParked(parked bool) {
	w.parkMu.Lock()
	defer w.parkMu.Unlock()

	w.setParkedLocked(parked && !w.wakeQueued())
}

func (w *worker) setParkedLocked(parked bool) {
	if w.parkedNow == parked {
		return
	}

	w.parkedNow = parked

	if parked {
		close(w.parkCh)

		return
	}

	w.parkCh = make(chan struct{})
}

// parked returns a channel that is closed while the loop is parked in wait().
// Tests use it to synchronise on an idle loop without sleeping. A loop whose
// wait timer has expired is about to wake, so it no longer counts as parked.
func (w *worker) parked() <-chan struct{} {
	w.parkMu.Lock()
	defer w.parkMu.Unlock()

	if w.parkedNow && !w.parkUntil.IsZero() && !w.cfg.Clock.Now().Before(w.parkUntil) {
		w.setParkedLocked(false)
	}

	return w.parkCh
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
	// Before connecting: the limits hold whether or not the server answers.
	w.trimBodies(ctx)

	// The first dial or a redial has no deadline of its own, so bound it: a dead
	// server must not pin the loop while user work waits in the queue.
	acquireCtx, cancelAcquire := boundedContext(ctx, w.cfg.Clock, syncRecoveryBudget)
	lease, err := pool.Acquire(acquireCtx, imapc.RoleBackground)
	err = budgetError(acquireCtx, "background connect", syncRecoveryBudget, err)

	cancelAcquire()

	if err != nil {
		return err
	}

	sess := newRedialSession(pool, lease)
	defer sess.release()

	if err := w.syncPassWith(ctx, sess, w.drainJobsDuringSync); err != nil {
		// Poison so the next acquire redials a questionable connection.
		if sess.lease != nil {
			sess.lease.Poison()
		}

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

// armIdle starts the Inbox IDLE lane once, after the first successful sync. It
// records the attempt even on failure, so a server/folder that refuses IDLE
// degrades to poll-only and is not retried on every pass (022, plan §3.4). It
// runs only on the loop goroutine.
func (w *worker) armIdle(pool *imapc.Pool) {
	if w.idleAttempted {
		return
	}

	if !w.params.Capabilities.Idle {
		// No IDLE advertised: leave idleAttempted unset so a later start with
		// real capabilities (a restart) can still arm it, but do nothing now.
		return
	}

	w.idleAttempted = true
	w.startIdle(pool)
}

// startIdle acquires the idle lane, selects INBOX and subscribes to updates. On
// any failure it releases the lease and leaves IDLE off, so the 30-second poll
// carries the load. It runs only on the loop goroutine.
func (w *worker) startIdle(pool *imapc.Pool) {
	// Bounded like the background acquire: an unresponsive server must not pin
	// the loop in the dial while user work waits.
	acquireCtx, cancelAcquire := boundedContext(w.ctx, w.cfg.Clock, syncRecoveryBudget)
	lease, err := pool.Acquire(acquireCtx, imapc.RoleIdle)
	cancelAcquire()

	if err != nil {
		w.log.Warn("worker: idle lane acquire failed", "user_hash", w.hash)

		return
	}

	sess := lease.Session()

	if _, err := sess.Select(w.ctx, idleInbox, nil); err != nil {
		// A mailbox with no INBOX (or a refused SELECT) leaves IDLE off and
		// falls back to polling.
		w.log.Warn("worker: idle select refused", "user_hash", w.hash)
		lease.Release()

		return
	}

	handle, err := sess.Idle(w.ctx, w.idleUpdate)
	if err != nil {
		w.log.Warn("worker: idle subscribe failed", "user_hash", w.hash)
		lease.Release()

		return
	}

	w.idleLease = lease
	w.idleHandle = handle
	w.idleReissue = w.cfg.Clock.Now().Add(idleReissueInterval)
}

// idleUpdate hands an IDLE update to the loop without blocking the connection
// (the library may call the handler from its own goroutine).
func (w *worker) idleUpdate(imapc.Update) {
	w.signal(w.idleCh)
}

// stopIdle stops IDLE and releases the idle lease. It is safe when IDLE is off.
func (w *worker) stopIdle() {
	if w.idleHandle != nil {
		if err := w.idleHandle.Stop(); err != nil {
			w.log.Warn("worker: idle stop failed", "user_hash", w.hash)
		}

		w.idleHandle = nil
	}

	if w.idleLease != nil {
		w.idleLease.Release()
		w.idleLease = nil
	}

	w.idleReissue = time.Time{}
}

// restartIdle re-issues IDLE: stop the current subscription, then start a fresh
// one before a server-side idle timeout drops it (SPEC §6.5).
func (w *worker) restartIdle(pool *imapc.Pool) {
	w.stopIdle()
	w.startIdle(pool)
}
