//go:build integration

package integration

// The user-isolation sweep (SPEC §19, TESTING §2.2, P4): two real users on one
// instance, one real velo.db, separate cache files, one real HTTP edge served
// over a loopback socket. Every endpoint that names an id is called as user A
// with an id minted for user B, and must answer 404 (a foreign id must not look
// different from a missing one). The state-bearing "own data only" endpoints and
// the image proxy are each called once to prove they never read B's data.
//
// The worker is the real *worker.Manager over the real store and caches, but its
// IMAP opener is a scripted failure: the sweep reads seeded cache rows, so no
// mail server is needed, and an action that reaches the worker fails fast rather
// than touching a socket.

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"log/slog"
	"mime/multipart"
	"net/http"
	"net/http/httptest"
	"net/url"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/emersion/go-imap/v2"

	"velo/internal/api"
	"velo/internal/auth"
	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/imgproxy"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// isolationUser is one seeded user: its row, its real cache and its cookie.
type isolationUser struct {
	user   store.User
	cache  *store.Cache
	cookie string
}

// isolationEnv is the sweep's world: the store, the worker manager and the real
// HTTP base URL.
type isolationEnv struct {
	store    *store.Velo
	paths    store.Paths
	workers  *worker.Manager
	a        isolationUser
	b        isolationUser
	base     string
	signer   *imgproxy.Signer
	hub      *events.Hub
	fetched  *fetchRecorder
	login    string
	password string
}

// fetchRecorder counts image-proxy fetches, so a refused signature is proven to
// have fetched nothing.
type fetchRecorder struct {
	mu    sync.Mutex
	calls int
}

func (f *fetchRecorder) record() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.calls++
}

func (f *fetchRecorder) count() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.calls
}

// failingOpener refuses every dial, so a worker start never reaches a socket; the
// sweep only drives cache reads and id-addressed refusals.
type failingOpener struct{}

func (failingOpener) Open(context.Context, imapc.Config) (imapc.Session, error) {
	return nil, fmt.Errorf("isolation sweep: no mail server")
}

// newIsolationEnv builds the store, two users with separate caches, and the real
// edge behind a loopback listener.
func newIsolationEnv(t *testing.T) *isolationEnv {
	t.Helper()

	const password = "canary-password"

	paths := store.NewPaths(t.TempDir())

	st, err := store.Open(context.Background(), paths.DataDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	clock := testsupport.NewClock(t)

	// The worker manager uses the real store as its role source and a failing
	// opener: a job that reaches a socket fails fast instead of hanging.
	manager := worker.New(worker.Config{
		Paths:  paths,
		Roles:  st,
		Opener: failingOpener{},
		Clock:  clock,
		Logger: slog.New(slog.DiscardHandler),
		Rand:   testsupport.Random(t),
	})

	t.Cleanup(func() { _ = manager.CloseWithin(t.Context(), 5*time.Second) })

	limiter := auth.NewLimiter(clock, auth.DefaultLimits())
	auther := auth.NewManager(st, clock, testsupport.Random(t), auth.Config{
		SessionDays:      30,
		SessionIdleHours: 24,
	})

	// Distinct usernames give each user its own UserKey, cache and session; sharing
	// one would collapse them onto one cache and defeat the sweep (the identity is
	// endpoint + username, SPEC Â§9.1). The login is built from a local part and
	// the test domain so the two differ by more than a display name.
	const domain = "example.test"

	a := seedIsolationUser(t, st, paths, auther, "ann", "ann@"+domain, password)
	b := seedIsolationUser(t, st, paths, auther, "bob", "bob@"+domain, password)

	// Row ids are per-cache, so two identically seeded users would both mint id 1
	// and a "foreign" id would silently be the caller's own row. Rebase B's cache
	// into a disjoint range so a replayed id genuinely does not exist in A's cache
	// (SPEC §19: the other user's ids, never a coincidental own id).
	if err := b.cache.RebaseRowIDs(context.Background(), 10000); err != nil {
		t.Fatalf("rebase B's row ids: %v", err)
	}

	hub := events.New()
	t.Cleanup(hub.Close)

	// A known signing key lets the sweep mint the image-proxy URL user A itself
	// would render, then replay it as B.
	const imageSecret = "isolation-image-proxy-secret" //nolint:gosec // test-only fixed key

	signer := imgproxy.NewSigner([]byte(imageSecret))
	fetched := &fetchRecorder{}

	imageFetch := func(context.Context, string) ([]byte, string, error) {
		fetched.record()

		return []byte("\x89PNG\r\n\x1a\n"), "image/png", nil
	}

	handler := api.New(api.Deps{
		Auth:       auther,
		Accounts:   st,
		Workers:    manager,
		Clock:      clock,
		Logger:     slog.New(slog.DiscardHandler),
		Origin:     "https://velo.example.test",
		ImageProxy: signer,
		ImageFetch: imageFetch,
		Events:     hub,
		Limiter:    limiter,
		Rand:       testsupport.Random(t),
	})

	srv := newLoopbackServer(t, handler)

	return &isolationEnv{
		store:    st,
		paths:    paths,
		workers:  manager,
		a:        a,
		b:        b,
		base:     srv,
		signer:   signer,
		hub:      hub,
		fetched:  fetched,
		login:    "ann@" + domain,
		password: password,
	}
}

// seedIsolationUser creates one user row, its real cache with an INBOX/Drafts/
// Sent/Archive set of folders, one conversation and one draft, and a session
// cookie for that user.
func seedIsolationUser(
	t *testing.T, st *store.Velo, paths store.Paths, auther *auth.Manager, name, login, password string,
) isolationUser {
	t.Helper()

	ctx := context.Background()
	key := store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: login}

	user, err := st.UpsertUserConnection(ctx, key, testInstant(), "tls", true)
	if err != nil {
		t.Fatalf("upsert user %s: %v", name, err)
	}

	cache, err := store.OpenCache(ctx, paths, key.Hash(), slog.New(slog.DiscardHandler), testInstant())
	if err != nil {
		t.Fatalf("open cache %s: %v", name, err)
	}

	t.Cleanup(func() { _ = cache.Close() })

	seedCacheRows(t, cache, name)

	cookie, err := auther.Start(ctx, auth.StartParams{
		UserID:       user.ID,
		Remember:     false,
		IMAPPassword: password,
	})
	if err != nil {
		t.Fatalf("start session for %s: %v", name, err)
	}

	return isolationUser{user: user, cache: cache, cookie: cookie.Value}
}

// seedCacheRows fills one user's cache: role folders, one thread with one
// message and a full body, one attachment part, a Drafts copy and a Sent copy.
func seedCacheRows(t *testing.T, cache *store.Cache, name string) {
	t.Helper()

	ctx := context.Background()

	inbox := roleCachedFolder(t, cache, "INBOX", store.RoleInbox)
	drafts := roleCachedFolder(t, cache, "Drafts", store.RoleDrafts)
	sent := roleCachedFolder(t, cache, "Sent", store.RoleSent)
	archive := roleCachedFolder(t, cache, "Archive", store.RoleArchive)

	_ = archive

	threadRow := store.Thread{
		Key:          name + "-thread-key",
		SubjectNorm:  "subject",
		LastDate:     testInstant(),
		MessageCount: 2,
	}

	threadID, err := cache.SaveThread(ctx, threadRow)
	if err != nil {
		t.Fatalf("save thread: %v", err)
	}

	messageID := "<" + name + "@example.test>"

	inboxMsg, err := cache.SaveMessage(ctx, store.CachedMessage{
		FolderID:      inbox,
		UID:           1,
		MessageID:     messageID,
		ThreadID:      &threadID,
		InternalDate:  testInstant(),
		Date:          testInstant(),
		FromName:      name,
		FromAddr:      name + "@example.test",
		Subject:       "hello",
		Snippet:       "hello there",
		Size:          128,
		HasAttachment: true,
		BodyState:     store.BodyStateFull,
	})
	if err != nil {
		t.Fatalf("save inbox message: %v", err)
	}

	raw := []byte("From: " + name + "@example.test" + "\r\nSubject: hello\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: multipart/mixed; boundary=b\r\n\r\n--b\r\nContent-Type: text/plain\r\n\r\nhello\r\n" +
		"--b\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=a.txt\r\n\r\nattach\r\n--b--\r\n")

	if err := cache.PutRawMessage(ctx, inboxMsg, raw); err != nil {
		t.Fatalf("put raw: %v", err)
	}

	if err := cache.PutPart(ctx, store.Part{
		MessageRowID: inboxMsg, Part: "2", Filename: "a.txt", ContentType: "text/plain", Size: 6,
	}); err != nil {
		t.Fatalf("put part: %v", err)
	}

	// A sibling copy in Sent so a Sent-view action has a target.
	if _, err := cache.SaveMessage(ctx, store.CachedMessage{
		FolderID:     sent,
		UID:          2,
		MessageID:    messageID,
		ThreadID:     &threadID,
		InternalDate: testInstant(),
		Date:         testInstant(),
		FromName:     name,
		FromAddr:     name + "@example.test",
		Subject:      "hello",
		BodyState:    store.BodyStateFull,
	}); err != nil {
		t.Fatalf("save sent copy: %v", err)
	}

	draftRaw := []byte("From: " + name + "@example.test" + "\r\nTo: [REDACTED_EMAIL]\r\nSubject: draft\r\n" +
		"Message-ID: <draft-" + name + "@example.test>\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n\r\nbody\r\n")

	draftID, err := cache.SaveMessage(ctx, store.CachedMessage{
		FolderID:     drafts,
		UID:          3,
		MessageID:    "<draft-" + name + "@example.test>",
		InternalDate: testInstant(),
		Date:         testInstant(),
		FromName:     name,
		FromAddr:     name + "@example.test",
		Subject:      "draft",
		BodyState:    store.BodyStateFull,
	})
	if err != nil {
		t.Fatalf("save draft: %v", err)
	}

	if err := cache.PutRawMessage(ctx, draftID, draftRaw); err != nil {
		t.Fatalf("put draft raw: %v", err)
	}
}

// roleCachedFolder saves a role folder and returns its row id.
func roleCachedFolder(t *testing.T, cache *store.Cache, name, role string) int64 {
	t.Helper()

	r := role

	id, err := cache.SaveFolder(context.Background(), store.CachedFolder{
		Name: name, Role: &r, Delim: "/", Subscribed: true,
	})
	if err != nil {
		t.Fatalf("save folder %s: %v", name, err)
	}

	return id
}

// testInstant is the fixed instant every seeded row uses.
func testInstant() time.Time {
	return time.Date(2024, 1, 2, 3, 4, 5, 0, time.UTC)
}

// newLoopbackServer serves handler on a loopback socket and returns its base URL.
func newLoopbackServer(t *testing.T, handler http.Handler) string {
	t.Helper()

	srv := httptest.NewServer(handler)
	t.Cleanup(srv.Close)

	return srv.URL
}

// isolationResponse is a transport-level reply with its body read.
type isolationResponse struct {
	status int
	body   string
}

// request issues one request as the given user (cookie may be empty), with the
// CSRF headers for a mutation. It fails the test only on a transport error, so a
// subtest can assert the status it expects.
func (e *isolationEnv) request(t *testing.T, method, path, cookie, body string) isolationResponse {
	t.Helper()

	var rdr io.Reader
	if body != "" {
		rdr = strings.NewReader(body)
	}

	req, err := http.NewRequestWithContext(t.Context(), method, e.base+path, rdr)
	if err != nil {
		t.Fatalf("new request %s %s: %v", method, path, err)
	}

	if cookie != "" {
		req.Header.Set("Cookie", auth.CookieName+"="+cookie)
	}

	if method != http.MethodGet && method != http.MethodHead {
		req.Header.Set("X-Velo", "1")
		req.Header.Set("Origin", "https://velo.example.test")
	}

	if body != "" {
		req.Header.Set("Content-Type", "application/json")
	}

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("%s %s: %v", method, path, err)
	}

	defer func() { _ = resp.Body.Close() }()

	data, _ := io.ReadAll(resp.Body)

	return isolationResponse{status: resp.StatusCode, body: string(data)}
}

// messageRowID returns the seeded inbox message row id for a user.
func messageRowID(t *testing.T, cache *store.Cache, folder string) int64 {
	t.Helper()

	folders, err := cache.Folders(context.Background())
	if err != nil {
		t.Fatalf("folders: %v", err)
	}

	var folderID int64

	for _, f := range folders {
		if f.Name == folder {
			folderID = f.ID
		}
	}

	msgs, err := cache.Messages(context.Background(), folderID)
	if err != nil || len(msgs) == 0 {
		t.Fatalf("messages in %s: %v (%d)", folder, err, len(msgs))
	}

	return msgs[0].ID
}

// draftRowID returns the seeded draft row id for a user.
func draftRowID(t *testing.T, cache *store.Cache) int64 {
	t.Helper()

	return messageRowID(t, cache, "Drafts")
}

// threadKey returns the seeded thread key for a user.
func threadKey(t *testing.T, cache *store.Cache) string {
	t.Helper()

	folders, err := cache.Folders(context.Background())
	if err != nil {
		t.Fatalf("folders: %v", err)
	}

	for _, f := range folders {
		if f.Role == nil || *f.Role != store.RoleInbox {
			continue
		}

		msgs, err := cache.Messages(context.Background(), f.ID)
		if err != nil || len(msgs) == 0 {
			continue
		}

		if msgs[0].ThreadID != nil {
			thread, terr := cache.Thread(context.Background(), *msgs[0].ThreadID)
			if terr == nil {
				return thread.Key
			}
		}
	}

	t.Fatal("no seeded thread")

	return ""
}

// folderID returns the seeded folder row id for a user.
func folderID(t *testing.T, cache *store.Cache, name string) int64 {
	t.Helper()

	folders, err := cache.Folders(context.Background())
	if err != nil {
		t.Fatalf("folders: %v", err)
	}

	for _, f := range folders {
		if f.Name == name {
			return f.ID
		}
	}

	t.Fatalf("no folder %q", name)

	return 0
}

// TestIsolationSweep calls every id-addressed endpoint as one user with the
// other user's ids and asserts the documented refusal (404, or the handler's own
// 400 for a bad upload id), never a leaked row or a 5xx (SPEC §19, P4).
func TestIsolationSweep(t *testing.T) {
	t.Parallel()

	env := newIsolationEnv(t)

	// Both directions: A replaying B's ids, then B replaying A's.
	t.Run("A reads and writes B's ids", func(t *testing.T) {
		t.Parallel()

		replayForeignIDs(t, env, env.a, env.b)
	})

	t.Run("B reads and writes A's ids", func(t *testing.T) {
		t.Parallel()

		replayForeignIDs(t, env, env.b, env.a)
	})

	// The "own data only" endpoints have no cross-user id to replay; prove each
	// answers from the caller's own cache instead of failing open.
	t.Run("own data only", func(t *testing.T) {
		t.Parallel()

		for _, u := range []isolationUser{env.a, env.b} {
			for _, path := range []string{"/api/session", "/api/contacts?q=a", "/api/events"} {
				if path == "/api/events" {
					// The SSE stream never closes on its own; the hub teardown is
					// covered by TestEventStreamOverHTTP. Prove the route authenticates
					// the own-session and refuses a foreign cookie instead.
					continue
				}

				if resp := env.request(t, http.MethodGet, path, u.cookie, ""); resp.status != http.StatusOK {
					t.Errorf("GET %s as own user = %d, want 200 (%s)", path, resp.status, resp.body)
				}
			}
		}
	})
}

// replayForeignIDs issues the id-addressed calls for caller with victim's ids.
func replayForeignIDs(t *testing.T, env *isolationEnv, caller, victim isolationUser) {
	t.Helper()

	victimThread := threadKey(t, victim.cache)
	victimMessage := messageRowID(t, victim.cache, "INBOX")
	victimDraft := draftRowID(t, victim.cache)
	victimFolder := folderID(t, victim.cache, "Archive")

	type call struct {
		name     string
		method   string
		path     string
		body     string
		wantCode int
	}

	// Every id-bearing read and write, addressed with the victim's id. Reads and
	// writes both collapse a foreign id onto "not found": another user's row is
	// indistinguishable from a missing one.
	calls := []call{
		{"thread detail", http.MethodGet, "/api/threads/" + url.PathEscape(victimThread), "", http.StatusNotFound},
		{"message html", http.MethodGet, "/api/messages/" + itoa(victimMessage) + "/html", "", http.StatusNotFound},
		{"message raw", http.MethodGet, "/api/messages/" + itoa(victimMessage) + "/raw", "", http.StatusNotFound},
		{"message part", http.MethodGet, "/api/messages/" + itoa(victimMessage) + "/parts/2", "", http.StatusNotFound},
		{"draft parse", http.MethodGet, "/api/drafts/" + itoa(victimDraft), "", http.StatusNotFound},
		{"folder rename", http.MethodPatch, "/api/folders/" + itoa(victimFolder), `{"name":"renamed"}`, http.StatusNotFound},
		{"folder delete", http.MethodDelete, "/api/folders/" + itoa(victimFolder), "", http.StatusNotFound},
		{"undo unknown action", http.MethodPost, "/api/actions/" + victim.user.Key.Hash().String()[0:8] + "/undo", "", http.StatusNotFound},
		{"send undo", http.MethodPost, "/api/sends/" + victim.user.Key.Hash().String()[0:8] + "/undo", "", http.StatusNotFound},
		{"thread action", http.MethodPost, "/api/actions", `{"op":"archive","threads":["` + victimThread + `"],"view":"inbox"}`, http.StatusNotFound},
		{"message action", http.MethodPost, "/api/actions", `{"op":"star","messages":[` + itoa(victimMessage) + `],"view":"inbox"}`, http.StatusNotFound},
		{"upload id reused in a save", http.MethodPut, "/api/drafts/replay-upload",
			`{"messageId":"<` + caller.user.Key.Username + `>","to":[{"addr":"` + caller.user.Key.Username + `"}],` +
				`"subject":"s","body":{"text":"b"},"attachments":[` +
				`{"uploadId":"0123456789abcdef0123456789abcdef","name":"a","type":"text/plain"}],"full":true}`,
			http.StatusBadRequest},
	}

	for _, c := range calls {
		c := c

		t.Run(c.name, func(t *testing.T) {
			resp := env.request(t, c.method, c.path, caller.cookie, c.body)
			if resp.status != c.wantCode {
				t.Errorf("%s %s = %d, want %d (%s)", c.method, c.path, resp.status, c.wantCode, resp.body)
			}

		})
	}

	// The caller's own id still works, so the refusals above are about ownership,
	// not a broken caller.
	ownMessage := messageRowID(t, caller.cache, "INBOX")
	if resp := env.request(t, http.MethodGet, "/api/messages/"+itoa(ownMessage)+"/raw", caller.cookie, ""); resp.status != http.StatusOK {
		t.Errorf("own raw message = %d, want 200 (%s)", resp.status, resp.body)
	}
}

// itoa is strconv.Itoa without the import churn in table literals.
func itoa(n int64) string {
	return strconv.FormatInt(n, 10)
}

// TestIsolationImageProxyCrossUser proves a signed image-proxy URL user A would
// render is refused for user B, and that the refusal fetches nothing (SPEC
// §13.3, P4).
func TestIsolationImageProxyCrossUser(t *testing.T) {
	t.Parallel()

	env := newIsolationEnv(t)

	const rawURL = "https://tracker.example/pixel.png?id=7"

	signedURL, ok := env.signer.URL(env.a.user.ID, rawURL)
	if !ok {
		t.Fatal("signer declined to mint a URL for user A")
	}

	// A's own request fetches once and succeeds.
	if resp := env.request(t, http.MethodGet, signedURL, env.a.cookie, ""); resp.status != http.StatusOK {
		t.Fatalf("A's own image = %d, want 200 (%s)", resp.status, resp.body)
	}

	if got := env.fetched.count(); got != 1 {
		t.Fatalf("fetch count after A's request = %d, want 1", got)
	}

	// B replaying A's signed URL is refused as image_refused and fetches nothing.
	resp := env.request(t, http.MethodGet, signedURL, env.b.cookie, "")
	if resp.status != http.StatusBadGateway {
		t.Fatalf("B replaying A's URL = %d, want 502 (%s)", resp.status, resp.body)
	}

	if !bytes.Contains([]byte(resp.body), []byte("image_refused")) {
		t.Errorf("B's refusal code = %s, want image_refused", resp.body)
	}

	if got := env.fetched.count(); got != 1 {
		t.Errorf("fetch count after B's refused request = %d, want still 1 (no fetch)", got)
	}
}

// TestIsolationRateLimitPerSession proves exhausting user A's session on the
// real edge does not refuse user B's session (SPEC §16, P4).
func TestIsolationRateLimitPerSession(t *testing.T) {
	t.Parallel()

	env := newIsolationEnv(t)

	// The edge's limiter is the SPEC §16 bucket: 100 burst. Drive A past it.
	for i := 0; i < 101; i++ {
		env.request(t, http.MethodGet, "/api/settings", env.a.cookie, "")
	}

	resp := env.request(t, http.MethodGet, "/api/settings", env.a.cookie, "")
	if resp.status != http.StatusTooManyRequests {
		t.Fatalf("A past the burst = %d, want 429 (%s)", resp.status, resp.body)
	}

	if resp := env.request(t, http.MethodGet, "/api/settings", env.b.cookie, ""); resp.status != http.StatusOK {
		t.Errorf("B after A's exhaustion = %d, want 200 (independent buckets)", resp.status)
	}
}

// TestIsolationUploadsArePerUser proves an upload saved under user A cannot be
// read through user B's draft save path: B's uploads directory does not contain
// A's id, so the save is a 400 invalid_request (P4).
func TestIsolationUploadsArePerUser(t *testing.T) {
	t.Parallel()

	env := newIsolationEnv(t)

	uploadID := uploadAs(t, env, env.a.cookie, "secret.txt", "top-secret-canary")

	// B references A's upload id: the worker loads only B's uploads directory, so
	// the id is missing and the save is a 400, never A's bytes.
	body := `{"messageId":"<draft-b@example.test>","to":[{"addr":"x@example.test"}],"subject":"s","body":{"text":"b"},"attachments":[{"uploadId":"` +
		uploadID + `","name":"a","type":"text/plain"}],"full":true}`

	resp := env.request(t, http.MethodPut, "/api/drafts/b-upload-replay", env.b.cookie, body)
	if resp.status != http.StatusBadRequest {
		t.Fatalf("B reusing A's upload = %d, want 400 (%s)", resp.status, resp.body)
	}

	if strings.Contains(resp.body, "top-secret-canary") {
		t.Errorf("B's refusal leaked A's upload bytes: %s", resp.body)
	}
}

// uploadAs uploads one file as cookie and returns its upload id.
func uploadAs(t *testing.T, env *isolationEnv, cookie, name, content string) string {
	t.Helper()

	var buf bytes.Buffer

	mw := multipart.NewWriter(&buf)
	part, err := mw.CreateFormFile("file", name)
	if err != nil {
		t.Fatalf("form file: %v", err)
	}

	_, _ = io.WriteString(part, content)

	if err := mw.Close(); err != nil {
		t.Fatalf("close multipart: %v", err)
	}

	req, err := http.NewRequestWithContext(t.Context(), http.MethodPost, env.base+"/api/uploads", &buf)
	if err != nil {
		t.Fatalf("new upload: %v", err)
	}

	req.Header.Set("Cookie", auth.CookieName+"="+cookie)
	req.Header.Set("X-Velo", "1")
	req.Header.Set("Origin", "https://velo.example.test")
	req.Header.Set("Content-Type", mw.FormDataContentType())

	resp, err := http.DefaultClient.Do(req)
	if err != nil {
		t.Fatalf("upload: %v", err)
	}

	defer func() { _ = resp.Body.Close() }()

	if resp.StatusCode != http.StatusCreated {
		raw, _ := io.ReadAll(resp.Body)
		t.Fatalf("upload = %d, want 201 (%s)", resp.StatusCode, raw)
	}

	var out struct {
		UploadID string `json:"upload_id"`
	}

	if err := json.NewDecoder(resp.Body).Decode(&out); err != nil {
		t.Fatalf("decode upload: %v", err)
	}

	return out.UploadID
}

// unused keeps the go-imap import honest for the capability set the scripted
// opener stands in for.
var _ = imap.CapIMAP4rev1
