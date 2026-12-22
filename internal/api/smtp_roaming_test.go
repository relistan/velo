package api

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"strings"
	"testing"
	"time"

	"velo/internal/auth"
	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/keystore"
	"velo/internal/signin"
	"velo/internal/store"
	"velo/internal/testsupport"
)

// The roaming of a separate SMTP login and password across browsers (SPEC §5.6,
// §14.2): PUT/DELETE /api/smtp_credentials write the per-user store as well as the
// session, a fresh sign-in reads it back, and GET /api/session reports smtpRoaming.
// The chain tests drive the real sign-in service, session manager, store and key
// store over the fake mail server, so a second browser's sign-in is the real one.

const (
	roamUsername = "ann@example.test"
	roamIMAPPass = "canary-password"
	roamSMTPUser = "relay-user"
	roamSMTPPass = "smtp-roaming-secret"
)

// roamingChain is a real sign-in service and API over a fake mail server.
type roamingChain struct {
	h       http.Handler
	svc     *signin.Service
	mail    *imapctest.FakeMailServer
	st      *store.Velo
	workers *fakeWorkers
}

func newRoamingChain(t *testing.T) *roamingChain {
	t.Helper()

	dataDir := t.TempDir()
	if err := store.SeedVelo(context.Background(), dataDir); err != nil {
		t.Fatalf("SeedVelo: %v", err)
	}

	st, err := store.Open(context.Background(), dataDir, nil)
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() {
		if err := st.Close(); err != nil {
			t.Errorf("store.Close: %v", err)
		}
	})

	clock := testsupport.NewClock(t)
	rnd := testsupport.Random(t)

	mgr := auth.NewManager(st, clock, rnd, auth.Config{SessionDays: 30, SessionIdleHours: 12, SecureCookie: true})

	mail := imapctest.NewFakeMailServer().
		SetCredentials(roamUsername, roamIMAPPass).
		SetCapabilities(imapctest.FullCapabilities()).
		SetStartTLS(true)

	mail.SeedFolder("INBOX")

	budget := 15 * time.Second
	keys := keystore.New(rnd, clock, keystore.Config{Timeout: budget})

	svc := signin.New(st, mgr, auth.NewLimiter(clock, auth.DefaultLimits()), mail, clock, signin.Config{
		IMAP:    signin.Endpoint{Host: "imap.example.test", Port: 993, Security: imapc.SecurityTLS},
		SMTP:    signin.Endpoint{Host: "smtp.example.test", Port: 587, Security: imapc.SecurityStartTLS},
		Timeout: budget,
	})
	svc.Keys = keys

	workers := &fakeWorkers{}
	h := newTestServer(Deps{
		Auth:     mgr,
		Accounts: st,
		Workers:  workers,
		Roaming:  keystore.NewRoaming(st, keys, mail.Opener(), rnd, nil),
	})

	return &roamingChain{h: h, svc: svc, mail: mail, st: st, workers: workers}
}

// signIn signs the account in as a new browser and returns its cookie value.
func (c *roamingChain) signIn(t *testing.T) string {
	t.Helper()

	res, err := c.svc.SignIn(context.Background(), signin.Request{
		Username: roamUsername, Password: roamIMAPPass, ClientIP: netip.MustParseAddr("10.0.0.1"),
	})
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	return res.Cookie.Value
}

// request runs an API request as the browser holding cookie.
func (c *roamingChain) request(t *testing.T, cookie, method, target, body string) *httptest.ResponseRecorder {
	t.Helper()

	headers := map[string]string{"Cookie": auth.CookieName + "=" + cookie}
	if method != http.MethodGet {
		for k, v := range mutationHeaders() {
			headers[k] = v
		}
	}

	return do(t, c.h, method, target, strings.NewReader(body), headers)
}

// session reads GET /api/session as the browser holding cookie.
func (c *roamingChain) session(t *testing.T, cookie string) currentSessionResponse {
	t.Helper()

	rec := c.request(t, cookie, http.MethodGet, "/api/session", "")
	if rec.Code != http.StatusOK {
		t.Fatalf("GET /api/session status = %d, body = %s", rec.Code, rec.Body.String())
	}

	var out currentSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if strings.Contains(rec.Body.String(), roamSMTPPass) {
		t.Errorf("GET /api/session leaks the password: %s", rec.Body.String())
	}

	return out
}

// put saves the separate credentials as the browser holding cookie.
func (c *roamingChain) put(t *testing.T, cookie, body string) {
	t.Helper()

	if rec := c.request(t, cookie, http.MethodPut, "/api/smtp_credentials", body); rec.Code != http.StatusNoContent {
		t.Fatalf("PUT status = %d, body = %s", rec.Code, rec.Body.String())
	}
}

// row reads the user's stored credentials.
func (c *roamingChain) row(t *testing.T) store.User {
	t.Helper()

	u, err := c.st.User(context.Background(), store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: roamUsername})
	if err != nil {
		t.Fatalf("User: %v", err)
	}

	return u
}

// TestSMTPCredentialsRoamToASecondBrowser proves a Settings save in one browser
// persists per user, and another browser's next sign-in, with no Advanced fields,
// gets the login and password: GET /api/session reports them and smtpRoaming.
func TestSMTPCredentialsRoamToASecondBrowser(t *testing.T) {
	t.Parallel()

	c := newRoamingChain(t)
	first := c.signIn(t)

	c.put(t, first, `{"username":"`+roamSMTPUser+`","password":"`+roamSMTPPass+`"}`)

	got := c.session(t, first)
	if !got.SMTPCredentialsSet || !got.SMTPPasswordSet || got.SMTPUsername != roamSMTPUser || !got.SMTPRoaming {
		t.Errorf("saving browser session = %+v, want the credentials with smtpRoaming true", got)
	}

	row := c.row(t)
	if row.SMTPUsername != roamSMTPUser || len(row.SMTPBlob) == 0 || row.SMTPKeyID == "" {
		t.Fatalf("per-user store = %q / %d-byte blob / %q, want the login, a blob and a key id",
			row.SMTPUsername, len(row.SMTPBlob), row.SMTPKeyID)
	}

	second := c.signIn(t)

	got = c.session(t, second)
	if !got.SMTPCredentialsSet || !got.SMTPPasswordSet || got.SMTPUsername != roamSMTPUser || !got.SMTPRoaming {
		t.Errorf("second browser session = %+v, want the same credentials, roaming", got)
	}

	// The second browser's worker is started with the stored password too.
	var started bool

	for _, p := range c.workers.ensured {
		if p.SMTPUsername == roamSMTPUser && p.SMTPPasswordSet {
			pw, err := p.SMTPPassword()
			started = err == nil && pw == roamSMTPPass
		}
	}

	if !started {
		t.Error("no worker was started with the stored password")
	}
}

// TestSMTPCredentialsKeepModeUpdatesStoredLogin proves a password-omitted PUT
// changes the stored login and leaves the stored password and key id alone.
func TestSMTPCredentialsKeepModeUpdatesStoredLogin(t *testing.T) {
	t.Parallel()

	c := newRoamingChain(t)
	first := c.signIn(t)

	c.put(t, first, `{"username":"`+roamSMTPUser+`","password":"`+roamSMTPPass+`"}`)

	before := c.row(t)

	c.put(t, first, `{"username":"renamed-user"}`)

	after := c.row(t)
	if after.SMTPUsername != "renamed-user" || string(after.SMTPBlob) != string(before.SMTPBlob) ||
		after.SMTPKeyID != before.SMTPKeyID {
		t.Errorf("after keep = %q, blob/key id changed = %v, want the login changed only",
			after.SMTPUsername, string(after.SMTPBlob) != string(before.SMTPBlob) || after.SMTPKeyID != before.SMTPKeyID)
	}

	got := c.session(t, c.signIn(t))
	if got.SMTPUsername != "renamed-user" || !got.SMTPPasswordSet {
		t.Errorf("next sign-in session = %+v, want the renamed login with the password", got)
	}
}

// TestSMTPCredentialsDeleteClearsStoredData proves DELETE clears the per-user
// login, blob and key id, leaves the key message in the mailbox, and a later
// sign-in gets nothing.
func TestSMTPCredentialsDeleteClearsStoredData(t *testing.T) {
	t.Parallel()

	c := newRoamingChain(t)
	first := c.signIn(t)

	c.put(t, first, `{"username":"`+roamSMTPUser+`","password":"`+roamSMTPPass+`"}`)

	if rec := c.request(t, first, http.MethodDelete, "/api/smtp_credentials", ""); rec.Code != http.StatusNoContent {
		t.Fatalf("DELETE status = %d, body = %s", rec.Code, rec.Body.String())
	}

	row := c.row(t)
	if row.SMTPUsername != "" || row.SMTPBlob != nil || row.SMTPKeyID != "" {
		t.Errorf("per-user store after DELETE = %q/%v/%q, want empty", row.SMTPUsername, row.SMTPBlob, row.SMTPKeyID)
	}

	got := c.session(t, c.signIn(t))
	if got.SMTPCredentialsSet || got.SMTPPasswordSet || got.SMTPRoaming {
		t.Errorf("session after DELETE = %+v, want no credentials", got)
	}

	sess, err := c.mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	data, err := sess.Select(context.Background(), "Velo", nil)
	if err != nil || data.NumMessages != 1 {
		t.Errorf("Velo folder after DELETE = (%d messages, %v), want the key message left in place", data.NumMessages, err)
	}
}

// TestSMTPRoamingFalseWhenKeyStoreFails proves a key store that refuses (a
// read-only account) does not fail the save: the session still carries the
// credentials, smtpRoaming is false, the per-user store holds nothing stale, and a
// second browser gets neither the login nor the password.
func TestSMTPRoamingFalseWhenKeyStoreFails(t *testing.T) {
	t.Parallel()

	c := newRoamingChain(t)
	first := c.signIn(t)

	// An earlier roaming save that this one supersedes.
	c.put(t, first, `{"username":"old-user","password":"old-password"}`)

	c.mail.RefuseCommand("APPEND", true)
	c.mail.DeleteFolder("Velo")

	c.put(t, first, `{"username":"`+roamSMTPUser+`","password":"`+roamSMTPPass+`"}`)

	got := c.session(t, first)
	if !got.SMTPCredentialsSet || !got.SMTPPasswordSet || got.SMTPUsername != roamSMTPUser {
		t.Errorf("saving session = %+v, want the credentials applied to this session", got)
	}

	if got.SMTPRoaming {
		t.Error("smtpRoaming = true although the key store refused")
	}

	row := c.row(t)
	if row.SMTPUsername != "" || row.SMTPBlob != nil {
		t.Errorf("per-user store = %q/%v, want the superseded credentials cleared", row.SMTPUsername, row.SMTPBlob)
	}

	other := c.session(t, c.signIn(t))
	if other.SMTPCredentialsSet || other.SMTPRoaming {
		t.Errorf("second browser session = %+v, want no credentials", other)
	}
}

// TestSMTPLoginOnlySaveRoamsWithoutTheMailbox proves a login with no password
// roams without touching the mailbox, so a read-only account still roams a login.
func TestSMTPLoginOnlySaveRoamsWithoutTheMailbox(t *testing.T) {
	t.Parallel()

	c := newRoamingChain(t)
	first := c.signIn(t)

	c.mail.ResetCommands()
	c.put(t, first, `{"username":"`+roamSMTPUser+`","password":""}`)

	for _, cmd := range c.mail.Commands() {
		if strings.HasPrefix(cmd, "DIAL") || strings.HasPrefix(cmd, "LIST") {
			t.Fatalf("a login-only save touched the mailbox: %v", c.mail.Commands())
		}
	}

	got := c.session(t, first)
	if got.SMTPUsername != roamSMTPUser || got.SMTPPasswordSet || !got.SMTPRoaming {
		t.Errorf("session = %+v, want the login only, roaming", got)
	}

	if other := c.session(t, c.signIn(t)); other.SMTPUsername != roamSMTPUser || other.SMTPPasswordSet {
		t.Errorf("second browser session = %+v, want the stored login and no password", other)
	}
}

// fakeRoaming records the calls the credentials handlers make.
type fakeRoaming struct {
	saves     int
	usernames []string
	clears    int
}

func (f *fakeRoaming) Save(context.Context, store.User, string, string, *string) error {
	f.saves++

	return nil
}

func (f *fakeRoaming) SaveUsername(_ context.Context, _ int64, username string) error {
	f.usernames = append(f.usernames, username)

	return nil
}

func (f *fakeRoaming) Clear(context.Context, int64) error {
	f.clears++

	return nil
}

// TestKeepModeLeavesSessionOnlyPasswordSessionOnly proves a login-only edit on a
// session whose password never reached the per-user store (credentials from before
// roaming) is not persisted alone, which would send other browsers out with that
// login and the IMAP password.
func TestKeepModeLeavesSessionOnlyPasswordSessionOnly(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		blob      []byte
		wantSaved bool
	}{
		"password in the per-user store": {blob: []byte("sealed"), wantSaved: true},
		"password only on the session":   {blob: nil, wantSaved: false},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			roaming := &fakeRoaming{}
			h, _, authFake := sendServerWithRoaming(t, roaming, c.blob)
			authFake.lastSMTPPassword = "saved-secret"
			authFake.smtpSet = true

			rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials", `{"username":"relay-user"}`, mutationHeaders())
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			if saved := len(roaming.usernames) == 1; saved != c.wantSaved {
				t.Errorf("per-user login saved = %v, want %v", saved, c.wantSaved)
			}

			if roaming.saves != 0 {
				t.Errorf("keep mode called Save %d times, want 0", roaming.saves)
			}
		})
	}
}

// TestSessionSMTPRoamingFlag proves smtpRoaming is derived from the two rows: it
// needs credentials on the session, a matching stored login and a stored password
// exactly when the session holds one, and a roaming collaborator.
func TestSessionSMTPRoamingFlag(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name     string
		roaming  bool
		set      bool
		login    string
		password bool
		rowLogin string
		rowBlob  []byte
		want     bool
	}{
		{name: "nothing to roam", roaming: true},
		{name: "login and password stored", roaming: true, set: true, login: "u", password: true, rowLogin: "u", rowBlob: []byte("b"), want: true},
		{name: "login only stored", roaming: true, set: true, login: "u", rowLogin: "u", want: true},
		{name: "session only", roaming: true, set: true, login: "u", password: true},
		{name: "other login stored", roaming: true, set: true, login: "u", password: true, rowLogin: "x", rowBlob: []byte("b")},
		{name: "password not stored", roaming: true, set: true, login: "u", password: true, rowLogin: "u"},
		{name: "password stored but not opened", roaming: true, set: true, login: "u", rowLogin: "u", rowBlob: []byte("b")},
		{name: "roaming disabled", set: true, login: "u", rowLogin: "u", want: false},
	}

	for _, tt := range cases {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			var roaming SMTPRoaming
			if tt.roaming {
				roaming = &fakeRoaming{}
			}

			h, _, authFake := sendServerWithRoamingRow(t, roaming, tt.rowLogin, tt.rowBlob)
			authFake.smtpSet = tt.set
			authFake.smtpUsername = tt.login

			if tt.password {
				authFake.lastSMTPPassword = "saved-secret"
			}

			rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil)

			var out currentSessionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if out.SMTPRoaming != tt.want {
				t.Errorf("smtpRoaming = %v, want %v (body %s)", out.SMTPRoaming, tt.want, rec.Body.String())
			}
		})
	}
}

// sendServerWithRoaming is sendServer with a roaming collaborator and a stored
// password blob on the user row.
func sendServerWithRoaming(t *testing.T, roaming SMTPRoaming, blob []byte) (http.Handler, *fakeWorkers, *fakeAuth) {
	t.Helper()

	return sendServerWithRoamingRow(t, roaming, "", blob)
}

// sendServerWithRoamingRow is sendServerWithRoaming with a stored login too.
func sendServerWithRoamingRow(
	t *testing.T, roaming SMTPRoaming, login string, blob []byte,
) (http.Handler, *fakeWorkers, *fakeAuth) {
	t.Helper()

	accounts := &fakeAccounts{
		user: store.User{
			ID:           42,
			Key:          store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: addrForDraftTest("ann")},
			IMAPSecurity: "tls",
			SMTPUsername: login,
			SMTPBlob:     blob,
		},
		settings: store.DefaultSettings(),
		paths:    store.NewPaths(t.TempDir()),
	}
	authFake := &fakeAuth{userID: 42}
	workers := &fakeWorkers{}

	return newTestServer(Deps{Auth: authFake, Accounts: accounts, Workers: workers, Roaming: roaming}), workers, authFake
}
