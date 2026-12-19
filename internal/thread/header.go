package thread

import (
	"crypto/sha256"
	"encoding/base64"
	"fmt"
	"strings"
	"time"
)

// maxReferences is the tail of the References header SPEC §10 rule 1 keeps:
// only the last 20 entries matter for threading.
const maxReferences = 20

// syntheticPrefix namespaces a generated Message-ID so it can never collide
// with a real one (SPEC §10 rule 1, plan 2.2).
const syntheticPrefix = "velo-synthetic:"

// idsFromHeader parses a raw header value into Message-IDs. Angle brackets are
// tolerated and stripped; values may hold several ids separated by whitespace
// or commas (References and In-Reply-To are lists). Empty entries are dropped.
func idsFromHeader(value string) []string {
	fields := strings.FieldsFunc(value, func(r rune) bool {
		return r == ' ' || r == '\t' || r == ',' || r == '\r' || r == '\n'
	})

	ids := make([]string, 0, len(fields))

	for _, f := range fields {
		if id := strings.Trim(f, "<>"); id != "" {
			ids = append(ids, id)
		}
	}

	return ids
}

// MessageID returns the message's own id: the real Message-ID (angle brackets
// stripped) if it has one, otherwise a deterministic synthetic id hashed from
// the effective date, sender and subject. Identical input always yields the
// same id, and distinct inputs yield distinct ids (plan 2.2).
func MessageID(h Header) string {
	if id := strings.Trim(strings.TrimSpace(h.MessageID), "<>"); id != "" {
		return id
	}

	sum := sha256.Sum256([]byte(fmt.Sprintf("%d\x00%s\x00%s",
		effectiveDate(h.Date).UTC().UnixNano(), h.From, h.Subject)))

	return syntheticPrefix + base64.RawURLEncoding.EncodeToString(sum[:16])
}

// ReferenceSet is the ordered, de-duplicated set of ids a message references:
// its own id first, then In-Reply-To, then the last 20 of References (plan 2.4,
// SPEC §10 rule 1). Order is stable so callers can record refs deterministically.
func ReferenceSet(h Header) []string {
	own := MessageID(h)

	seen := map[string]struct{}{own: {}}

	out := []string{own}

	add := func(id string) {
		if _, ok := seen[id]; ok {
			return
		}

		seen[id] = struct{}{}

		out = append(out, id)
	}

	for _, raw := range h.InReplyTo {
		for _, id := range idsFromHeader(raw) {
			add(id)
		}
	}

	refs := h.References
	if len(refs) > maxReferences {
		refs = refs[len(refs)-maxReferences:]
	}

	for _, raw := range refs {
		for _, id := range idsFromHeader(raw) {
			add(id)
		}
	}

	return out
}

// Key is the URL-safe, opaque thread key derived from a root Message-ID. It is
// the unpadded base64url of the first 16 bytes of SHA-256(rootID): stable
// across cache rebuilds because it hashes only the id, fixed length, and
// URL-safe (plan 2.2).
func Key(rootID string) string {
	sum := sha256.Sum256([]byte(rootID))

	return base64.RawURLEncoding.EncodeToString(sum[:16])
}

// participants returns the lowercase sender and recipients of a message,
// de-duplicated, in a stable order. Rule 5 tests overlap against this set.
func participants(h Header) []string {
	seen := make(map[string]struct{}, 2+len(h.To)+len(h.Cc))

	out := make([]string, 0, 2+len(h.To)+len(h.Cc))

	add := func(a string) {
		a = strings.ToLower(strings.TrimSpace(a))
		if a == "" {
			return
		}

		if _, ok := seen[a]; ok {
			return
		}

		seen[a] = struct{}{}

		out = append(out, a)
	}

	add(h.From)

	for _, a := range h.To {
		add(a)
	}

	for _, a := range h.Cc {
		add(a)
	}

	return out
}

// effectiveDate returns the caller's date, guarding the zero value so a
// pathological header cannot produce a synthetic id that collides across
// messages (the caller supplies Date or INTERNALDATE, plan 2.5).
func effectiveDate(t time.Time) time.Time {
	if t.IsZero() {
		return time.Unix(0, 0).UTC()
	}

	return t
}
