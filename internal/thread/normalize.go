package thread

import "strings"

// prefixKind distinguishes the two jobs a stripped subject prefix can do.
//
// A reply prefix ("Re:", "Aw:", ...) marks a message as a reply, which makes
// it eligible for rule 5's subject-and-participant join. A forward prefix
// ("Fwd:", "Fw:") does not: Gmail starts a new conversation for a forward with
// no references, and the plan review pinned that reading (plan 2.5, review
// note 1).
type prefixKind int

const (
	prefixReply prefixKind = iota
	prefixForward
)

// prefixTable is the fixed, closed list from SPEC §10. It is a function rather
// than a package-level variable so the package keeps no mutable globals
// (gochecknoglobals) and the list cannot be altered at runtime.
//
// Tokens are matched against an already-lowercased subject. "fwd" precedes
// "fw" and "ref" is not a prefix, so the loop is order-sensitive only between
// those two.
func prefixTable() []struct {
	token string
	kind  prefixKind
} {
	return []struct {
		token string
		kind  prefixKind
	}{
		{"re", prefixReply},
		{"aw", prefixReply},
		{"wg", prefixReply},
		{"sv", prefixReply},
		{"vs", prefixReply},
		{"antw", prefixReply},
		{"réf", prefixReply},
		{"回复", prefixReply},
		{"fwd", prefixForward},
		{"fw", prefixForward},
	}
}

// NormalizeSubject strips reply/forward prefixes and leading bracketed list
// tags from an already-decoded subject, collapses whitespace and folds case.
//
// It does not decode RFC 2047, repair charsets or invent prefixes not on the
// fixed list; those are ingress's job (plan 2.3). The second result reports
// whether a *reply* prefix was stripped, which is what rule 5 keys off. A
// forward-only subject returns false even though text was removed.
func NormalizeSubject(subject string) (string, bool) {
	s := strings.TrimSpace(strings.ToLower(subject))

	var hadReply bool

	for {
		stripped := false

		if rest, ok := stripBracketTag(s); ok {
			s = rest
			stripped = true
		}

		if rest, kind, ok := stripPrefix(s); ok {
			s = rest
			stripped = true

			if kind == prefixReply {
				hadReply = true
			}
		}

		if !stripped {
			break
		}
	}

	return strings.Join(strings.Fields(s), " "), hadReply
}

// Prefix names the leading subject token of a message, as far as a compose
// builder needs to know it: whether the subject already reads as a reply, a
// forward, or neither.
//
// NormalizeSubject folds every prefix into one normalized subject and can only
// report that *a* reply prefix was seen somewhere; a reply or forward builder
// needs the leading token specifically, so that "Fwd: x" becomes "Re: Fwd: x"
// rather than a second "Re:" or a bare "Re:".
type Prefix int

const (
	// PrefixNone is a subject with no leading reply or forward token.
	PrefixNone Prefix = iota
	// PrefixReply is a subject already led by a reply token (Re:, Aw:, ...).
	PrefixReply
	// PrefixForward is a subject already led by a forward token (Fwd:, Fw:).
	PrefixForward
)

// LeadingPrefix reports the first reply/forward token of an already-decoded
// subject, after trimming space and skipping at most one leading bracketed list
// tag — the same order NormalizeSubject accepts. Unlike NormalizeSubject it
// stops after the first token, and it leaves the subject untouched.
func LeadingPrefix(subject string) Prefix {
	s := strings.TrimSpace(strings.ToLower(subject))

	if rest, ok := stripBracketTag(s); ok {
		s = rest
	}

	if _, kind, ok := stripPrefix(s); ok {
		if kind == prefixReply {
			return PrefixReply
		}

		return PrefixForward
	}

	return PrefixNone
}

// stripBracketTag removes one leading "[...]" list tag. Tags are recognized at
// the start only; a bracketed word later in the subject is ordinary text. An
// unclosed bracket is left untouched (an unknown shape is not a tag).
func stripBracketTag(s string) (string, bool) {
	if !strings.HasPrefix(s, "[") {
		return s, false
	}

	end := strings.IndexByte(s, ']')
	if end < 0 {
		return s, false
	}

	return strings.TrimLeft(s[end+1:], " \t"), true
}

// stripPrefix removes one leading prefix token followed by optional spaces and
// a colon. The token must end there: "Really:" is not "Re:".
func stripPrefix(s string) (string, prefixKind, bool) {
	for _, p := range prefixTable() {
		if !strings.HasPrefix(s, p.token) {
			continue
		}

		rest := strings.TrimLeft(s[len(p.token):], " \t")
		if !strings.HasPrefix(rest, ":") {
			continue
		}

		return strings.TrimLeft(rest[1:], " \t"), p.kind, true
	}

	return s, prefixReply, false
}
