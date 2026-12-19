//go:build interop

package interop

import (
	"context"
	"log/slog"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// workerHarness runs Velo's real account worker against one Dovecot account, so
// the P1 source-of-truth checks drive the production path, not a stub
// (TESTING §2.3). It owns a velo.db, a per-test cache and the manager.
type workerHarness struct {
	t      *testing.T
	c      *imapCase
	store  *store.Velo
	paths  store.Paths
	key    store.UserKey
	userID int64
	mgr    *worker.Manager
	params worker.StartParams
	syncs  chan syncResult
}

// syncResult is one finished pass observed through OnSyncResult.
type syncResult struct {
	at  time.Time
	err error
}

// newWorkerHarness builds the worker world for an already-opened imapCase and
// waits for its first sync to complete, so the cache is populated before a test
// acts on it.
func newWorkerHarness(t *testing.T, c *imapCase) *workerHarness {
	t.Helper()

	paths := store.NewPaths(t.TempDir())

	st, err := store.Open(context.Background(), paths.DataDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	key := store.UserKey{IMAPHost: c.endpoint.Host, IMAPPort: c.endpoint.Port, Username: c.username}

	user, err := st.UpsertUser(context.Background(), key, time.Now()) //nolint:forbidigo // interop tier may read the clock (TESTING §11.4)
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	h := &workerHarness{
		t:      t,
		c:      c,
		store:  st,
		paths:  paths,
		key:    key,
		userID: user.ID,
		syncs:  make(chan syncResult, 32),
	}

	// The interop tier is one of the few places a real clock is meant to run
	// (TESTING §11.4 permits it outside unit tests); waits are event-driven via
	// OnSyncResult, never sleeps.
	h.mgr = worker.New(worker.Config{
		Paths:  paths,
		Roles:  st,
		Opener: c.Opener(),
		Clock:  clockwork.NewRealClock(),
		Logger: slog.New(slog.DiscardHandler),
		Rand:   testsupport.Random(t),
		OnSyncResult: func(_ int64, at time.Time, err error) {
			select {
			case h.syncs <- syncResult{at: at, err: err}:
			default:
			}
		},
	})

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second) //nolint:forbidigo // bounded teardown, not a test delay
		defer cancel()

		_ = h.mgr.CloseWithin(ctx, 10*time.Second)
	})

	h.params = worker.StartParams{
		UserID:       user.ID,
		UserKey:      key,
		IMAP:         c.endpoint,
		Capabilities: c.Capabilities(),
		Password:     func() (string, error) { return c.password, nil },
	}

	if err := h.mgr.Ensure(context.Background(), h.params); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	h.open() // INBOX must exist before an append; the worker's first sync creates it.
	h.awaitSync()

	return h
}

// awaitSync waits for the next finished pass and fails on a sync error.
func (h *workerHarness) awaitSync() {
	h.t.Helper()

	res := testsupport.Await(h.t, h.syncs, 60*time.Second)
	if res.err != nil {
		h.t.Fatalf("sync pass failed: %v", res.err)
	}
}

// trigger asks for an immediate pass and waits for it to finish. It drops any
// already-buffered results first, so the pass it waits on is the one requested
// here.
func (h *workerHarness) trigger() {
	h.t.Helper()

	for {
		select {
		case <-h.syncs:
			continue
		default:
		}

		break
	}

	h.mgr.Trigger(h.userID)
	h.awaitSync()
}

// open ensures the account's INBOX exists by logging in once through Velo's
// factory (Dovecot creates INBOX on SELECT).
func (h *workerHarness) open() {
	h.t.Helper()

	sess, err := h.c.Opener().Open(context.Background(), h.c.endpoint)
	if err != nil {
		h.t.Fatalf("open: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if err := sess.Login(context.Background(), h.c.username, h.c.password); err != nil {
		h.t.Fatalf("login: %v", err)
	}

	if _, err := sess.Select(context.Background(), "INBOX", nil); err != nil {
		h.t.Fatalf("select INBOX: %v", err)
	}
}

// readCache opens the worker's cache read-only for assertions.
func (h *workerHarness) readCache() *store.Cache {
	h.t.Helper()

	c, err := store.OpenCacheRead(context.Background(), h.paths, h.key.Hash(), nil)
	if err != nil {
		h.t.Fatalf("OpenCacheRead: %v", err)
	}

	h.t.Cleanup(func() { _ = c.Close() })

	return c
}

// cacheMessages reads one folder's cached rows by folder name.
func (h *workerHarness) cacheMessages(folder string) []store.CachedMessage {
	h.t.Helper()

	c := h.readCache()

	folders, err := c.Folders(context.Background())
	if err != nil {
		h.t.Fatalf("Folders: %v", err)
	}

	for _, f := range folders {
		if f.Name == folder {
			msgs, err := c.Messages(context.Background(), f.ID)
			if err != nil {
				h.t.Fatalf("Messages(%s): %v", folder, err)
			}

			return msgs
		}
	}

	return nil
}
