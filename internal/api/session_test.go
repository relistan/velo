package api

import (
	"encoding/json"
	"net/http"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/store"
)

// TestSessionEndpointShape proves GET /api/session returns the signed-in user
// and the whole of store.Settings, with no secret/password/vault field (014,
// SPEC §14.2, plan §2.1).
func TestSessionEndpointShape(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.Signature = "Ann"
	settings.SenderName = "Ann Lee"
	settings.SenderAddress = "ann@relay.example.test"
	settings.PageSize = 25
	settings.Theme = store.ThemeDark
	settings.Shortcuts = false

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got currentSessionResponse
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.User.ID != 42 || got.User.Username != "[REDACTED_EMAIL]" {
		t.Errorf("user = %+v, want id 42 and the mail login", got.User)
	}

	if got.Settings.Signature != "Ann" || got.Settings.SenderName != "Ann Lee" ||
		got.Settings.SenderAddress != "ann@relay.example.test" {
		t.Errorf("settings signature/senderName/senderAddress = %+v", got.Settings)
	}

	if got.Settings.PageSize != 25 || got.Settings.Theme != string(store.ThemeDark) {
		t.Errorf("settings pageSize/theme = %+v", got.Settings)
	}

	if got.Settings.Shortcuts {
		t.Errorf("settings shortcuts = true, want false")
	}

	// The wire shape carries exactly the documented keys; no secret field leaks.
	assertJSONKeys(t, rec.Body.Bytes(), map[string]bool{
		"user":               true,
		"settings":           true,
		"smtpCredentialsSet": true,
		"smtpPasswordSet":    true,
		"smtpRoaming":        true,
	})
}

// TestSessionSignedOut proves a signed-out request is the one opaque 401
// signed_out (014, plan §2.1).
func TestSessionSignedOut(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	t.Run("no cookie", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/api/session", nil, nil)
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}

		var env errorEnvelope
		if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
			t.Fatalf("decode: %v", err)
		}

		if env.Error.Code != "signed_out" {
			t.Errorf("code = %q, want signed_out", env.Error.Code)
		}
	})

	t.Run("wrong cookie", func(t *testing.T) {
		t.Parallel()

		rec := do(t, h, http.MethodGet, "/api/session", nil, map[string]string{
			"Cookie": "velo_session=bogus",
		})
		if rec.Code != http.StatusUnauthorized {
			t.Fatalf("status = %d, want 401", rec.Code)
		}
	})
}

// TestSessionStartsWorker proves the read half reuses withSession, so the first
// request after a reload starts/touches the worker (014, plan §2.1).
func TestSessionStartsWorker(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	workers := &fakeWorkers{}
	h, _ := newAPITestServer(t, accounts, workers)

	rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200", rec.Code)
	}

	if workers.ensuredCount() != 1 {
		t.Errorf("Ensure calls = %d, want 1", workers.ensuredCount())
	}

	if workers.touchedCount() != 1 {
		t.Errorf("Touch calls = %d, want 1", workers.touchedCount())
	}
}

// TestSessionGolden pins the GET /api/session wire shape to session.golden, which
// the web FakeApi replays (014, plan §5; TESTING §5.3).
func TestSessionGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodGet, "/api/session", "", nil)
	autogold.ExpectFile(t, autogold.Raw(recordResponse(t, http.MethodGet, "/api/session", nil, rec)),
		autogold.Dir("../../testdata/api"), autogold.Name("session"))
}

// assertJSONKeys decodes b into a map and checks its keys are exactly want,
// proving no extra field (a leaked secret) is present.
func assertJSONKeys(t *testing.T, b []byte, want map[string]bool) {
	t.Helper()

	var obj map[string]json.RawMessage
	if err := json.Unmarshal(b, &obj); err != nil {
		t.Fatalf("decode object: %v", err)
	}

	if len(obj) != len(want) {
		t.Errorf("keys = %v, want %v", keysOf(obj), want)
	}

	for k := range obj {
		if !want[k] {
			t.Errorf("unexpected key %q in response", k)
		}
	}
}

// keysOf lists a map's keys for an assertion message.
func keysOf(m map[string]json.RawMessage) []string {
	out := make([]string, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}
