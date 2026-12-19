package store

import (
	"context"
	"strings"
	"testing"
	"unicode/utf8"
)

// TestSettingsDefaults proves a user with no stored row gets exactly the
// documented defaults.
func TestSettingsDefaults(t *testing.T) {
	t.Parallel()

	v := openTestStore(t)
	user := mustUser(t, v)

	got, err := v.Settings(context.Background(), user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	want := DefaultSettings()
	if got != want {
		t.Errorf("Settings = %+v, want defaults %+v", got, want)
	}

	switch {
	case want.Signature != "", want.SenderName != "":
		t.Errorf("default signature/sender name should be empty, got %+v", want)
	case !want.ConversationView:
		t.Error("default conversation view should be true")
	case want.Density != DensityDefault:
		t.Errorf("default density = %q", want.Density)
	case want.PageSize != 50:
		t.Errorf("default page size = %d, want 50", want.PageSize)
	case want.UndoSendSeconds != 5:
		t.Errorf("default undo send = %d, want 5", want.UndoSendSeconds)
	case want.Images != ImagesAsk:
		t.Errorf("default images = %q, want ask", want.Images)
	case want.Theme != ThemeSystem:
		t.Errorf("default theme = %q, want system", want.Theme)
	case !want.Shortcuts:
		t.Error("default shortcuts should be true")
	}
}

// TestSettingsSaveAndMerge proves a save persists every field and that a
// subsequent read merges over the defaults.
func TestSettingsSaveAndMerge(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	user := mustUser(t, v)

	saved := Settings{
		Signature:        "-- sent from Velo",
		SenderName:       "Ann Lee",
		ConversationView: false,
		Density:          DensityCompact,
		PageSize:         100,
		UndoSendSeconds:  20,
		Images:           ImagesAlways,
		Theme:            ThemeDark,
		Shortcuts:        false,
	}

	if err := v.SaveSettings(ctx, user.ID, saved); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	got, err := v.Settings(ctx, user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got != saved {
		t.Errorf("Settings = %+v, want %+v", got, saved)
	}

	// A second save replaces the whole row.
	saved.PageSize = 25
	if err := v.SaveSettings(ctx, user.ID, saved); err != nil {
		t.Fatalf("second SaveSettings: %v", err)
	}

	got, err = v.Settings(ctx, user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.PageSize != 25 {
		t.Errorf("page size = %d after re-save, want 25", got.PageSize)
	}
}

// TestSettingsRejectsInvalidEnums proves out-of-range enumerated values are
// refused on write.
func TestSettingsRejectsInvalidEnums(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	user := mustUser(t, v)

	tests := map[string]func(*Settings){
		"density":         func(s *Settings) { s.Density = Density("roomy") },
		"images":          func(s *Settings) { s.Images = ImagesPolicy("never") },
		"theme":           func(s *Settings) { s.Theme = Theme("sepia") },
		"page size":       func(s *Settings) { s.PageSize = 42 },
		"undo send delay": func(s *Settings) { s.UndoSendSeconds = 7 },
	}

	for name, mutate := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			s := DefaultSettings()
			mutate(&s)

			if err := v.SaveSettings(ctx, user.ID, s); err == nil {
				t.Errorf("SaveSettings accepted an invalid %s", name)
			}
		})
	}
}

// TestSettingsPerUser proves two users' settings never mix.
func TestSettingsPerUser(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)

	ann := mustUser(t, v)

	bob, err := v.UpsertUser(ctx, UserKey{
		IMAPHost: "imap.example.com", IMAPPort: 993, Username: "bob",
	}, testNow())
	if err != nil {
		t.Fatalf("UpsertUser bob: %v", err)
	}

	annSettings := DefaultSettings()
	annSettings.Signature = "ann's signature"
	annSettings.Theme = ThemeDark

	if err := v.SaveSettings(ctx, ann.ID, annSettings); err != nil {
		t.Fatalf("SaveSettings ann: %v", err)
	}

	got, err := v.Settings(ctx, bob.ID)
	if err != nil {
		t.Fatalf("Settings bob: %v", err)
	}

	if got != DefaultSettings() {
		t.Errorf("bob's settings = %+v, want defaults (ann's must not leak)", got)
	}
}

// TestNormalizeSettings proves the free-text hygiene: trim, CR/LF/NUL handling,
// the single-line sender name, and the rune bounds (031, plan §3.3).
func TestNormalizeSettings(t *testing.T) {
	t.Parallel()

	tests := map[string]struct {
		in   Settings
		want Settings
	}{
		"trims surrounding whitespace": {
			in:   Settings{Signature: "  -- sent from Velo  ", SenderName: "  Ann Lee  "},
			want: Settings{Signature: "-- sent from Velo", SenderName: "Ann Lee"},
		},
		"signature keeps internal newlines, CRLF tidied": {
			in:   Settings{Signature: "line one\r\nline two\rline three"},
			want: Settings{Signature: "line one\nline two\nline three"},
		},
		"sender name strips CR/LF and NUL": {
			in:   Settings{SenderName: "Ann\r\nLee\x00"},
			want: Settings{SenderName: "AnnLee"},
		},
	}

	for name, tc := range tests {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := NormalizeSettings(tc.in)
			if got.Signature != tc.want.Signature || got.SenderName != tc.want.SenderName {
				t.Errorf("NormalizeSettings = %+v, want signature %q sender %q",
					got, tc.want.Signature, tc.want.SenderName)
			}
		})
	}
}

// TestNormalizeSettingsBounds proves each free-text field is bounded by runes
// without splitting a multi-byte character.
func TestNormalizeSettingsBounds(t *testing.T) {
	t.Parallel()

	long := strings.Repeat("é", MaxSenderNameRunes+50)
	got := NormalizeSettings(Settings{SenderName: long})

	if n := utf8.RuneCountInString(got.SenderName); n != MaxSenderNameRunes {
		t.Errorf("sender name runes = %d, want %d", n, MaxSenderNameRunes)
	}

	sig := strings.Repeat("x", MaxSignatureRunes+10)
	got = NormalizeSettings(Settings{Signature: sig})

	if n := utf8.RuneCountInString(got.Signature); n != MaxSignatureRunes {
		t.Errorf("signature runes = %d, want %d", n, MaxSignatureRunes)
	}
}

// TestSaveSettingsNormalizes proves SaveSettings normalizes before persisting, so
// a direct caller cannot store untrimmed or over-long text (031).
func TestSaveSettingsNormalizes(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	v := openTestStore(t)
	user := mustUser(t, v)

	s := DefaultSettings()
	s.Signature = "  hello  "
	s.SenderName = "Ann\r\nLee"

	if err := v.SaveSettings(ctx, user.ID, s); err != nil {
		t.Fatalf("SaveSettings: %v", err)
	}

	got, err := v.Settings(ctx, user.ID)
	if err != nil {
		t.Fatalf("Settings: %v", err)
	}

	if got.Signature != "hello" {
		t.Errorf("signature = %q, want %q", got.Signature, "hello")
	}

	if got.SenderName != "AnnLee" {
		t.Errorf("sender name = %q, want %q", got.SenderName, "AnnLee")
	}
}
