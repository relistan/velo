package api

import (
	"context"
	"crypto/sha256"
	"errors"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file holds the fakes and harness the cache-reading API tests drive (013):
// a scripted Authenticator, a minimal AccountStore over a real velo.db, and a
// recording Workers registry that runs jobs through a fake executor.

// uuid is a fixed session cookie value the fakes accept.
const testSessionValue = "sid.key"

// fakeAuth authenticates one cookie value and returns a scripted session.
type fakeAuth struct {
	// userID is the resolved user; zero means every cookie is signed out.
	userID int64
	// newCookie, when set, is re-minted on the next Authenticate.
	newCookie *auth.Cookie
	// sessionHash is the fixed-size session key the edge rate-limits with (035).
	sessionHash [sha256.Size]byte
	calls       int
	// smtpSet scripts whether the session reports a separate SMTP password; the
	// credentials pair records its change here (025).
	smtpSet          bool
	updateCalls      int
	lastSMTPPassword string
	// usernameCalls counts username-only updates, which keep the password
	// (velo-bf4).
	usernameCalls int
	smtpUsername  string
	// signOutCalls and signOutOthersCalls record DELETE /api/session (031).
	signOutCalls       int
	signOutOthersCalls int
}

func (f *fakeAuth) Authenticate(_ context.Context, raw string) (auth.Authenticated, error) {
	f.calls++

	if f.userID == 0 || raw != testSessionValue {
		return auth.Authenticated{}, auth.ErrSignedOut
	}

	sess := auth.Authenticated{
		UserID:             f.userID,
		Remember:           f.newCookie != nil,
		SessionHash:        f.sessionHash,
		IMAPPassword:       func() (string, error) { return "canary-password", nil },
		SMTPPassword:       func() (string, error) { return "", nil },
		SMTPUsername:       f.smtpUsername,
		SMTPCredentialsSet: f.smtpSet,
		SMTPPasswordSet:    f.lastSMTPPassword != "",
		NewCookie:          f.newCookie,
	}

	return sess, nil
}

// UpdateSMTPCredentials records the last set/clear and the password, so a test
// can assert PUT/DELETE /api/smtp_credentials reached the manager (025).
func (f *fakeAuth) UpdateSMTPCredentials(
	_ context.Context, raw string, username string, password *string,
) error {
	f.calls++

	if f.userID == 0 || raw != testSessionValue {
		return auth.ErrSignedOut
	}

	f.updateCalls++

	f.smtpUsername = username

	if password == nil {
		f.smtpSet = username != ""
		f.lastSMTPPassword = ""

		return nil
	}

	f.smtpSet = true
	f.lastSMTPPassword = *password

	return nil
}

// UpdateSMTPUsername records a username-only update: the saved password is left
// as it was (velo-bf4).
func (f *fakeAuth) UpdateSMTPUsername(_ context.Context, raw string, username string) error {
	f.calls++

	if f.userID == 0 || raw != testSessionValue {
		return auth.ErrSignedOut
	}

	f.usernameCalls++

	f.smtpUsername = username
	f.smtpSet = username != "" || f.lastSMTPPassword != ""

	return nil
}

// SignOut records a self sign-out (031).
func (f *fakeAuth) SignOut(_ context.Context, raw string) error {
	f.calls++

	if raw != testSessionValue && raw != "" {
		return auth.ErrSignedOut
	}

	f.signOutCalls++

	return nil
}

// SignOutOthers records a sign-out-everywhere (031).
func (f *fakeAuth) SignOutOthers(_ context.Context, raw string) error {
	f.calls++

	if raw != testSessionValue && raw != "" {
		return auth.ErrSignedOut
	}

	f.signOutOthersCalls++

	return nil
}

// fakeAccounts implements AccountStore over in-memory values (the cache it backs
// with real SQLite is opened separately per test through store.OpenCacheRead).
type fakeAccounts struct {
	user     store.User
	settings store.Settings
	err      error
	paths    store.Paths

	settingsMu sync.Mutex
	sendersMu  sync.Mutex
	senders    []string
}

func (f *fakeAccounts) UserByID(_ context.Context, id int64) (store.User, error) {
	if f.err != nil {
		return store.User{}, f.err
	}

	if id != f.user.ID {
		return store.User{}, store.ErrNotFound
	}

	return f.user, nil
}

func (f *fakeAccounts) Settings(_ context.Context, _ int64) (store.Settings, error) {
	f.settingsMu.Lock()
	defer f.settingsMu.Unlock()

	return f.settings, nil
}

// SaveSettings records the saved settings so a test can assert the PATCH landed
// (031).
func (f *fakeAccounts) SaveSettings(_ context.Context, _ int64, s store.Settings) error {
	f.settingsMu.Lock()
	defer f.settingsMu.Unlock()

	f.settings = s

	return nil
}

func (f *fakeAccounts) Paths() store.Paths { return f.paths }

// ImageSenders returns the fake's allowlist (normalized, sorted-ish).
func (f *fakeAccounts) ImageSenders(_ context.Context, _ int64) ([]string, error) {
	f.sendersMu.Lock()
	defer f.sendersMu.Unlock()

	return append([]string(nil), f.senders...), nil
}

// AddImageSender adds an address to the fake's allowlist (idempotent).
func (f *fakeAccounts) AddImageSender(_ context.Context, _ int64, addr string) error {
	f.sendersMu.Lock()
	defer f.sendersMu.Unlock()

	for _, existing := range f.senders {
		if existing == addr {
			return nil
		}
	}

	f.senders = append(f.senders, addr)

	return nil
}

// RemoveImageSender removes an address from the fake's allowlist (idempotent).
func (f *fakeAccounts) RemoveImageSender(_ context.Context, _ int64, addr string) error {
	f.sendersMu.Lock()
	defer f.sendersMu.Unlock()

	kept := f.senders[:0]
	for _, existing := range f.senders {
		if existing != addr {
			kept = append(kept, existing)
		}
	}

	f.senders = kept

	return nil
}

// senderList returns a copy of the fake's allowlist for assertions.
func (f *fakeAccounts) senderList() []string {
	f.sendersMu.Lock()
	defer f.sendersMu.Unlock()

	return append([]string(nil), f.senders...)
}

// fakeWorkers records Touch/Ensure and runs submitted jobs through a scripted
// execute function. submitErr, when set, is returned by Submit itself (the
// no-worker / ensure-failure path), as opposed to a job result error.
type fakeWorkers struct {
	mu        sync.Mutex
	touched   []int64
	ensured   []worker.StartParams
	exec      func(*worker.Job) worker.JobResult
	submitErr error
	jobs      []*worker.Job
	// smtpUpdates records SetSMTPCredentials calls (025).
	smtpUsername string
	smtpPassword string
	smtpSet      bool
	smtpUpdates  int
	// usernameUpdates records SetSMTPUsername calls (velo-bf4).
	usernameUpdates int
	// stops records Stop calls (031, DELETE /api/cache).
	stops []int64
	// searchHits is the held server answer per query (029).
	searchHits map[string][]int64
}

// SetSMTPCredentials records a live-worker credential change (025).
func (f *fakeWorkers) SetSMTPCredentials(_ int64, username, password string, set bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.smtpUsername = username
	f.smtpPassword = password
	f.smtpSet = set
	f.smtpUpdates++
}

// SetSMTPUsername records a live-worker login-only change, which leaves the
// recorded password alone (velo-bf4).
func (f *fakeWorkers) SetSMTPUsername(_ int64, username string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.smtpUsername = username
	f.usernameUpdates++
}

// Stop records a worker stop (031).
func (f *fakeWorkers) Stop(_ context.Context, userID int64) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.stops = append(f.stops, userID)

	return nil
}

// stopCount returns how many Stop calls were made (031).
func (f *fakeWorkers) stopCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.stops)
}

func (f *fakeWorkers) Touch(userID int64) {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.touched = append(f.touched, userID)
}

func (f *fakeWorkers) Ensure(_ context.Context, p worker.StartParams) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.ensured = append(f.ensured, p)

	return nil
}

func (f *fakeWorkers) Submit(
	ctx context.Context, _ int64, j *worker.Job, _ func(context.Context) error,
) (worker.JobResult, error) {
	f.mu.Lock()
	f.jobs = append(f.jobs, j)
	exec := f.exec
	submitErr := f.submitErr
	f.mu.Unlock()

	if submitErr != nil {
		return worker.JobResult{}, submitErr
	}

	if exec == nil {
		return worker.JobResult{}, worker.ErrNoWorker
	}

	// Honour cancellation so a test can exercise the deadline path without
	// sleeping: an exec that blocks returns ctx.Err() when its context expires.
	type outcome struct {
		res worker.JobResult
	}

	done := make(chan outcome, 1)

	go func() { done <- outcome{res: exec(j)} }()

	select {
	case out := <-done:
		return out.res, nil
	case <-ctx.Done():
		return worker.JobResult{}, ctx.Err()
	}
}

// Enqueue records the job and runs its scripted executor asynchronously,
// mirroring the real worker's non-blocking queue for async deletes (velo-e1m).
func (f *fakeWorkers) Enqueue(
	_ context.Context, _ int64, j *worker.Job, _ func(context.Context) error,
) error {
	f.mu.Lock()
	f.jobs = append(f.jobs, j)
	exec := f.exec
	submitErr := f.submitErr
	f.mu.Unlock()

	if submitErr != nil {
		return submitErr
	}

	if exec == nil {
		return worker.ErrNoWorker
	}

	go func() { exec(j) }()

	return nil
}

// SearchHits returns the scripted server answer for query.
func (f *fakeWorkers) SearchHits(_ int64, query string) ([]int64, bool) {
	f.mu.Lock()
	defer f.mu.Unlock()

	ids, ok := f.searchHits[query]

	return ids, ok
}

// touchedCount returns how many Touch calls were made.
func (f *fakeWorkers) touchedCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.touched)
}

// submittedJobs returns the jobs submitted so far.
func (f *fakeWorkers) submittedJobs() []*worker.Job {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]*worker.Job(nil), f.jobs...)
}

// ensuredCount returns how many Ensure calls were made.
func (f *fakeWorkers) ensuredCount() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return len(f.ensured)
}

// newAPITestServer builds a Deps with the auth/accounts/workers fakes and a real
// cache opened against paths. The caller seeds the cache via the returned
// *store.Cache before issuing requests.
func newAPITestServer(t *testing.T, accounts *fakeAccounts, workers *fakeWorkers) (http.Handler, *store.Cache) {
	t.Helper()
	return newAPITestServerWithRand(t, accounts, workers, strings.NewReader(strings.Repeat("\x03", 128)))
}

// newAPITestServerWithRand is newAPITestServer with an explicit random source,
// used by async actions that mint an action id before dispatching (velo-e1m).
func newAPITestServerWithRand(
	t *testing.T, accounts *fakeAccounts, workers *fakeWorkers, rnd io.Reader,
) (http.Handler, *store.Cache) {
	t.Helper()

	return newAPITestServerSeeded(t, accounts, workers, rnd, seedCache)
}

// newAPITestServerSeeded is newAPITestServerWithRand with the step that plants
// the cache file injected: seedCache plants the empty prepared schema, and a
// fixture plants a copy that already holds rows (seededAPITestServer).
func newAPITestServerSeeded(
	t *testing.T, accounts *fakeAccounts, workers *fakeWorkers, rnd io.Reader,
	plant func(*testing.T, store.Paths, store.UserHash),
) (http.Handler, *store.Cache) {
	t.Helper()

	user := store.User{
		ID:           42,
		Key:          store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		CreatedAt:    time.Unix(1_700_000_000, 0).UTC(),
		IMAPSecurity: "tls",
	}

	if accounts == nil {
		accounts = &fakeAccounts{user: user, settings: store.DefaultSettings()}
	}

	accounts.user = user

	if accounts.paths.DataDir() == "" {
		accounts.paths = store.NewPaths(t.TempDir())
	}

	plant(t, accounts.paths, user.Key.Hash())

	c, err := store.OpenCache(context.Background(), accounts.paths, user.Key.Hash(), nil, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	authFake := &fakeAuth{userID: user.ID}
	if workers == nil {
		workers = &fakeWorkers{}
	}

	h := newTestServer(Deps{
		Auth:     authFake,
		Accounts: accounts,
		Workers:  workers,
		Rand:     rnd,

		BodyDiskBytes: 512 << 20,
	})

	return h, c
}

// newAPITestServerWithAuth is newAPITestServer with a caller-supplied authenticator
// (the re-mint test needs one that returns a NewCookie).
func newAPITestServerWithAuth(
	t *testing.T, accounts *fakeAccounts, workers *fakeWorkers, authFake *fakeAuth,
) http.Handler {
	t.Helper()

	user := store.User{
		ID:           42,
		Key:          store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "[REDACTED_EMAIL]"},
		CreatedAt:    time.Unix(1_700_000_000, 0).UTC(),
		IMAPSecurity: "tls",
	}

	accounts.user = user

	if accounts.paths.DataDir() == "" {
		accounts.paths = store.NewPaths(t.TempDir())
	}

	seedCache(t, accounts.paths, user.Key.Hash())

	c, err := store.OpenCache(context.Background(), accounts.paths, user.Key.Hash(), nil, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		t.Fatalf("OpenCache: %v", err)
	}

	t.Cleanup(func() { _ = c.Close() })

	if workers == nil {
		workers = &fakeWorkers{}
	}

	return newTestServer(Deps{Auth: authFake, Accounts: accounts, Workers: workers})
}

// authedRequest runs a request with the valid session cookie and returns the
// recorder.
func authedRequest(
	t *testing.T, h http.Handler, method, target, body string, headers map[string]string,
) *httptest.ResponseRecorder {
	t.Helper()

	hdr := map[string]string{"Cookie": auth.CookieName + "=" + testSessionValue}
	for k, v := range headers {
		hdr[k] = v
	}

	var rdr *strings.Reader
	if body == "" {
		rdr = strings.NewReader("")
	} else {
		rdr = strings.NewReader(body)
	}

	return do(t, h, method, target, rdr, hdr)
}

// mutationHeaders is the CSRF header pair a state-changing request must carry.
func mutationHeaders() map[string]string {
	return map[string]string{"X-Velo": "1", "Origin": "https://velo.example.com"}
}

// seedCache plants the prepared-schema cache so OpenCache keeps it instead of
// rebuilding the schema per test (TESTING §7). A test that wants the
// "not-yet-synced" path skips this helper on purpose.
func seedCache(t *testing.T, paths store.Paths, h store.UserHash) {
	t.Helper()

	if err := store.SeedCache(context.Background(), paths, h); err != nil {
		t.Fatalf("SeedCache: %v", err)
	}
}

// seededFixture is one immutable seeded cache.db, built once per test process
// by its builder and copied into each test's own data directory. Seeding rows
// through IngestMessage is the dominant per-test cost under -race (the first
// ingest on a cache also opens a second SQLite connection and re-reads the
// schema), and many tests seed the same rows, so the rows are ingested once and
// each test gets its own file copy: no state is shared, only the bytes it
// starts from (TESTING §7, velo-e49).
type seededFixture[T any] struct {
	once  sync.Once
	dir   string
	value T
	err   error
}

// seededAPITestServer is newAPITestServer over a cache that already holds the
// fixture's rows. build runs once per process, against a scratch cache, with the
// first caller's t, and returns what the tests need to name the seeded rows
// (folder and message ids are deterministic); the value is shared read-only.
func seededAPITestServer[T any](
	t *testing.T, fx *seededFixture[T], accounts *fakeAccounts, workers *fakeWorkers,
	build func(*testing.T, *store.Cache) T,
) (http.Handler, *store.Cache, T) {
	t.Helper()

	fx.once.Do(func() { fx.dir, fx.value, fx.err = buildSeededFixture(t, build) })

	if fx.err != nil {
		t.Fatalf("build seeded fixture: %v", fx.err)
	}

	h, c := newAPITestServerSeeded(t, accounts, workers,
		strings.NewReader(strings.Repeat("\x03", 128)),
		func(t *testing.T, paths store.Paths, h store.UserHash) {
			t.Helper()

			// seedCache creates the user directory and an empty cache file; the
			// fixture's bytes then replace the file's content, keeping its mode.
			seedCache(t, paths, h)

			if err := copyFileContents(filepath.Join(fx.dir, "cache.db"), paths.CacheDB(h)); err != nil {
				t.Fatalf("plant seeded fixture: %v", err)
			}
		})

	return h, c, fx.value
}

// buildSeededFixture ingests build's rows into a scratch cache, closes it so
// SQLite checkpoints the WAL into cache.db, and returns the directory holding
// that single file.
func buildSeededFixture[T any](t *testing.T, build func(*testing.T, *store.Cache) T) (string, T, error) {
	t.Helper()

	var zero T

	dir, err := os.MkdirTemp("", "velo-api-fixture-")
	if err != nil {
		return "", zero, err
	}

	paths := store.NewPaths(dir)
	hash := store.UserKey{IMAPHost: "fixture.invalid", IMAPPort: 993, Username: "fixture"}.Hash()

	seedCache(t, paths, hash)

	c, err := store.OpenCache(context.Background(), paths, hash, nil, time.Unix(1_700_000_000, 0).UTC())
	if err != nil {
		return "", zero, err
	}

	value := build(t, c)

	if err := c.Close(); err != nil {
		return "", zero, err
	}

	if _, err := os.Stat(paths.CacheDB(hash) + "-wal"); err == nil {
		return "", zero, errors.New("fixture cache still has a WAL after Close")
	}

	return filepath.Dir(paths.CacheDB(hash)), value, nil
}

// copyFileContents overwrites dst's content with src's.
func copyFileContents(src, dst string) error {
	in, err := os.Open(src)
	if err != nil {
		return err
	}

	defer func() { _ = in.Close() }()

	out, err := os.OpenFile(dst, os.O_WRONLY|os.O_TRUNC, 0o600)
	if err != nil {
		return err
	}

	if _, err := io.Copy(out, in); err != nil {
		_ = out.Close()

		return err
	}

	return out.Close()
}
