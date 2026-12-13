package worker

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"sync"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// fakeRoles is an in-memory RoleStore, so a role-override test never needs a
// velo.db user (the cache is still real SQLite in t.TempDir()).
type fakeRoles struct {
	mu    sync.Mutex
	roles map[int64]map[string]string
	err   error
}

func newFakeRoles() *fakeRoles { return &fakeRoles{roles: make(map[int64]map[string]string)} }

func (r *fakeRoles) set(userID int64, roles map[string]string) {
	r.mu.Lock()
	r.roles[userID] = roles
	r.mu.Unlock()
}

func (r *fakeRoles) FolderRoles(_ context.Context, userID int64) (map[string]string, error) {
	r.mu.Lock()
	defer r.mu.Unlock()

	if r.err != nil {
		return nil, r.err
	}

	return r.roles[userID], nil
}

// syncRecord is one OnSyncResult observation.
type syncRecord struct {
	at  time.Time
	err error
}

// harness bundles a fake clock, a fake mail server, a real on-disk cache and a
// Manager, so a test drives time and the mail server explicitly (TESTING §3.1,
// §5.1).
type harness struct {
	t     *testing.T
	clock *clockwork.FakeClock
	mail  *imapctest.FakeMailServer
	roles *fakeRoles
	mgr   *Manager
	root  string

	handler *testsupport.RecordingHandler

	userID int64
	key    store.UserKey

	mu      sync.Mutex
	authEnd []int64
	syncs   chan syncRecord
}

// newHarness builds a harness with full-capability mail server credentials and a
// real cache root in t.TempDir(), using a fake role store.
func newHarness(t *testing.T) *harness {
	t.Helper()

	return newHarnessAt(t, store.NewPaths(t.TempDir()), newFakeRoles(), nil)
}

// newHarnessWithStore builds a harness whose role store and cache root come from
// a real velo.db, and whose auth-failure hook deletes the user's sessions
// (mirroring cmd/velo, SPEC §5.5). The caller sets h.userID to the store user id
// before Ensure.
func newHarnessWithStore(t *testing.T, st *store.Velo) *harness {
	t.Helper()

	return newHarnessAt(t, st.Paths(), st, st)
}

// newHarnessAt builds a harness over the given cache paths and role store. When
// velo is non-nil, it is the store whose sessions the auth-failure hook deletes.
func newHarnessAt(t *testing.T, paths store.Paths, roles RoleStore, velo *store.Velo) *harness {
	t.Helper()

	handler := testsupport.NewRecordingHandler()
	logger := slog.New(handler)

	mail := imapctest.NewFakeMailServer().
		SetCredentials("[REDACTED_EMAIL]", "canary-password").
		SetCapabilities(imapctest.FullCapabilities())

	fake, ok := roles.(*fakeRoles)
	if !ok {
		fake = nil
	}

	h := &harness{
		t:       t,
		clock:   testsupport.NewClock(t),
		mail:    mail,
		roles:   fake,
		root:    paths.DataDir(),
		handler: handler,
		userID:  42,
		key: store.UserKey{
			IMAPHost: "imap.example.test",
			IMAPPort: 993,
			Username: "[REDACTED_EMAIL]",
		},
		syncs: make(chan syncRecord, 64),
	}

	authFailure := func(_ context.Context, userID int64) {
		h.mu.Lock()
		h.authEnd = append(h.authEnd, userID)
		h.mu.Unlock()

		if velo != nil {
			_ = velo.DeleteAllSessions(context.Background(), userID)
		}
	}

	h.mgr = New(Config{
		Paths:         paths,
		Roles:         roles,
		Opener:        mail,
		Clock:         h.clock,
		Logger:        logger,
		OnAuthFailure: authFailure,
		OnSyncResult: func(_ int64, at time.Time, err error) {
			select {
			case h.syncs <- syncRecord{at: at, err: err}:
			default:
			}
		},
	})

	t.Cleanup(func() {
		if err := h.mgr.Close(); err != nil {
			t.Errorf("Manager.Close: %v", err)
		}
	})

	return h
}

// params is a valid StartParams for the harness's fake server and cache.
func (h *harness) params() StartParams {
	return StartParams{
		UserID:       h.userID,
		UserKey:      h.key,
		IMAP:         imapc.Config{Host: "imap.example.test", Port: 993, Security: imapc.SecurityTLS, Trusted: true},
		Capabilities: imapctest.FullCapabilities(),
		Password:     func() (string, error) { return "canary-password", nil },
	}
}

// start Ensures the worker and waits until its first sync has finished and the
// loop is blocked on its next timer. It never sleeps (TESTING §3.1).
func (h *harness) start() {
	h.t.Helper()

	if err := h.mgr.Ensure(context.Background(), h.params()); err != nil {
		h.t.Fatalf("Ensure: %v", err)
	}

	h.settle()
}

// settle waits until the worker has reached its wait (one fake-clock waiter).
func (h *harness) settle() {
	h.t.Helper()

	done := make(chan struct{})

	go func() {
		_ = h.clock.BlockUntilContext(context.Background(), 1)
		close(done)
	}()

	testsupport.Await(h.t, done, testsupport.DefaultTimeout)
}

// advance moves the fake clock and waits for the worker to settle again.
func (h *harness) advance(d time.Duration) {
	h.t.Helper()

	h.clock.Advance(d)
	h.settle()
}

// awaitDone waits (with a watchdog) for the worker to stop.
func (h *harness) awaitDone(w *worker) {
	h.t.Helper()

	testsupport.Await(h.t, w.done, testsupport.DefaultTimeout)
}

// nextSync returns the next recorded sync result, failing on a watchdog timeout.
func (h *harness) nextSync() syncRecord {
	h.t.Helper()

	return testsupport.Await(h.t, h.syncs, testsupport.DefaultTimeout)
}

// authFailures returns the user ids whose credentials the worker reported once.
func (h *harness) authFailures() []int64 {
	h.mu.Lock()
	defer h.mu.Unlock()

	return append([]int64(nil), h.authEnd...)
}

// workers returns the manager's tracked worker count.
func (h *harness) workers() int {
	return h.mgr.count()
}

// cacheFolders reads the worker's cache through a second handle (the worker is
// the only writer; the test reads only after the worker has settled).
func (h *harness) cacheFolders() []store.CachedFolder {
	h.t.Helper()

	c, err := store.OpenCache(context.Background(), store.NewPaths(h.root), h.key.Hash(), nil, h.clock.Now())
	if err != nil {
		h.t.Fatalf("OpenCache: %v", err)
	}

	folders, err := c.Folders(context.Background())
	if err != nil {
		_ = c.Close()
		h.t.Fatalf("Folders: %v", err)
	}

	if err := c.Close(); err != nil {
		h.t.Fatalf("Close cache: %v", err)
	}

	return folders
}

// cacheLastUsed reads the cache's last_used marker through a read-only handle,
// so the probe never stamps the very value it asserts (unlike OpenCache, which
// Touches on open). Review B1: a marker assertion must not write.
func (h *harness) cacheLastUsed() (time.Time, bool) {
	h.t.Helper()

	path := store.NewPaths(h.root).CacheDB(h.key.Hash())

	db, err := sql.Open("sqlite", readOnlyDSN(path))
	if err != nil {
		h.t.Fatalf("open cache read-only: %v", err)
	}

	defer func() { _ = db.Close() }()

	var value string

	err = db.QueryRowContext(context.Background(),
		`SELECT value FROM meta WHERE key = 'last_used'`).Scan(&value)
	if errors.Is(err, sql.ErrNoRows) {
		return time.Time{}, false
	}

	if err != nil {
		h.t.Fatalf("read last_used: %v", err)
	}

	secs, err := strconv.ParseInt(value, 10, 64)
	if err != nil {
		h.t.Fatalf("parse last_used: %v", err)
	}

	return time.Unix(secs, 0).UTC(), true
}

// readOnlyDSN builds a read-only SQLite DSN, so a probe cannot write.
func readOnlyDSN(path string) string {
	u := url.URL{Scheme: "file", Path: path}
	u.RawQuery = url.Values{"mode": []string{"ro"}}.Encode()

	return u.String()
}

// folderByName finds a folder in a slice by name.
func folderByName(folders []store.CachedFolder, name string) (store.CachedFolder, bool) {
	for _, f := range folders {
		if f.Name == name {
			return f, true
		}
	}

	return store.CachedFolder{}, false
}

// mustWorker builds a worker over a fresh cache handle for driving syncFolders
// directly (plan §5: a test drives one writer, never the loop and syncFolders
// concurrently). The cache closes with the test.
func mustWorker(t *testing.T, h *harness) *worker {
	t.Helper()

	c, err := store.OpenCache(context.Background(), store.NewPaths(h.root), h.key.Hash(), nil, h.clock.Now())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return newWorker(h.mgr.cfg, h.params(), c)
}
