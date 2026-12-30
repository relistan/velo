package worker

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/smtpc"
	"velo/internal/store"
)

// defaultIdleStop is how long a worker lives after its last activity
// (SPEC §7: "ten minutes after the last request").
const defaultIdleStop = 10 * time.Minute

// ErrClosed reports an Ensure after Close.
var ErrClosed = errors.New("worker: manager closed")

// Clock is the slice of time the worker needs: the current instant and a timer
// it arms for its next deadline (TESTING §3.1, §4.5). clockwork.Clock (real and
// fake) satisfies it exactly, since NewTimer returns clockwork.Timer.
type Clock interface {
	Now() time.Time
	NewTimer(d time.Duration) clockwork.Timer
}

// RoleStore reads a user's special-folder overrides (SPEC §8.1). *store.Velo
// satisfies it; a test can supply a fake.
type RoleStore interface {
	FolderRoles(ctx context.Context, userID int64) (map[string]string, error)
}

// Config is the Manager's policy and dependencies, all injected by cmd/velo.
type Config struct {
	// Paths is the data-directory layout the worker opens caches under.
	Paths store.Paths
	// Roles reads the per-user role overrides; required.
	Roles RoleStore
	// Opener dials unauthenticated IMAP sessions (the pool logs in). Required.
	Opener imapc.Opener
	// Clock drives idle-stop and backoff; required.
	Clock Clock
	// Logger receives worker logs; nil discards.
	Logger *slog.Logger
	// IdleStop overrides the ten-minute idle window; zero uses the default.
	IdleStop time.Duration
	// AttachmentMaxBytes caps a part/whole-message fetch for downloads (017,
	// SPEC §9.4) and is the attachment_mb gate for a full draft save (024); it
	// comes from limits.attachment_mb. Zero uses a safe default.
	AttachmentMaxBytes int64
	// DraftAutosaveBytes is the draft_autosave_mb gate (024, SPEC §12.1). An
	// autosave whose built message would exceed it appends without attachments.
	// Zero uses the 1 MiB default.
	DraftAutosaveBytes int64
	// BodyDays and BodyDiskBytes bound the cached bodies (SPEC §9.2); they come
	// from limits.body_days and limits.body_disk_mb. Zero means no bound.
	BodyDays      int
	BodyDiskBytes int64
	// OnAuthFailure is called once when a worker's credentials are refused
	// (§5.5). cmd/velo uses it to delete the user's sessions. It runs on the
	// worker goroutine and must not block.
	OnAuthFailure func(ctx context.Context, userID int64)
	// OnSyncResult, when set, receives each finished sync attempt with the
	// instant it finished (from the injected clock) and its error. Tests use it
	// to synchronise on a pass without sleeping; production may log from it.
	OnSyncResult func(userID int64, at time.Time, err error)
	// Publisher receives the hint events a pass produces (020, SPEC §14.3): one
	// `counts`, one `changed` (also on a failed pass that committed changes, so
	// a retry cannot hide them), and coarse `sync` progress during the first
	// sync. nil publishes nothing, so worker tests need no hub.
	Publisher events.Publisher
	// Rand is the randomness source the action executor uses to mint action ids
	// (021, TESTING §4.5) and draft compose uses to mint Message-IDs (024). nil
	// uses a per-worker varying fallback; cmd/velo injects random.Reader() and
	// the test harness injects testsupport.Random so tests take the production
	// path.
	Rand io.Reader
	// SMTPDialer is the submission boundary the outbox sends through (025,
	// SPEC §12.3). nil refuses every send with a transport failure, so a worker
	// without submission wired still files nothing and never panics.
	SMTPDialer smtpc.Dialer
	// SMTPAuth is the operator's smtp.auth policy: whether the operator's
	// default endpoint authenticates (a user's own server always does). false
	// means a trusted internal relay that takes no credentials (SPEC §4).
	SMTPAuth bool
	// SMTPSavesSent is the operator's smtp.saves_sent policy: "auto", "true" or
	// "false" (SPEC §12.4).
	SMTPSavesSent string
}

// StartParams is what a sign-in hands the manager to start a worker (SPEC §5.2,
// §7). Password defers decryption to the first dial, so the plaintext reaches
// only the pool and is never logged, stored or put in an event's String form.
type StartParams struct {
	UserID       int64
	UserKey      store.UserKey
	IMAP         imapc.Config
	Capabilities imapc.Capabilities
	Password     func() (string, error)
	// SMTP is the submission endpoint the outbox dials (025, SPEC §12.3). The
	// API fills it from the user row, resolving the operator default when the row
	// carries none.
	SMTP smtpc.Config
	// SMTPUsername is this session's separate SMTP login, or "" to authenticate
	// as the IMAP username (SPEC §5.6). It is not a secret.
	SMTPUsername string
	// SMTPPassword returns this session's separate SMTP password, or ("", nil)
	// for same-as-IMAP (SPEC §5.6). nil means same-as-IMAP.
	SMTPPassword func() (string, error)
	// SMTPPasswordSet reports whether this session carries a separate SMTP
	// password, so the worker knows whether to prefer it over the IMAP one.
	SMTPPasswordSet bool
}

// Manager owns one worker per user (SPEC §7). Ensure coalesces duplicate starts
// to one worker, Touch resets a worker's idle clock, Trigger asks for an
// immediate sync, Stop joins one worker and Close joins them all.
type Manager struct {
	cfg Config

	mu      sync.Mutex
	workers map[int64]*worker
	closed  bool
}

// New builds a Manager. A nil Logger discards and a zero IdleStop uses the
// ten-minute default.
func New(cfg Config) *Manager {
	if cfg.Logger == nil {
		cfg.Logger = slog.New(slog.DiscardHandler)
	}

	if cfg.IdleStop <= 0 {
		cfg.IdleStop = defaultIdleStop
	}

	return &Manager{cfg: cfg, workers: make(map[int64]*worker)}
}

// Ensure starts the user's worker if none is live, returning immediately
// without waiting for the first sync (plan-review note 2). A dead worker (one
// that idle-stopped or hit an auth failure) is replaced. It is idempotent.
func (m *Manager) Ensure(ctx context.Context, p StartParams) error {
	if p.UserID == 0 {
		return errors.New("worker: ensure: missing user id")
	}

	if p.Password == nil {
		return errors.New("worker: ensure: missing password func")
	}

	m.mu.Lock()

	if m.closed {
		m.mu.Unlock()

		return ErrClosed
	}

	if existing, ok := m.workers[p.UserID]; ok {
		select {
		case <-existing.done:
			// The previous worker has stopped; fall through and replace it.
			delete(m.workers, p.UserID)
		default:
			m.mu.Unlock()

			// A live worker is not restarted, so a start that carries a separate
			// sending password (a second sign-in, or the first request after one)
			// must hand it to the running worker or every send would keep using
			// the IMAP password (SPEC §5.6, review B1). It runs outside the lock
			// because reading the secret may reach the vault.
			existing.adoptStart(p)

			return nil
		}
	}

	// The worker is the cache's single writer (SPEC §7), so the cache is opened
	// under the manager lock: two Ensures can never open two writers.
	cache, err := store.OpenCache(ctx, m.cfg.Paths, p.UserKey.Hash(), m.cfg.Logger, m.cfg.Clock.Now())
	if err != nil {
		m.mu.Unlock()

		return fmt.Errorf("worker: open cache: %w", err)
	}

	w := newWorker(m.cfg, p, cache)
	m.workers[p.UserID] = w

	m.mu.Unlock()

	go w.run()

	return nil
}

// Touch records activity for the user, pushing back the idle deadline. It is a
// no-op for an unknown user.
func (m *Manager) Touch(userID int64) {
	m.mu.Lock()
	w := m.workers[userID]
	m.mu.Unlock()

	if w != nil {
		w.touch()
	}
}

// Trigger asks the user's worker for an immediate sync. Triggers coalesce: a
// sync already pending absorbs another (SPEC §9.3). It is a no-op for an
// unknown user.
func (m *Manager) Trigger(userID int64) {
	m.mu.Lock()
	w := m.workers[userID]
	m.mu.Unlock()

	if w != nil {
		w.requestSync()
	}
}

// Stop joins the user's worker, waiting for it to finish or ctx to cancel.
func (m *Manager) Stop(ctx context.Context, userID int64) error {
	m.mu.Lock()
	w := m.workers[userID]
	delete(m.workers, userID)
	m.mu.Unlock()

	if w == nil {
		return nil
	}

	return w.stop(ctx)
}

// Close stops and joins every worker. It is safe to call more than once. The
// workers' final flush is bounded by a fresh shutdown budget (or by the drain
// deadline already spent, if nothing is left), never by a wedged submission
// endpoint, so Close returns within the §17 budget (review B2).
func (m *Manager) Close() error {
	return m.CloseWithin(context.Background(), shutdownFlushTimeout)
}

// CloseWithin stops and joins every worker, giving their final pending-send flush
// at most budget (less whatever ctx already accounts for) and waiting at most ctx.
func (m *Manager) CloseWithin(ctx context.Context, budget time.Duration) error {
	m.mu.Lock()

	if m.closed {
		m.mu.Unlock()

		return nil
	}

	m.closed = true
	workers := make([]*worker, 0, len(m.workers))

	for _, w := range m.workers {
		workers = append(workers, w)
	}

	m.workers = make(map[int64]*worker)

	m.mu.Unlock()

	// One bounded context per worker carries its final flush budget; the cancels
	// run after every worker is joined so a timer watcher never outlives Close.
	cancels := make([]context.CancelFunc, 0, len(workers))

	for _, w := range workers {
		flushCtx, cancel := boundedContext(ctx, m.cfg.Clock, budget)
		cancels = append(cancels, cancel)

		w.setCloseFlushContext(flushCtx)
		w.cancel()
	}

	defer func() {
		for _, cancel := range cancels {
			cancel()
		}
	}()

	for _, w := range workers {
		select {
		case <-w.done:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	return nil
}

// FlushSends asks every live worker to submit its pending sends now, before exit
// (SPEC §12.3, §17). It waits for each within ctx. A worker with no pending sends
// returns immediately. It must be called before Close.
func (m *Manager) FlushSends(ctx context.Context) {
	m.mu.Lock()

	workers := make([]*worker, 0, len(m.workers))
	for _, w := range m.workers {
		workers = append(workers, w)
	}

	m.mu.Unlock()

	for _, w := range workers {
		w.flushAsync(ctx)
	}
}

// SetSMTPCredentials updates a live worker's in-memory SMTP login and password
// so a change takes effect without a restart (SPEC §5.6). username "" means the
// IMAP username and set false the IMAP password. It is a no-op when no worker is
// live, because the next start reads the session's new sealed secret.
func (m *Manager) SetSMTPCredentials(userID int64, username, password string, set bool) {
	w := m.liveWorker(userID)
	if w == nil {
		return
	}

	w.setSMTPCredentials(username, password, set)
}

// SetSMTPUsername updates only a live worker's in-memory SMTP login and keeps the
// SMTP password it holds (SPEC §5.6, velo-bf4). username "" means the IMAP
// username. It is a no-op when no worker is live.
func (m *Manager) SetSMTPUsername(userID int64, username string) {
	w := m.liveWorker(userID)
	if w == nil {
		return
	}

	w.setSMTPUsername(username)
}

// count reports the number of tracked workers. It exists for tests in this
// package to assert coalescing without reaching into the map.
func (m *Manager) count() int {
	m.mu.Lock()
	defer m.mu.Unlock()

	return len(m.workers)
}

// lookup returns the worker for userID, or nil. Tests use it to observe
// lifecycle state; production code goes through Touch/Trigger/Stop.
func (m *Manager) lookup(userID int64) *worker {
	m.mu.Lock()
	defer m.mu.Unlock()

	return m.workers[userID]
}

// Submit routes a folder mutation to the user's worker and waits for its reply,
// or ctx's cancellation (013, plan §2.4). When no live worker exists it calls
// ensure to start one (the first-request start §7 promised) and retries once if
// the worker stopped between Ensure and submission (the idle-stop race, plan
// §3). It returns ctx.Err() when the caller gives up: a job already queued still
// runs to completion and its buffered reply is discarded, while one still
// waiting for room in a full queue is dropped and never runs, except a send or
// draft save, which waits for room regardless.
//
// A part fetch (JobFetchPart) does not join the worker's queue: it runs on the
// caller's goroutine over a bounded set of part connections (up to
// imapc.MaxPartConns per user), so a page of inline images fetches in parallel
// and neither waits for nor delays the loop's other work (SPEC §6.5). A search
// pass (JobSearch) runs the same way, and so does an Undo Send, which touches
// only the outbox: queued behind a stuck loop it could miss the deadline and let
// the message go.
func (m *Manager) Submit(
	ctx context.Context, userID int64, j *Job, ensure func(context.Context) error,
) (JobResult, error) {
	switch j.Kind {
	case JobFetchPart:
		return m.submitOffLoop(ctx, userID, j, ensure, (*worker).runPart)
	case JobSearch:
		return m.submitOffLoop(ctx, userID, j, ensure, (*worker).runSearch)
	case JobSendUndo:
		return m.submitOffLoop(ctx, userID, j, ensure, (*worker).runSendUndo)
	}

	for attempt := 0; attempt < 2; attempt++ {
		w := m.liveWorker(userID)

		if w == nil {
			if ensure == nil {
				return JobResult{}, ErrNoWorker
			}

			if err := ensure(ctx); err != nil {
				return JobResult{}, err
			}

			w = m.liveWorker(userID)
			if w == nil {
				return JobResult{}, ErrNoWorker
			}
		}

		if err := w.enqueue(ctx, j); err != nil {
			if !errors.Is(err, errWorkerStopped) {
				return JobResult{}, err
			}

			// The worker stopped between lookup and enqueue; retry once with a
			// fresh start.
			j = cloneJob(j)

			continue
		}

		select {
		case res := <-j.result:
			return res, nil
		case <-ctx.Done():
			// Let the worker finish the command; its buffered reply is dropped.
			return JobResult{}, ctx.Err()
		}
	}

	return JobResult{}, ErrNoWorker
}

// submitOffLoop runs a job off the job loop. Like Submit it starts a worker
// when none is live and retries once when the worker stopped in between.
func (m *Manager) submitOffLoop(
	ctx context.Context, userID int64, j *Job, ensure func(context.Context) error,
	run func(*worker, context.Context, *Job) (JobResult, error),
) (JobResult, error) {
	for attempt := 0; attempt < 2; attempt++ {
		w := m.liveWorker(userID)

		if w == nil {
			if ensure == nil {
				return JobResult{}, ErrNoWorker
			}

			if err := ensure(ctx); err != nil {
				return JobResult{}, err
			}

			w = m.liveWorker(userID)
			if w == nil {
				return JobResult{}, ErrNoWorker
			}
		}

		res, err := run(w, ctx, j)
		if errors.Is(err, errWorkerStopped) {
			continue
		}

		return res, err
	}

	return JobResult{}, ErrNoWorker
}

// Enqueue hands j to the user's worker without waiting for it to run
// (velo-e1m). It starts the worker when none is live and retries once if the
// worker stopped between lookup and enqueue, exactly as Submit does. Returning
// once the job is in the worker's queue means the caller can answer the HTTP
// request knowing the intent is recorded and any later Submit (such as an
// immediate Undo) is ordered behind it. The job's buffered reply is dropped. An
// error, including ctx's while the queue is full, means the job will never run.
func (m *Manager) Enqueue(
	ctx context.Context, userID int64, j *Job, ensure func(context.Context) error,
) error {
	for attempt := 0; attempt < 2; attempt++ {
		w := m.liveWorker(userID)

		if w == nil {
			if ensure == nil {
				return ErrNoWorker
			}

			if err := ensure(ctx); err != nil {
				return err
			}

			w = m.liveWorker(userID)
			if w == nil {
				return ErrNoWorker
			}
		}

		if err := w.enqueue(ctx, j); err != nil {
			if !errors.Is(err, errWorkerStopped) {
				return err
			}

			j = cloneJob(j)

			continue
		}

		return nil
	}

	return ErrNoWorker
}

// liveWorker returns the user's worker if one exists and has not stopped.
func (m *Manager) liveWorker(userID int64) *worker {
	m.mu.Lock()
	defer m.mu.Unlock()

	w := m.workers[userID]
	if w == nil {
		return nil
	}

	select {
	case <-w.done:
		return nil
	default:
		return w
	}
}

// cloneJob makes a fresh job with the same fields and a new reply channel, for
// the single retry after a stopped worker.
func cloneJob(j *Job) *Job {
	clone := newJob(j.Kind)
	clone.ID = j.ID
	clone.Name = j.Name
	clone.Parent = j.Parent
	clone.Force = j.Force
	clone.MessageID = j.MessageID
	clone.Part = j.Part
	clone.MessageIDs = append([]int64(nil), j.MessageIDs...)
	clone.Action = j.Action
	clone.ActionID = j.ActionID
	clone.UndoID = j.UndoID
	clone.Draft = j.Draft
	clone.DraftClaim = j.DraftClaim
	clone.SendDelay = j.SendDelay
	clone.SendID = j.SendID
	clone.SearchQuery = j.SearchQuery

	return clone
}
