package worker

import (
	"context"
	"errors"
	"fmt"
	"log/slog"
	"sync"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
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
	// OnAuthFailure is called once when a worker's credentials are refused
	// (§5.5). cmd/velo uses it to delete the user's sessions. It runs on the
	// worker goroutine and must not block.
	OnAuthFailure func(ctx context.Context, userID int64)
	// OnSyncResult, when set, receives each finished sync attempt with the
	// instant it finished (from the injected clock) and its error. Tests use it
	// to synchronise on a pass without sleeping; production may log from it.
	OnSyncResult func(userID int64, at time.Time, err error)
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

// Close stops and joins every worker. It is safe to call more than once.
func (m *Manager) Close() error {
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

	for _, w := range workers {
		w.cancel()
	}

	for _, w := range workers {
		<-w.done
	}

	return nil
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
