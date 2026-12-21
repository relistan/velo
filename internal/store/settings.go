package store

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/mail"
	"strings"
	"unicode"
	"unicode/utf8"
)

// Free-text bounds (031, SPEC §14.2). The signature keeps internal newlines (a
// multi-line sign-off); the sender name is a single display line, so CR/LF/NUL
// are stripped so it cannot corrupt a `From` header. Both are bounded and
// measured in runes, so a multi-byte character is one unit.
const (
	// MaxSignatureRunes bounds the stored signature.
	MaxSignatureRunes = 10000
	// MaxSenderNameRunes bounds the stored sender display name.
	MaxSenderNameRunes = 200
	// MaxSenderAddressBytes bounds the stored sending address. It is the longest
	// an SMTP path may be (RFC 5321 §4.5.3.1.3), counted in bytes.
	MaxSenderAddressBytes = 254
)

// ErrInvalidSenderAddress reports a sending address that is not one bare mailbox
// (a display name, a list, a bracketed form, or an over-long string).
var ErrInvalidSenderAddress = errors.New("store: invalid sender address")

// Settings is one user's Velo settings (SPEC §12.3, §13.3, §15.6, §15.7).
// Every field has a documented default; Settings merges the stored row over
// DefaultSettings so an absent or partial row cannot drift from them.
type Settings struct {
	Signature  string
	SenderName string
	// SenderAddress is the address mail is sent as, or "" to send as the IMAP
	// login (SPEC §5.6). It is the From header and the SMTP MAIL FROM.
	SenderAddress    string
	ConversationView bool
	Density          Density
	PageSize         int
	UndoSendSeconds  int
	Images           ImagesPolicy
	Theme            Theme
	Shortcuts        bool
}

// Density is the message-list row density (SPEC §15.7).
type Density string

// The permitted density values.
const (
	DensityDefault     Density = "default"
	DensityComfortable Density = "comfortable"
	DensityCompact     Density = "compact"
)

// ImagesPolicy is the remote-image default (SPEC §13.3).
type ImagesPolicy string

// The permitted image-policy values.
const (
	ImagesAsk    ImagesPolicy = "ask"
	ImagesAlways ImagesPolicy = "always"
)

// Theme is the colour scheme (SPEC §15.7).
type Theme string

// The permitted theme values.
const (
	ThemeSystem Theme = "system"
	ThemeLight  Theme = "light"
	ThemeDark   Theme = "dark"
)

// DefaultSettings returns the documented defaults (SPEC §12.3, §13.3, §15.6,
// §15.7). 031 may extend the set by migration.
func DefaultSettings() Settings {
	return Settings{
		Signature:        "",
		SenderName:       "",
		ConversationView: true,
		Density:          DensityDefault,
		PageSize:         50,
		UndoSendSeconds:  5,
		Images:           ImagesAsk,
		Theme:            ThemeSystem,
		Shortcuts:        true,
	}
}

// NormalizeSettings applies the free-text hygiene the store deliberately leaves
// out of Validate (031, plan §3.3). It trims surrounding whitespace, normalizes
// CR/CRLF to LF and strips NUL bytes, then bounds each field by runes. The
// sender name is a single line, so any residual CR/LF is stripped from it. It
// never touches the enumerated or numeric fields.
func NormalizeSettings(s Settings) Settings {
	s.Signature = normalizeText(s.Signature, MaxSignatureRunes, true)
	s.SenderName = normalizeText(s.SenderName, MaxSenderNameRunes, false)
	s.SenderAddress = normalizeAddress(s.SenderAddress)

	return s
}

// normalizeAddress trims an address and strips control characters (CR, LF and NUL
// among them) so it cannot corrupt a header or an SMTP command. It never
// truncates: a cut-off address is a different address, so an over-long one is
// left for Validate to refuse.
func normalizeAddress(addr string) string {
	addr = strings.Map(func(r rune) rune {
		if unicode.IsControl(r) {
			return -1
		}

		return r
	}, addr)

	return strings.TrimSpace(addr)
}

// normalizeText trims, tidies newlines, strips NUL (and CR/LF when multiline is
// false) and truncates to maxRunes without splitting a rune.
func normalizeText(value string, maxRunes int, multiline bool) string {
	value = strings.ReplaceAll(value, "\x00", "")

	if !multiline {
		value = strings.Map(func(r rune) rune {
			if r == '\r' || r == '\n' {
				return -1
			}

			return r
		}, value)
	} else {
		// Tidy CRLF/CR to a single LF so stored text is stable.
		value = strings.ReplaceAll(value, "\r\n", "\n")
		value = strings.ReplaceAll(value, "\r", "\n")
	}

	value = strings.TrimSpace(value)

	if utf8.RuneCountInString(value) > maxRunes {
		runes := []rune(value)
		value = strings.TrimSpace(string(runes[:maxRunes]))
	}

	return value
}

// Validate reports whether every enumerated field holds a permitted value and the
// sending address, when set, is one bare mailbox. The other free-text fields are
// unconstrained here; normalising them is 031's job.
func (s Settings) Validate() error {
	if err := validSenderAddress(s.SenderAddress); err != nil {
		return err
	}

	switch s.Density {
	case DensityDefault, DensityComfortable, DensityCompact:
	default:
		return fmt.Errorf("store: invalid density %q", s.Density)
	}

	switch s.Images {
	case ImagesAsk, ImagesAlways:
	default:
		return fmt.Errorf("store: invalid images policy %q", s.Images)
	}

	switch s.Theme {
	case ThemeSystem, ThemeLight, ThemeDark:
	default:
		return fmt.Errorf("store: invalid theme %q", s.Theme)
	}

	switch s.PageSize {
	case 25, 50, 100:
	default:
		return fmt.Errorf("store: invalid page size %d (want 25, 50 or 100)", s.PageSize)
	}

	switch s.UndoSendSeconds {
	case 5, 10, 20, 30:
	default:
		return fmt.Errorf("store: invalid undo send delay %d (want 5, 10, 20 or 30)", s.UndoSendSeconds)
	}

	return nil
}

// validSenderAddress accepts "" (send as the IMAP login) or exactly one bare
// addr-spec: no display name, angle brackets or list, which the From header and
// MAIL FROM would otherwise carry through.
func validSenderAddress(addr string) error {
	if addr == "" {
		return nil
	}

	if len(addr) > MaxSenderAddressBytes {
		return fmt.Errorf("%w: longer than %d bytes", ErrInvalidSenderAddress, MaxSenderAddressBytes)
	}

	parsed, err := mail.ParseAddress(addr)
	if err != nil || parsed.Name != "" || parsed.Address != addr {
		return ErrInvalidSenderAddress
	}

	return nil
}

// Settings returns a user's settings, merging the stored row over the
// defaults. A user with no stored row gets the defaults unchanged.
func (v *Velo) Settings(ctx context.Context, userID int64) (Settings, error) {
	out := DefaultSettings()

	var (
		density string
		images  string
		theme   string
	)

	err := v.db.QueryRowContext(ctx, `
		SELECT signature, sender_name, sender_address, conversation_view, density, page_size,
		       undo_send_seconds, images, theme, shortcuts
		FROM settings WHERE user_id = ?`, userID).
		Scan(&out.Signature, &out.SenderName, &out.SenderAddress, &out.ConversationView, &density,
			&out.PageSize, &out.UndoSendSeconds, &images, &theme, &out.Shortcuts)
	if errors.Is(err, sql.ErrNoRows) {
		return out, nil
	}

	if err != nil {
		return Settings{}, fmt.Errorf("store: read settings: %w", err)
	}

	out.Density = Density(density)
	out.Images = ImagesPolicy(images)
	out.Theme = Theme(theme)

	return out, nil
}

// SaveSettings validates and persists a user's settings in one upsert. The row
// is written in full, lazily, on first save. Free-text fields are normalized
// first (031), so a direct caller cannot persist untrimmed or over-long text.
func (v *Velo) SaveSettings(ctx context.Context, userID int64, s Settings) error {
	s = NormalizeSettings(s)

	if err := s.Validate(); err != nil {
		return err
	}

	if _, err := v.db.ExecContext(ctx, `
		INSERT INTO settings
			(user_id, signature, sender_name, sender_address, conversation_view, density, page_size,
			 undo_send_seconds, images, theme, shortcuts)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(user_id) DO UPDATE SET
			signature = excluded.signature,
			sender_name = excluded.sender_name,
			sender_address = excluded.sender_address,
			conversation_view = excluded.conversation_view,
			density = excluded.density,
			page_size = excluded.page_size,
			undo_send_seconds = excluded.undo_send_seconds,
			images = excluded.images,
			theme = excluded.theme,
			shortcuts = excluded.shortcuts`,
		userID, s.Signature, s.SenderName, s.SenderAddress, boolInt(s.ConversationView), string(s.Density),
		s.PageSize, s.UndoSendSeconds, string(s.Images), string(s.Theme), boolInt(s.Shortcuts)); err != nil {
		return fmt.Errorf("store: save settings: %w", err)
	}

	return nil
}
