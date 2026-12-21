package worker

import (
	"context"
	"database/sql"
	"errors"
	"log/slog"
	"net/url"
	"strconv"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/smtpc"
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

	// readConn is one lazily-opened cache handle shared by the read helpers.
	// Opening a fresh handle per read re-ran the rebuild probe and a Touch write
	// (fsync) on every helper call; on a loaded host that file I/O dominated the
	// test and pushed it over the 1s budget. The worker is the only writer and
	// tests read only after it settles, so one pooled reader sees every commit
	// (WAL). It is nil until the first read, opened after the worker has written.
	readMu   sync.Mutex
	readConn *store.Cache

	userID int64
	key    store.UserKey

	// capsOverride, when set, is the capability set params() reports, so a test
	// can model a worker started on a server class (e.g. no IDLE) whose params
	// came from a restart (022, plan §5). The zero value means full caps.
	capsOverride imapc.Capabilities

	// smtp is the submission endpoint params() reports; the zero value is an empty
	// untrusted endpoint, which the fake SMTP accepts.
	smtp smtpc.Config
	// failPassword makes the password reader fail, to model a vault that can no
	// longer open the secret. Set it after the worker's IMAP session is up.
	failPassword atomic.Bool

	mu      sync.Mutex
	authEnd []int64
	syncs   chan syncRecord
}

// harnessOptions tunes a harness for the 022 trigger tests: a dedicated idle
// stop and a capability set applied to both the fake server and the worker's
// StartParams (so the worker sees the same server class a real restart would).
type harnessOptions struct {
	idleStop time.Duration
	caps     imapc.Capabilities // zero value (Rev1 false) means full caps
	fullCaps bool
}

// newHarness builds a harness with full-capability mail server credentials and a
// real cache root in t.TempDir(), using a fake role store.
func newHarness(t *testing.T) *harness {
	t.Helper()

	return newHarnessAt(t, store.NewPaths(t.TempDir()), newFakeRoles(), nil)
}

// newHarnessWithOptions builds a harness with a dedicated idle stop and an
// explicit capability set on both the fake server and the worker's StartParams.
// It creates its own cache root and fake role store, so it never disturbs the
// shared harness defaults (022, plan §5).
func newHarnessWithOptions(t *testing.T, opts harnessOptions) *harness {
	t.Helper()

	h := newHarnessAt(t, store.NewPaths(t.TempDir()), newFakeRoles(), nil)

	if !opts.fullCaps {
		h.mail.SetCapabilities(opts.caps)
		h.capsOverride = opts.caps
	}

	if opts.idleStop > 0 {
		h.mgr.cfg.IdleStop = opts.idleStop
	}

	return h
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

	// Open a prepared-schema cache first, so the worker's own OpenCache keeps it
	// instead of parsing the schema per test (TESTING §7).
	seedCache(t, paths, h.key.Hash())

	authFailure := func(_ context.Context, userID int64) {
		h.mu.Lock()
		h.authEnd = append(h.authEnd, userID)
		h.mu.Unlock()

		if velo != nil {
			_ = velo.DeleteAllSessions(context.Background(), userID)
		}
	}

	h.mgr = New(Config{
		Paths:  paths,
		Roles:  roles,
		Opener: mail,
		Clock:  h.clock,
		Logger: logger,
		// A varying, deterministic randomness source, so the draft and action
		// paths take the same branch production does (024 review B1: the nil
		// fallback used to mint one repeated Message-ID).
		Rand:          testsupport.Random(t),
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

		h.readMu.Lock()
		if h.readConn != nil {
			_ = h.readConn.Close()
			h.readConn = nil
		}
		h.readMu.Unlock()
	})

	return h
}

// params is a valid StartParams for the harness's fake server and cache.
func (h *harness) params() StartParams {
	caps := imapctest.FullCapabilities()
	if h.capsOverride.Rev1 {
		caps = h.capsOverride
	}

	return StartParams{
		UserID:       h.userID,
		UserKey:      h.key,
		IMAP:         imapc.Config{Host: "imap.example.test", Port: 993, Security: imapc.SecurityTLS, Trusted: true},
		Capabilities: caps,
		SMTP:         h.smtp,
		Password: func() (string, error) {
			if h.failPassword.Load() {
				return "", errors.New("vault: cannot open secret")
			}

			return "canary-password", nil
		},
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

// settle waits until the worker loop is parked in wait(). A fake-clock timer
// alone is not enough: a bounded acquire or redial arms one while the loop is
// still busy, so settle also waits for the loop's own parked signal. The timer
// wait comes first so a clock advance that fired the old wait timer is observed
// before the stale parked state is read.
func (h *harness) settle() {
	h.t.Helper()

	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()

	done := make(chan struct{})

	go func() {
		defer close(done)

		if err := h.clock.BlockUntilContext(ctx, 1); err != nil {
			return
		}

		w := h.mgr.lookup(h.userID)
		if w == nil {
			return
		}

		select {
		case <-w.parked():
		case <-w.done:
		case <-ctx.Done():
		}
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

// openTestCacheForWorker opens a fresh cache in a t.TempDir() under a fixed test
// key, with no worker loop, so a test can drive the store-backed index and
// ingest primitive directly. It closes with the test.
func openTestCacheForWorker(t *testing.T) *store.Cache {
	t.Helper()

	key := store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "corpus@example.test"}

	paths := store.NewPaths(t.TempDir())
	seedCache(t, paths, key.Hash())

	c, err := store.OpenCache(context.Background(), paths, key.Hash(), nil, testsupport.NewClock(t).Now())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	return c
}

// readCache passes the harness's shared read handle to fn. One handle is opened
// lazily and reused across every read helper, so a test that reads several
// values (messages, thread, counters, cursor) pays the open probe + Touch fsync
// once, not per read. The worker is the only writer and tests read only after
// it has settled; each statement on a WAL reader sees the latest committed
// snapshot, so a reused handle still observes later writes. The mutex keeps the
// lazy init race-safe.
func (h *harness) readCache(fn func(*store.Cache)) {
	h.t.Helper()

	h.readMu.Lock()
	defer h.readMu.Unlock()

	if h.readConn == nil {
		c, err := store.OpenCache(context.Background(), store.NewPaths(h.root), h.key.Hash(), nil, h.clock.Now())
		if err != nil {
			h.t.Fatalf("OpenCache: %v", err)
		}

		h.readConn = c
	}

	fn(h.readConn)
}

// cacheMessages reads a folder's cached messages through a second handle.
func (h *harness) cacheMessages(folderName string) []store.CachedMessage {
	h.t.Helper()

	var msgs []store.CachedMessage

	h.readCache(func(c *store.Cache) {
		folders, err := c.Folders(context.Background())
		if err != nil {
			h.t.Fatalf("Folders: %v", err)
		}

		f, ok := folderByName(folders, folderName)
		if !ok {
			h.t.Fatalf("folder %q not cached", folderName)
		}

		msgs, err = c.Messages(context.Background(), f.ID)
		if err != nil {
			h.t.Fatalf("Messages: %v", err)
		}
	})

	return msgs
}

// ftsMatches counts FTS hits for a MATCH query, read through a second handle.
func (h *harness) ftsMatches(match string) int {
	h.t.Helper()

	var n int

	h.readCache(func(c *store.Cache) {
		count, err := c.FTSCount(context.Background(), match)
		if err != nil {
			h.t.Fatalf("fts match %q: %v", match, err)
		}

		n = count
	})

	return n
}

// cacheParts reads a message's parts through a second handle.
func (h *harness) cacheParts(messageRowID int64) []store.Part {
	h.t.Helper()

	var parts []store.Part

	h.readCache(func(c *store.Cache) {
		ps, err := c.Parts(context.Background(), messageRowID)
		if err != nil {
			h.t.Fatalf("Parts: %v", err)
		}

		parts = ps
	})

	return parts
}

// cacheThread reads a thread through a second handle.
func (h *harness) cacheThread(id int64) store.Thread {
	h.t.Helper()

	var th store.Thread

	h.readCache(func(c *store.Cache) {
		t, err := c.Thread(context.Background(), id)
		if err != nil {
			h.t.Fatalf("Thread: %v", err)
		}

		th = t
	})

	return th
}

// cacheAddress reads one address counter through a second handle.
func (h *harness) cacheAddress(addr string) (int, int) {
	h.t.Helper()

	var sent, recv int

	h.readCache(func(c *store.Cache) {
		_, ok, s, r, _, err := c.Address(context.Background(), addr)
		if err != nil {
			h.t.Fatalf("Address: %v", err)
		}

		if ok {
			sent, recv = s, r
		}
	})

	return sent, recv
}

// openSession opens and logs in a session against the harness's fake server.
func openSession(t *testing.T, h *harness) imapc.Session {
	t.Helper()

	sess, err := h.mail.Open(context.Background(), h.params().IMAP)
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() { _ = sess.Close() })

	user, pass := h.mail.Credentials()
	if err := sess.Login(context.Background(), user, pass); err != nil {
		t.Fatalf("Login: %v", err)
	}

	return sess
}

// cacheCursor reads a folder's backfill cursor through a second handle.
func (h *harness) cacheCursor(folderName string) uint32 {
	h.t.Helper()

	var cursor uint32

	h.readCache(func(c *store.Cache) {
		folders, err := c.Folders(context.Background())
		if err != nil {
			h.t.Fatalf("Folders: %v", err)
		}

		f, ok := folderByName(folders, folderName)
		if !ok {
			h.t.Fatalf("folder %q not cached", folderName)
		}

		cursor, err = c.OldestSyncedUID(context.Background(), f.ID)
		if err != nil {
			h.t.Fatalf("OldestSyncedUID: %v", err)
		}
	})

	return cursor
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

	w := newWorker(h.mgr.cfg, h.params(), c)

	// A worker that is never run has no loop to tear down its armed sends' timer
	// goroutines, so release them here.
	t.Cleanup(w.stopArmed)

	return w
}

// seedCache plants a prepared-schema cache at paths for h, so the next
// OpenCache keeps it instead of rebuilding the schema (TESTING §7).
func seedCache(t *testing.T, paths store.Paths, h store.UserHash) {
	t.Helper()

	if err := store.SeedCache(context.Background(), paths, h); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}
}
