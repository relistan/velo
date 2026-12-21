package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"
)

// The "keep the saved password" mode of PUT /api/smtp_credentials and the
// smtpPasswordSet session flag (velo-bf4, SPEC §5.6, §14.2). The server never
// returns the password, so a client editing only the login omits the field; an
// explicit "" is still "no separate password".

// TestPutSMTPCredentialsOmittedPasswordKeepsSaved proves a body without a
// password (omitted or null) changes only the login: the authenticator and the
// live worker take the login-only path, and the saved password is never touched.
func TestPutSMTPCredentialsOmittedPasswordKeepsSaved(t *testing.T) {
	t.Parallel()

	for name, body := range map[string]string{
		"omitted": `{"username":"  relay-user  "}`,
		"null":    `{"username":"relay-user","password":null}`,
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h, workers, authFake := sendServer(t)
			authFake.lastSMTPPassword = "saved-secret"
			authFake.smtpSet = true

			rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials", body, mutationHeaders())
			if rec.Code != http.StatusNoContent {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			if authFake.updateCalls != 0 || authFake.usernameCalls != 1 {
				t.Errorf("auth calls = replace %d / username %d, want 0 / 1", authFake.updateCalls, authFake.usernameCalls)
			}

			if authFake.smtpUsername != "relay-user" || authFake.lastSMTPPassword != "saved-secret" {
				t.Errorf("auth state = %q/%q, want relay-user and the saved password kept",
					authFake.smtpUsername, authFake.lastSMTPPassword)
			}

			if workers.smtpUpdates != 0 || workers.usernameUpdates != 1 || workers.smtpUsername != "relay-user" {
				t.Errorf("worker = replace %d / username %d (%q), want 0 / 1 (relay-user)",
					workers.smtpUpdates, workers.usernameUpdates, workers.smtpUsername)
			}
		})
	}
}

// TestPutSMTPCredentialsOmittedPasswordNeedsSomething proves a body with no
// password and no login is a 400 when nothing is saved to keep, but a valid way
// to clear only the login when a password is saved.
func TestPutSMTPCredentialsOmittedPasswordNeedsSomething(t *testing.T) {
	t.Parallel()

	t.Run("nothing saved", func(t *testing.T) {
		t.Parallel()

		h, workers, authFake := sendServer(t)

		rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials", `{"username":""}`, mutationHeaders())
		if rec.Code != http.StatusBadRequest {
			t.Fatalf("status = %d, want 400", rec.Code)
		}

		if authFake.usernameCalls != 0 || authFake.updateCalls != 0 || workers.usernameUpdates != 0 {
			t.Error("an empty keep request reached the authenticator or worker")
		}
	})

	t.Run("password saved", func(t *testing.T) {
		t.Parallel()

		h, workers, authFake := sendServer(t)
		authFake.lastSMTPPassword = "saved-secret"
		authFake.smtpSet = true
		authFake.smtpUsername = "relay-user"

		rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials", `{"username":""}`, mutationHeaders())
		if rec.Code != http.StatusNoContent {
			t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
		}

		if authFake.smtpUsername != "" || authFake.lastSMTPPassword != "saved-secret" || !authFake.smtpSet {
			t.Errorf("auth state = %q/%q set=%v, want login cleared and password kept",
				authFake.smtpUsername, authFake.lastSMTPPassword, authFake.smtpSet)
		}

		if workers.usernameUpdates != 1 || workers.smtpUsername != "" {
			t.Errorf("worker username updates = %d (%q), want 1 (empty)", workers.usernameUpdates, workers.smtpUsername)
		}
	})
}

// TestPutSMTPCredentialsOmittedPasswordValidatesUsername proves the keep mode
// applies the same login validation as a full replace.
func TestPutSMTPCredentialsOmittedPasswordValidatesUsername(t *testing.T) {
	t.Parallel()

	h, workers, authFake := sendServer(t)
	authFake.lastSMTPPassword = "saved-secret"

	rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials",
		`{"username":"`+strings.Repeat("a", 255)+`"}`, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400", rec.Code)
	}

	if authFake.usernameCalls != 0 || workers.usernameUpdates != 0 {
		t.Error("an invalid login reached the authenticator or worker")
	}
}

// TestPutSMTPCredentialsEmptyPasswordStillReplaces proves an explicit empty
// password is not the keep mode: it still replaces the pair, dropping a saved
// password (SPEC §5.6 PUT replace semantics).
func TestPutSMTPCredentialsEmptyPasswordStillReplaces(t *testing.T) {
	t.Parallel()

	h, workers, authFake := sendServer(t)
	authFake.lastSMTPPassword = "saved-secret"
	authFake.smtpSet = true

	rec := authedRequest(t, h, http.MethodPut, "/api/smtp_credentials",
		`{"username":"relay-user","password":""}`, mutationHeaders())
	if rec.Code != http.StatusNoContent {
		t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
	}

	if authFake.updateCalls != 1 || authFake.usernameCalls != 0 || authFake.lastSMTPPassword != "" {
		t.Errorf("auth = replace %d / username %d password %q, want one replace dropping the password",
			authFake.updateCalls, authFake.usernameCalls, authFake.lastSMTPPassword)
	}

	if workers.smtpUpdates != 1 || workers.usernameUpdates != 0 || workers.smtpSet {
		t.Errorf("worker = replace %d / username %d set=%v, want one replace, password unset",
			workers.smtpUpdates, workers.usernameUpdates, workers.smtpSet)
	}
}

// TestSessionSMTPPasswordSetFlag proves GET /api/session reports the narrow
// smtpPasswordSet fact: true only when a separate password is stored, false for
// a login alone, and never the password or its length.
func TestSessionSMTPPasswordSetFlag(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name         string
		password     string
		username     string
		wantSet      bool
		wantPassword bool
	}{
		{name: "nothing", wantSet: false, wantPassword: false},
		{name: "login only", username: "relay-user", wantSet: true, wantPassword: false},
		{name: "password only", password: "saved-secret", wantSet: true, wantPassword: true},
		{name: "both", password: "saved-secret", username: "relay-user", wantSet: true, wantPassword: true},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			h, _, authFake := sendServer(t)
			authFake.smtpSet = tt.wantSet
			authFake.smtpUsername = tt.username
			authFake.lastSMTPPassword = tt.password

			rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil)
			if rec.Code != http.StatusOK {
				t.Fatalf("status = %d, body = %s", rec.Code, rec.Body.String())
			}

			var out currentSessionResponse
			if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if out.SMTPCredentialsSet != tt.wantSet || out.SMTPPasswordSet != tt.wantPassword {
				t.Errorf("flags = set %v / password %v, want %v / %v",
					out.SMTPCredentialsSet, out.SMTPPasswordSet, tt.wantSet, tt.wantPassword)
			}

			if strings.Contains(rec.Body.String(), "saved-secret") {
				t.Errorf("body leaks the password: %s", rec.Body.String())
			}
		})
	}
}
