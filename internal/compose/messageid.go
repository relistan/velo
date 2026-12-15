package compose

import (
	"strings"
	"unicode"
	"unicode/utf8"

	gomail "github.com/emersion/go-message/mail"
)

// A draft's Message-ID must survive Build → ParseDraft. The worker's verified
// delete compares the id it reads back off the server with the id the next save
// reuses, so an id the header cannot carry back turns every later save into a
// duplicate and the draft stops being "one message that changes" (024 review
// B5), and an id the header *parser* cannot re-read (a special such as "(" ends
// the atom early) is the same break through a different door (024 review B6).
// UsableMessageID is the single rule both halves share, and it is expressed as
// the round trip itself so it cannot drift from the parser it depends on.
//
// go-message folds a header field at RFC 5322's 998-octet line limit
// (textproto.maxHeaderLen), and it measures the whole rendered line — the
// "Message-Id: " label, both angle brackets and the value — not the bare id. A
// folded id no longer parses back (mail.Header.MessageID returns ""). The bound
// below is therefore derived from the rendered line and pinned by a round-trip
// test, not from the 998 number alone.
const (
	// maxHeaderLineLen is RFC 5322's hard line limit and the length at which
	// go-message's header formatter starts folding.
	maxHeaderLineLen = 998

	// messageIDFrameLen is len("Message-Id: ") plus the two angle brackets
	// go-message's SetMessageID wraps a value in.
	messageIDFrameLen = len("Message-Id: ") + len("<>")

	// messageIDTokenLen is the length of the local part ids.MessageID mints:
	// 16 random bytes rendered as hex. The fallback token is shorter.
	messageIDTokenLen = 32

	// MaxMessageIDLen is the longest Message-ID, in octets and without its angle
	// brackets, whose rendered "Message-Id" line still fits inside
	// maxHeaderLineLen and therefore still parses back. Measured, not guessed: an
	// id of this length round-trips and one octet longer comes back empty
	// (TestParseDraftMaxLengthMessageID).
	MaxMessageIDLen = maxHeaderLineLen - messageIDFrameLen

	// MaxMintingDomainLen is the longest From domain Build can mint a Message-ID
	// for and still have it read back: the minted id is messageIDTokenLen hex
	// characters, "@" and the domain.
	MaxMintingDomainLen = MaxMessageIDLen - messageIDTokenLen - 1
)

// MessageIDRunesSafe reports whether s holds no character that breaks a
// Message-Id header value or is pathological in one: controls (C0 and C1), the
// Unicode space, line and paragraph separators, the format characters (bidi
// overrides and the BOM included), the ASCII space, angle brackets, quotes and
// backslashes. A space would let go-message fold the line and the rest make the
// header unreadable or are, in an identifier, an invitation to a spoofing
// display.
//
// It is the character half of UsableMessageID; the rest of that rule — the RFC
// 5322 specials the header parser stops its atom at, and the literal domains it
// must keep accepting — is the round trip itself (024 review B6).
func MessageIDRunesSafe(s string) bool {
	for _, r := range s {
		switch {
		case r == ' ' || r == '<' || r == '>' || r == '"' || r == '\\':
			return false
		case unicode.IsControl(r), unicode.In(r, unicode.Zs, unicode.Zl, unicode.Zp, unicode.Cf):
			return false
		}
	}

	return true
}

// UsableMessageID reports whether id is a Message-ID the server may write and
// read back: one "local@domain", header-safe characters only, within
// MaxMessageIDLen, and — the authority for the rest — an id that SetMessageID
// followed by MessageID returns unchanged. It is the one rule Build and the API
// validator share, so the server can never write what it would refuse (024
// review B4) and can never accept what it cannot read back (B5, B6).
//
// The rule is the round trip itself rather than a second grammar written beside
// the parser's. What the round trip enforces, and why each is a real break:
//
//   - the RFC 5322 specials "( ) , : ; [ ]" end go-message's atom early, so an
//     id carrying one was accepted, written, and then read back as "" — the
//     verified delete took the conflict path and every autosave appended another
//     copy (024 review B6);
//   - a bracketed no-fold-literal domain is *not* refused: the parser takes the
//     literal branch when the domain starts with "[", which is what keeps the
//     ids the server mints for address-literal Froms working
//     ("user@[127.0.0.1]", "user@[IPv6:::1]"), and why a blanket ban on the
//     specials would re-create 024 review B4;
//   - a malformed shape (no "@", an empty part, a second "@", an unclosed
//     bracket) fails to parse at all.
//
// MessageIDRunesSafe and MaxMessageIDLen are applied first because they catch
// classes the parser would happily carry but a header should not: the
// separator and format characters (a bidi override or a no-break space inside an
// identifier is a spoofing and folding hazard, not a parse error), and an id
// whose rendered line is folded and lost. Expressing the rest as the round trip
// means a change in go-message's parser cannot silently reopen B6: the rule and
// the loss move together, and TestUsableMessageIDOnlyAcceptsWhatReadsBack sweeps
// every ASCII character in each position to prove it.
func UsableMessageID(id string) bool {
	if id == "" || len(id) > MaxMessageIDLen || !utf8.ValidString(id) {
		return false
	}

	if !MessageIDRunesSafe(id) {
		return false
	}

	if at := strings.IndexByte(id, '@'); at <= 0 || at == len(id)-1 {
		return false
	}

	return messageIDReadsBack(id)
}

// messageIDReadsBack reports whether the header parser returns id unchanged after
// SetMessageID wrote it, which is exactly what Build → ParseDraft and the
// verified delete need.
func messageIDReadsBack(id string) bool {
	var h gomail.Header

	h.SetMessageID(id)

	back, err := h.MessageID()

	return err == nil && back == id
}

// CanMintMessageID reports whether the Message-ID Build mints for from can be
// read back by ParseDraft. Only the From domain reaches the id, so the local
// part's shape is irrelevant; the minted id is a full token plus "@" plus the
// domain, so the domain must be header-safe, readable by the parser and short
// enough that a 32-hex token still fits MaxMessageIDLen (024 review B5).
//
// It is the minting half of UsableMessageID, so the server can never write what
// its own validator would refuse — which is 024 review B4's property, and why
// the two rules must be one. The coupling has a visible consequence: a From
// whose domain carries a control, separator or format character, or a special
// outside a literal, no longer mints a draft at all, because the id it would
// mint is one the validator must refuse; the API reports that as the existing
// 400 for an unusable account address rather than appending a draft every later
// save must duplicate. TestDraftMessageIDValidatorAgreesWithBuild sweeps From
// forms to keep the two halves from drifting apart again.
func CanMintMessageID(from Address) bool {
	domain := senderDomain(from)

	if len(domain) > MaxMintingDomainLen {
		return false
	}

	// The minted local part is hex, so the whole rule reduces to the domain; a
	// full-length token makes the length half exact.
	return UsableMessageID(strings.Repeat("0", messageIDTokenLen) + "@" + domain)
}
