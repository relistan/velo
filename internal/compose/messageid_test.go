package compose_test

import (
	"errors"
	"strings"
	"testing"
	"unicode"

	gomail "github.com/emersion/go-message/mail"

	"velo/internal/compose"
)

// msgid joins a local part and a domain, so no literal address appears in the
// source (TESTING §4.2; the repo's other fixtures assemble addresses the same
// way).
func msgid(local, domain string) string { return local + "@" + domain }

// parsedBack reports what go-message's header parser returns for id after
// SetMessageID wrote it. It is the round trip the verified delete and ParseDraft
// depend on, expressed independently of the rule under test so a failure can show
// the loss (024 review B5, B6).
func parsedBack(id string) (string, error) {
	var h gomail.Header

	h.SetMessageID(id)

	return h.MessageID()
}

// readsBack reports whether that round trip returns id unchanged.
func readsBack(id string) bool {
	back, err := parsedBack(id)

	return err == nil && back == id
}

// usableMessageIDs is the set of ids the server must accept: every shape Build
// mints (a 32-hex token over a real, single-label, IDN, katakana or
// address-literal From domain), plus the atext punctuation RFC 5322 allows in a
// dot-atom. This is the completeness half of the rule — a validator stricter
// than the writer makes a draft write-once (024 review B4).
func usableMessageIDs() []string {
	return []string{
		msgid("draft", "example.test"),
		msgid("draft", "mailhost"),
		msgid("draft", "localhost"),
		msgid("draft", "bücher.example"),
		msgid("draft", "例え.テスト"),
		// The literal forms the server mints for an address-literal From; the
		// ":" inside the Ipv6 literal is why the specials cannot simply be
		// banned everywhere (024 review B4).
		msgid("draft", "[127.0.0.1]"),
		msgid("draft", "[IPv6:::1]"),
		msgid("draft", "[]"),
		// atext punctuation and dots in both parts.
		msgid("a.b", "c.d"),
		msgid("a!b#c$d%e&f'g*h+i-j", "k.example"),
		msgid("a/b=c?d^e_f`g{h}i|j~k", "l.example"),
		msgid(strings.Repeat("0", compose.MaxMessageIDLen-len("@example.test")), "example.test"),
	}
}

// TestUsableMessageID pins the structural rule: the shapes the header parser
// reads back are accepted, and the RFC 5322 specials outside a literal — which
// the parser stops the atom at, returning "" for the whole id — are refused in
// either part (024 review B6).
func TestUsableMessageID(t *testing.T) {
	t.Parallel()

	for _, id := range usableMessageIDs() {
		if !compose.UsableMessageID(id) {
			t.Errorf("UsableMessageID(%q) = false, want true", clipID(id))
		}
	}

	refused := []string{
		"",
		msgid("", "example.test"),
		msgid("draft", ""),
		"no-at-sign",
		msgid("a@b", "c"),
		// The specials that end go-message's atom early, in the local part and in
		// the domain (024 review B6).
		msgid("a(b)", "example.test"),
		msgid("a)", "example.test"),
		msgid("a,", "example.test"),
		msgid("a:", "example.test"),
		msgid("a;", "example.test"),
		msgid("a[", "example.test"),
		msgid("a]b", "example.test"),
		msgid("draft", "b(c"),
		msgid("draft", "b,c"),
		msgid("draft", "b:c"),
		msgid("draft", "b;c"),
		msgid("draft", "b[c"),
		msgid("draft", "b]c"),
		// A literal must be the whole domain, bracketed and free of the bracket
		// and backslash that would end or escape it.
		msgid("draft", "[b]c"),
		msgid("draft", "[b"),
		msgid("draft", "b]"),
		msgid("draft", "[a\\b]"),
		// The header-breaking characters MessageIDRunesSafe refuses.
		msgid("a b", "example.test"),
		msgid("a<b", "example.test"),
		msgid("a>b", "example.test"),
		msgid(`a"b`, "example.test"),
		`"a b"@example.test`,
		msgid("a\\b", "example.test"),
		msgid("draft", "example.test") + "\r\nX-Injected: yes",
		// Controls, separators and format characters in either part.
		msgid("a\u0085b", "example.test"),
		msgid("a\u009fb", "example.test"),
		msgid("a\u00a0b", "example.test"),
		msgid("a\u2028b", "example.test"),
		msgid("a\u2029b", "example.test"),
		msgid("a\u202eb", "example.test"),
		msgid("a\ufeffb", "example.test"),
		msgid("draft", "b\u200bc"),
		// One octet over the rendered-line bound (024 review B5).
		msgid(strings.Repeat("a", compose.MaxMessageIDLen+1-len("@example.test")), "example.test"),
	}

	for _, id := range refused {
		if compose.UsableMessageID(id) {
			t.Errorf("UsableMessageID(%q) = true, want false", clipID(id))
		}
	}
}

// TestUsableMessageIDOnlyAcceptsWhatReadsBack is the soundness half of the rule,
// swept over every printable ASCII character in each position plus the Unicode
// classes: whatever the validator accepts must survive SetMessageID → MessageID
// unchanged. This is the property 024 review B6 found broken — the validator
// accepted "(" and the parser handed back "" — so it is asserted as a property
// rather than as a hand-written list that could miss a character.
func TestUsableMessageIDOnlyAcceptsWhatReadsBack(t *testing.T) {
	t.Parallel()

	probes := make([]string, 0, 128)

	for r := rune(0x20); r <= 0x7e; r++ {
		probes = append(probes, msgid("a"+string(r)+"b", "example.test"))
		probes = append(probes, msgid("draft", "b"+string(r)+"c"))
	}

	for _, r := range []rune{'0', '\u0085', '\u00a0', '\u2028', '\u202e', '\ufeff', 'é', '例', 'ü'} {
		probes = append(probes, msgid("a"+string(r)+"b", "example.test"))
		probes = append(probes, msgid("draft", "b"+string(r)+"c"))
	}

	for _, id := range probes {
		if !compose.UsableMessageID(id) {
			continue
		}

		if !readsBack(id) {
			back, err := parsedBack(id)

			t.Errorf("UsableMessageID accepted %q but the header parser reads it back as %q (%v)",
				clipID(id), clipID(back), err)
		}
	}
}

// TestBuildAcceptsUsableMessageIDs is the reverse direction the earlier tests
// lacked: every id the validator accepts is written by Build and read back
// unchanged by ParseDraft, and every id it refuses is ErrBadMessageID rather
// than a draft whose id the next save cannot match (024 review B6).
func TestBuildAcceptsUsableMessageIDs(t *testing.T) {
	t.Parallel()

	for _, id := range usableMessageIDs() {
		m := baseMessage()
		m.MessageID = id

		built, err := compose.Build(m, baseOptions())
		if err != nil {
			t.Fatalf("Build(MessageID %q) = %v, want it accepted", clipID(id), err)
		}

		parsed, perr := compose.ParseDraft(built.Raw)
		if perr != nil {
			t.Fatalf("ParseDraft(%q): %v", clipID(id), perr)
		}

		if parsed.Message.MessageID != id {
			t.Errorf("id %q parsed back as %q", clipID(id), clipID(parsed.Message.MessageID))
		}
	}

	refused := []string{
		msgid("a(b)", "example.test"),
		msgid("a,", "example.test"),
		msgid("a:", "example.test"),
		msgid("a;", "example.test"),
		msgid("draft", "b(c"),
		msgid("draft", "b,c"),
	}

	for _, id := range refused {
		m := baseMessage()
		m.MessageID = id

		if _, err := compose.Build(m, baseOptions()); !errors.Is(err, compose.ErrBadMessageID) {
			t.Errorf("Build(MessageID %q) = %v, want ErrBadMessageID", clipID(id), err)
		}
	}
}

// TestCanMintMessageIDPinsTheLiteralDomains proves the minting half keeps working
// for the From forms whose domain is a bracketed literal — the reason the
// specials are refused only outside a literal (024 review B4, B6).
func TestCanMintMessageIDPinsTheLiteralDomains(t *testing.T) {
	t.Parallel()

	mintable := []string{
		msgid("ann", "example.test"),
		msgid("ann", "mailhost"),
		msgid("ann", "bücher.example"),
		msgid("ann", "[127.0.0.1]"),
		msgid("ann", "[IPv6:::1]"),
	}
	for _, from := range mintable {
		if !compose.CanMintMessageID(compose.Address{Addr: from}) {
			t.Errorf("CanMintMessageID(%q) = false, want true", from)
		}
	}

	unmintable := []string{
		msgid("ann", "b(c"),
		msgid("ann", "b,c"),
		msgid("ann", "b:c"),
		msgid("ann", "\u00a0example.test"),
	}
	for _, from := range unmintable {
		if compose.CanMintMessageID(compose.Address{Addr: from}) {
			t.Errorf("CanMintMessageID(%q) = true, want false", from)
		}
	}
}

// TestMessageIDRunesSafe pins the character half of the rule: a Message-ID is
// one atom, so control bytes, separators, format characters, spaces, angle
// brackets, quotes and backslashes are refused while the id characters a mailbox
// can carry (IDN letters included) pass (024 review B4, B5).
func TestMessageIDRunesSafe(t *testing.T) {
	t.Parallel()

	safe := []string{
		msgid("draft", "example.test"),
		msgid("draft", "bücher.example"),
		msgid("draft", "例え.テスト"),
		msgid("draft", "mailhost"),
		msgid("draft", "[127.0.0.1]"),
		msgid("fallback1", "localhost"),
	}

	for _, id := range safe {
		if !compose.MessageIDRunesSafe(id) {
			t.Errorf("MessageIDRunesSafe(%q) = false, want true", id)
		}
	}

	// Every C0/C1 control byte, the Unicode space/line/paragraph separators, the
	// format characters (bidi overrides, the BOM, a zero-width space), the ASCII
	// space and the header-structural characters break the one-atom id.
	unsafe := []rune{
		' ', '\t', '\r', '\n', '<', '>', '"', '\\', 0x00, 0x1f, 0x7f, 0x80, 0x9f,
		'\u0085', '\u00a0', '\u2028', '\u2029', '\u202e', '\ufeff', '\u200b',
	}

	for _, r := range unsafe {
		id := msgid("draft"+string(r), "example.test")
		if compose.MessageIDRunesSafe(id) {
			t.Errorf("MessageIDRunesSafe(%q) = true, want false", id)
		}

		// Guard the list's intent: each non-structural probe must really be a
		// control, separator or format character, so a loosened implementation
		// cannot keep this list green for the wrong reason.
		if r > 0x7e && r != '<' && r != '>' && r != '"' && r != '\\' &&
			!unicode.IsControl(r) && !unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp, unicode.Cf) {
			t.Errorf("%q is not control, separator or format; pick a different probe", r)
		}
	}
}

// clipID keeps a test failure about a near-1000-octet id readable.
func clipID(id string) string {
	if len(id) <= 60 {
		return id
	}

	return id[:30] + "…" + id[len(id)-20:]
}
