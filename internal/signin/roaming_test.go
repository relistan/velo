package signin

import (
	"context"
	"log/slog"
	"strings"
	"testing"

	"velo/internal/auth"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/vault"
)

// The roaming SMTP credentials a sign-in carries to its session (SPEC §5.6): the
// per-user store supplies what the request does not, and a key store that fails
// never fails the sign-in.

const (
	roamingUser     = "relay-user"
	roamingPassword = "smtp-roaming-secret"
)

// firstSignIn signs the fake account in once so the user row exists, and returns
// the stored user.
func firstSignIn(t *testing.T, h *harness) store.User {
	t.Helper()

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("first SignIn: %v", err)
	}

	h.events = nil

	return res.User
}

// saveRoaming does what a Settings save does: it makes the vault key in the
// user's mailbox, seals password under it and stores the user's login and blob.
func saveRoaming(t *testing.T, h *harness, user store.User, username, password string) vault.Key {
	t.Helper()

	sess, err := h.mail.Open(context.Background(), h.mail.Endpoint())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() { _ = sess.Close() })

	if err := sess.Login(context.Background(), "[REDACTED_EMAIL]", "canary-password"); err != nil {
		t.Fatalf("Login: %v", err)
	}

	key, err := h.keys.Ensure(context.Background(), sess)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	sealRoaming(t, h, user, username, password, key)

	return key
}

// sealRoaming stores username and password sealed under key for user.
func sealRoaming(t *testing.T, h *harness, user store.User, username, password string, key vault.Key) {
	t.Helper()

	var blob []byte

	if password != "" {
		var err error

		blob, err = vault.SealWithKey(key, []byte(password), vault.PurposeUserSMTP, user.ID, testsupport.Random(t))
		if err != nil {
			t.Fatalf("SealWithKey: %v", err)
		}
	}

	if err := h.store.SetUserSMTPCredentials(context.Background(), user.ID, username, blob, key.ID()); err != nil {
		t.Fatalf("SetUserSMTPCredentials: %v", err)
	}
}

// session authenticates res's cookie and returns the session's SMTP view.
func session(t *testing.T, h *harness, res Result) auth.Authenticated {
	t.Helper()

	authed, err := h.mgr.Authenticate(context.Background(), res.Cookie.Value)
	if err != nil {
		t.Fatalf("Authenticate: %v", err)
	}

	return authed
}

// smtpPassword reads the session's separate SMTP password through its hook.
func smtpPassword(t *testing.T, authed auth.Authenticated) string {
	t.Helper()

	pw, err := authed.SMTPPassword()
	if err != nil {
		t.Fatalf("SMTPPassword: %v", err)
	}

	return pw
}

// TestSignInRoamsStoredSMTPCredentials proves a second browser gets the stored
// login and password with no Advanced fields: the session carries them, and the
// sign-in event hands them to the worker.
func TestSignInRoamsStoredSMTPCredentials(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := firstSignIn(t, h)
	saveRoaming(t, h, user, roamingUser, roamingPassword)

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	authed := session(t, h, res)

	if authed.SMTPUsername != roamingUser || !authed.SMTPCredentialsSet || !authed.SMTPPasswordSet {
		t.Errorf("session login = %q set=%v passwordSet=%v, want %q with both set",
			authed.SMTPUsername, authed.SMTPCredentialsSet, authed.SMTPPasswordSet, roamingUser)
	}

	if got := smtpPassword(t, authed); got != roamingPassword {
		t.Errorf("session SMTP password = %q, want the stored one", got)
	}

	if len(h.events) != 1 {
		t.Fatalf("OnSignIn events = %d, want 1", len(h.events))
	}

	ev := h.events[0]
	if ev.SMTPUsername != roamingUser || ev.SMTPPassword != roamingPassword || !ev.SMTPPasswordSet {
		t.Errorf("event SMTP = %q / set=%v, want the stored login and password", ev.SMTPUsername, ev.SMTPPasswordSet)
	}

	if strings.Contains(ev.String(), roamingPassword) {
		t.Errorf("P2: SignInEvent.String() leaked the SMTP password: %s", ev.String())
	}
}

// TestSignInRoamingStoredLoginOnly proves a stored login with no stored password
// roams alone and touches the mailbox not at all: there is no key to read.
func TestSignInRoamingStoredLoginOnly(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := firstSignIn(t, h)

	if err := h.store.SetUserSMTPCredentials(context.Background(), user.ID, roamingUser, nil, ""); err != nil {
		t.Fatalf("SetUserSMTPCredentials: %v", err)
	}

	h.mail.ResetCommands()

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	authed := session(t, h, res)
	if authed.SMTPUsername != roamingUser || authed.SMTPPasswordSet {
		t.Errorf("session login = %q passwordSet=%v, want %q with no password", authed.SMTPUsername, authed.SMTPPasswordSet, roamingUser)
	}

	if h.events[0].SMTPPasswordSet {
		t.Error("event SMTPPasswordSet = true for a login-only user")
	}

	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, "LIST") || strings.HasPrefix(c, "EXAMINE") || strings.HasPrefix(c, "SEARCH") {
			t.Errorf("a login-only sign-in read the mailbox: %v", h.mail.Commands())

			break
		}
	}
}

// TestSignInExplicitSMTPOverridesAndIsNotPersisted proves the Advanced fields win
// for their session, resolve independently of each other, and never reach the
// per-user store.
func TestSignInExplicitSMTPOverridesAndIsNotPersisted(t *testing.T) {
	t.Parallel()

	explicitUser, explicitPassword := "other-user", "explicit-secret"

	cases := map[string]struct {
		username, password   *string
		wantUser, wantPasswd string
	}{
		"both":          {&explicitUser, &explicitPassword, explicitUser, explicitPassword},
		"login only":    {&explicitUser, nil, explicitUser, roamingPassword},
		"password only": {nil, &explicitPassword, roamingUser, explicitPassword},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			user := firstSignIn(t, h)
			saveRoaming(t, h, user, roamingUser, roamingPassword)

			req := goodRequest()
			if c.username != nil {
				req.SMTPUsername = *c.username
			}

			req.SMTPPassword = c.password

			res, err := h.svc.SignIn(context.Background(), req)
			if err != nil {
				t.Fatalf("SignIn: %v", err)
			}

			authed := session(t, h, res)
			if authed.SMTPUsername != c.wantUser || smtpPassword(t, authed) != c.wantPasswd {
				t.Errorf("session SMTP = %q/%q, want %q/%q",
					authed.SMTPUsername, smtpPassword(t, authed), c.wantUser, c.wantPasswd)
			}

			// The per-user store is exactly what Settings saved.
			row, err := h.store.UserByID(context.Background(), user.ID)
			if err != nil {
				t.Fatalf("UserByID: %v", err)
			}

			if row.SMTPUsername != roamingUser || row.SMTPKeyID == "" || len(row.SMTPBlob) == 0 {
				t.Errorf("per-user store = %q/%q, want it untouched by the Advanced fields", row.SMTPUsername, row.SMTPKeyID)
			}
		})
	}
}

// TestSignInExplicitPasswordSkipsKeyRead proves a request that supplies both
// values never reads the key: nothing in the mailbox is needed.
func TestSignInExplicitPasswordSkipsKeyRead(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := firstSignIn(t, h)
	saveRoaming(t, h, user, roamingUser, roamingPassword)
	h.mail.ResetCommands()

	pw := "explicit-secret"
	req := goodRequest()
	req.SMTPPassword = &pw

	if _, err := h.svc.SignIn(context.Background(), req); err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, "LIST") || strings.HasPrefix(c, "EXAMINE") {
			t.Errorf("an explicit password still read the key: %v", h.mail.Commands())

			break
		}
	}
}

// TestSignInKeyUnavailableFallsBack proves every way the key store can fail leaves
// the sign-in successful with the stored login and no stored password, and logs a
// warning naming the user hash and stage with no secret in it.
func TestSignInKeyUnavailableFallsBack(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		break_ func(*harness)
		stage  string
	}{
		"list refused":    {func(h *harness) { h.mail.RefuseCommand("LIST", true) }, "list"},
		"examine refused": {func(h *harness) { h.mail.RefuseCommand("EXAMINE", true) }, "select"},
		"search refused":  {func(h *harness) { h.mail.RefuseCommand("SEARCH", true) }, "search"},
		"message deleted": {func(h *harness) { h.mail.DeleteFolder("Velo") }, "missing"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			user := firstSignIn(t, h)
			saveRoaming(t, h, user, roamingUser, roamingPassword)
			h.svc.log = slog.New(h.handler)
			c.break_(h)

			res, err := h.svc.SignIn(context.Background(), goodRequest())
			if err != nil {
				t.Fatalf("SignIn = %v, want success without the key", err)
			}

			authed := session(t, h, res)
			if authed.SMTPUsername != roamingUser || authed.SMTPPasswordSet {
				t.Errorf("session login = %q passwordSet=%v, want the login and no password",
					authed.SMTPUsername, authed.SMTPPasswordSet)
			}

			if h.events[len(h.events)-1].SMTPPasswordSet {
				t.Error("event carries a password the key store never supplied")
			}

			var warned bool

			for _, e := range h.handler.Entries() {
				if e.Message == "signin: vault key unavailable" && e.Level == slog.LevelWarn &&
					e.Attrs["stage"] == c.stage && e.Attrs["user_hash"] != "" {
					warned = true
				}
			}

			if !warned {
				t.Errorf("no warning with stage %q logged\n%s", c.stage, h.handler.Text())
			}

			if h.handler.Contains(roamingPassword) || h.handler.Contains("canary-password") {
				t.Errorf("a password reached the log:\n%s", h.handler.Text())
			}
		})
	}
}

// TestSignInBlobThatWillNotOpenFallsBack proves a blob sealed under a key the
// mailbox no longer holds (a replaced key) is "no stored password": the sign-in
// succeeds on the IMAP credentials, with the stored login, and logs a warning.
func TestSignInBlobThatWillNotOpenFallsBack(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := firstSignIn(t, h)
	saveRoaming(t, h, user, roamingUser, roamingPassword)

	// The row now claims a blob from a different key than the one in the mailbox.
	stale, err := vault.NewKey(testsupport.Random(t))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}

	sealRoaming(t, h, user, roamingUser, roamingPassword, stale)
	h.svc.log = slog.New(h.handler)

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("SignIn = %v, want success", err)
	}

	authed := session(t, h, res)
	if authed.SMTPPasswordSet || smtpPassword(t, authed) != "" {
		t.Error("the session carries a password from a blob that could not open")
	}

	if authed.SMTPUsername != roamingUser {
		t.Errorf("session login = %q, want the stored login %q", authed.SMTPUsername, roamingUser)
	}

	if !h.handler.Contains("signin: stored smtp password did not open") {
		t.Errorf("no warning logged for the blob that would not open\n%s", h.handler.Text())
	}

	if h.handler.Contains(roamingPassword) {
		t.Errorf("the password reached the log:\n%s", h.handler.Text())
	}
}

// TestSignInWithoutKeyStoreIgnoresStoredBlob proves a service with no key store
// (roaming disabled) keeps today's behaviour: per-session credentials only, the
// stored login is still applied, and no password is read.
func TestSignInWithoutKeyStoreIgnoresStoredBlob(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	user := firstSignIn(t, h)
	saveRoaming(t, h, user, roamingUser, roamingPassword)

	h.svc.Keys = nil

	res, err := h.svc.SignIn(context.Background(), goodRequest())
	if err != nil {
		t.Fatalf("SignIn: %v", err)
	}

	if authed := session(t, h, res); authed.SMTPPasswordSet {
		t.Error("a service with no key store carried a stored password")
	}
}
