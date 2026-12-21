package api

import (
	"encoding/json"
	"net/http"
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/store"
)

// The settings write surface tests (031, SPEC §14.2): GET returns the pinned wire
// shape, PATCH is partial, invalid values are a 400, free text is normalized,
// per-user isolation holds, and the writes are behind CSRF + auth.

// TestSettingsGetShape proves GET /api/settings returns the same shape GET
// /api/session pins, with no secret field.
func TestSettingsGetShape(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.Signature = "Ann"
	settings.PageSize = 25
	settings.Theme = store.ThemeDark

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodGet, "/api/settings", "", nil)
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got userSettingsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	want := settingsToJSON(settings)
	if got != want {
		t.Errorf("settings = %+v, want %+v", got, want)
	}

	assertJSONKeys(t, rec.Body.Bytes(), map[string]bool{
		"signature": true, "senderName": true, "senderAddress": true, "conversationView": true, "density": true,
		"pageSize": true, "undoSendSeconds": true, "images": true, "theme": true, "shortcuts": true,
	})
}

// TestSettingsPatchPartial proves a PATCH changes only the listed field and
// echoes the saved settings.
func TestSettingsPatchPartial(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.Signature = "keep me"
	settings.PageSize = 25

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodPatch, "/api/settings", `{"theme":"dark"}`, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got userSettingsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.Theme != string(store.ThemeDark) {
		t.Errorf("theme = %q, want dark", got.Theme)
	}

	// The untouched fields survive.
	if got.Signature != "keep me" || got.PageSize != 25 {
		t.Errorf("partial PATCH clobbered untouched fields: %+v", got)
	}

	if accounts.settings.Theme != store.ThemeDark {
		t.Errorf("store theme = %q, want dark (PATCH did not persist)", accounts.settings.Theme)
	}
}

// TestSettingsPatchNormalizes proves the handler normalizes free text before it
// saves (trim, CR/LF on the sender name, NUL stripped).
func TestSettingsPatchNormalizes(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	body := `{"signature":"  -- sent from Velo  ","senderName":"Ann\r\nLee"}`
	rec := authedRequest(t, h, http.MethodPatch, "/api/settings", body, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if accounts.settings.Signature != "-- sent from Velo" {
		t.Errorf("signature = %q, want trimmed", accounts.settings.Signature)
	}

	if accounts.settings.SenderName != "AnnLee" {
		t.Errorf("sender name = %q, want header-safe", accounts.settings.SenderName)
	}
}

// TestSettingsPatchInvalid proves invalid enums/numbers, an empty patch and a
// malformed body are all 400 invalid_request, never a 500 or a silent no-op.
func TestSettingsPatchInvalid(t *testing.T) {
	t.Parallel()

	tests := map[string]string{
		"empty":                              `{}`,
		"bad density":                        `{"density":"roomy"}`,
		"bad page size":                      `{"pageSize":42}`,
		"bad undo send":                      `{"undoSendSeconds":7}`,
		"bad theme":                          `{"theme":"sepia"}`,
		"bad images":                         `{"images":"never"}`,
		"malformed json":                     `{`,
		"unknown only":                       `{"madeUpField":true}`,
		"sender address with a display name": `{"senderAddress":"Ann Lee <ann@relay.example.test>"}`,
		"sender address not a mailbox":       `{"senderAddress":"ann"}`,
		"sender address list":                `{"senderAddress":"a@relay.example.test, b@relay.example.test"}`,
	}

	for name, body := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
			h, _ := newAPITestServer(t, accounts, nil)

			rec := authedRequest(t, h, http.MethodPatch, "/api/settings", body, mutationHeaders())
			if rec.Code != http.StatusBadRequest {
				t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
			}

			var env errorEnvelope
			if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
				t.Fatalf("decode: %v", err)
			}

			if env.Error.Code != "invalid_request" {
				t.Errorf("code = %q, want invalid_request", env.Error.Code)
			}
		})
	}
}

// TestSettingsPatchTruncatesOverlong proves an over-long free-text field is
// bounded (truncated) by the documented rune bound rather than refused, so a
// paste of a huge signature still saves.
func TestSettingsPatchTruncatesOverlong(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	body := `{"signature":"` + strings.Repeat("x", store.MaxSignatureRunes+50) +
		`","senderName":"` + strings.Repeat("y", store.MaxSenderNameRunes+50) + `"}`
	rec := authedRequest(t, h, http.MethodPatch, "/api/settings", body, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if n := len([]rune(accounts.settings.Signature)); n != store.MaxSignatureRunes {
		t.Errorf("signature rune length = %d, want %d", n, store.MaxSignatureRunes)
	}

	if n := len([]rune(accounts.settings.SenderName)); n != store.MaxSenderNameRunes {
		t.Errorf("sender name rune length = %d, want %d", n, store.MaxSenderNameRunes)
	}
}

// TestSettingsRequiresCSRF proves PATCH is refused without the CSRF header pair,
// and a GET is not (031, SPEC §5.3).
func TestSettingsRequiresCSRF(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodPatch, "/api/settings", `{"theme":"dark"}`, nil)
	if rec.Code != http.StatusForbidden {
		t.Errorf("PATCH without CSRF = %d, want 403", rec.Code)
	}

	rec = authedRequest(t, h, http.MethodGet, "/api/settings", "", nil)
	if rec.Code != http.StatusOK {
		t.Errorf("GET = %d, want 200", rec.Code)
	}
}

// TestSettingsSignedOut proves both verbs are the one opaque 401 without a
// session.
func TestSettingsSignedOut(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	for _, method := range []string{http.MethodGet, http.MethodPatch} {
		rec := do(t, h, method, "/api/settings", strings.NewReader(`{"theme":"dark"}`), mutationHeaders())
		if rec.Code != http.StatusUnauthorized {
			t.Errorf("%s signed out = %d, want 401", method, rec.Code)
		}
	}
}

// TestSettingsGolden pins the PATCH /api/settings wire shape, which the web
// FakeApi replays (031, TESTING §5.3).
func TestSettingsGolden(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	reqBody := `{"theme":"dark","pageSize":25}`
	rec := authedRequest(t, h, http.MethodPatch, "/api/settings", reqBody, mutationHeaders())

	record := goldenRecord{
		Method:      http.MethodPatch,
		Path:        "/api/settings",
		Request:     json.RawMessage(reqBody),
		Status:      rec.Code,
		ContentType: rec.Header().Get("Content-Type"),
		Response:    json.RawMessage(rec.Body.String()),
	}

	out, err := json.MarshalIndent(record, "", "  ")
	if err != nil {
		t.Fatalf("marshal golden record: %v", err)
	}

	autogold.ExpectFile(t, autogold.Raw(string(out)+"\n"),
		autogold.Dir("../../testdata/api"), autogold.Name("settings_patch"))
}

// TestSettingsPatchSenderAddress proves the sending address is set, trimmed,
// echoed and persisted by PATCH, leaves the other settings alone, and is cleared
// by an empty string (send as the IMAP login).
func TestSettingsPatchSenderAddress(t *testing.T) {
	t.Parallel()

	settings := store.DefaultSettings()
	settings.Signature = "keep me"

	accounts := &fakeAccounts{settings: settings, paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodPatch, "/api/settings",
		`{"senderAddress":"  ann@relay.example.test "}`, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	var got userSettingsJSON
	if err := json.Unmarshal(rec.Body.Bytes(), &got); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if got.SenderAddress != "ann@relay.example.test" {
		t.Errorf("echoed sender address = %q, want the trimmed address", got.SenderAddress)
	}

	if accounts.settings.SenderAddress != "ann@relay.example.test" || accounts.settings.Signature != "keep me" {
		t.Errorf("stored settings = %+v, want the address set and the signature kept", accounts.settings)
	}

	rec = authedRequest(t, h, http.MethodPatch, "/api/settings", `{"senderAddress":""}`, mutationHeaders())
	if rec.Code != http.StatusOK {
		t.Fatalf("clear status = %d, want 200 (body %s)", rec.Code, rec.Body.String())
	}

	if accounts.settings.SenderAddress != "" {
		t.Errorf("sender address = %q after clearing, want empty", accounts.settings.SenderAddress)
	}
}

// TestSettingsPatchInvalidSenderAddressMessage proves a bad sending address is
// refused with a message that names the field and does not echo the input, and
// that nothing is saved.
func TestSettingsPatchInvalidSenderAddressMessage(t *testing.T) {
	t.Parallel()

	accounts := &fakeAccounts{settings: store.DefaultSettings(), paths: store.NewPaths(t.TempDir())}
	h, _ := newAPITestServer(t, accounts, nil)

	rec := authedRequest(t, h, http.MethodPatch, "/api/settings",
		`{"senderAddress":"not an address"}`, mutationHeaders())
	if rec.Code != http.StatusBadRequest {
		t.Fatalf("status = %d, want 400 (body %s)", rec.Code, rec.Body.String())
	}

	var env errorEnvelope
	if err := json.Unmarshal(rec.Body.Bytes(), &env); err != nil {
		t.Fatalf("decode: %v", err)
	}

	if !strings.Contains(env.Error.Message, "sending address") || strings.Contains(env.Error.Message, "not an address") {
		t.Errorf("message = %q, want it to name the sending address without echoing it", env.Error.Message)
	}

	if accounts.settings.SenderAddress != "" {
		t.Errorf("sender address = %q, want nothing saved", accounts.settings.SenderAddress)
	}
}
