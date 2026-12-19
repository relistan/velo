package search

import (
	"strings"
	"time"
)

// This file translates a parsed query into IMAP UID SEARCH criteria (SPEC
// §11.2). Only what IMAP can express goes server-side. The caller runs the
// criteria against the folders in Scope; local results plus the server pass are
// what make a search complete for its scope (029).
//
// # Soundness
//
// Dropping a term widens the server's candidate set. That is safe only when the
// term is a positive top-level conjunct: the server returns a superset, and the
// local evaluation of the term later narrows it. Under OR or a negation,
// dropping a term narrows or misleads instead, so the translation refuses —
// ServerPass is false and 029 must not run a server pass at all — rather than
// emitting a plausible-but-wrong subset.

// HeaderField is one IMAP HEADER search key.
type HeaderField struct {
	Key   string
	Value string
}

// Criteria is this package's own small subset of IMAP search keys, so the
// package keeps no dependency on imapc (plan §2). Zero fields are ignored;
// populated fields intersect, as IMAP keys do. 029 adapts these onto
// imapc.SearchCriteria.
type Criteria struct {
	Text     []string
	Body     []string
	Header   []HeaderField
	Since    time.Time
	Before   time.Time
	Larger   int64
	Smaller  int64
	Flags    []string
	NotFlags []string
	Not      []Criteria
	Or       [][2]Criteria
}

// empty reports whether a criteria carries no keys at all.
func (c Criteria) empty() bool {
	return len(c.Text) == 0 && len(c.Body) == 0 && len(c.Header) == 0 &&
		c.Since.IsZero() && c.Before.IsZero() && c.Larger == 0 && c.Smaller == 0 &&
		len(c.Flags) == 0 && len(c.NotFlags) == 0 && len(c.Not) == 0 && len(c.Or) == 0
}

// ScopeSpec is the folder choice a server pass runs over. Multiple entries
// union (plan §2): the caller searches each named folder. Default means "all
// mail minus junk and trash", which the caller resolves to its folder list.
type ScopeSpec struct {
	Default  bool
	Anywhere bool
	Roles    []string
	Labels   []string
}

// ServerPlan is the outcome of translating a query for the server pass.
type ServerPlan struct {
	// Criteria is the UID SEARCH key set. It is meaningful only when
	// ServerPass is true.
	Criteria Criteria
	// Scope is which folders to run the pass over.
	Scope ScopeSpec
	// ServerPass is false when no sound server pass exists (an unexpressible
	// term under OR or a negation, or a folder scope it cannot express). 029
	// must then rely on cached results alone.
	ServerPass bool
	// Complete is true when Criteria express the whole query, so the server
	// pass alone is authoritative. It is false when expressible terms were
	// dropped (always top-level positive conjuncts) or when there is no pass.
	Complete bool
	// Dropped lists the terms skipped because IMAP cannot express them. Each is
	// a positive top-level conjunct, so dropping only widens the candidate set.
	Dropped []string
}

// IMAP translates the query for the server pass (SPEC §11.2).
func (q *Query) IMAP() ServerPlan {
	b := &imapBuilder{}

	// The folder scope is the top-level positive one; the criteria keep only
	// non-scope terms, since folder choice is the caller's SELECT (plan §2).
	for _, s := range topScopes(q.Root) {
		b.addScope(s)
	}

	crit, ok := b.compile(stripTopScopes(q.Root), true)

	// With no positive folder scope the server pass runs over the default set:
	// all mail minus junk and trash (SPEC §11.1).
	if len(b.scope.Roles) == 0 && len(b.scope.Labels) == 0 && !b.scope.Anywhere {
		b.scope.Default = true
	}

	plan := ServerPlan{Scope: b.scope, Dropped: b.dropped}

	if !ok {
		// No sound pass: drop the criteria so a caller cannot run a wrong one.
		plan.ServerPass = false
		plan.Complete = false
		plan.Criteria = Criteria{}

		return plan
	}

	plan.Criteria = crit
	plan.ServerPass = true
	plan.Complete = len(b.dropped) == 0

	return plan
}

// imapBuilder accumulates the dropped terms and scope while compiling.
type imapBuilder struct {
	dropped []string
	scope   ScopeSpec
}

// compile translates one node. dropSafe is true in a positive top-level
// conjunct, where skipping an unexpressible term only widens the result. It
// returns ok=false when a term cannot be expressed in a position where dropping
// it would be unsound, which refuses the whole pass.
func (b *imapBuilder) compile(n Node, dropSafe bool) (Criteria, bool) {
	switch v := n.(type) {
	case *And:
		return b.compileAnd(v.Children, dropSafe)
	case *Or:
		var out Criteria

		for _, child := range v.Children {
			crit, ok := b.compile(child, false)
			if !ok {
				return Criteria{}, false
			}

			out = orFold(out, crit)
		}

		return out, true
	case *Not:
		crit, ok := b.compile(v.Child, false)
		if !ok {
			return Criteria{}, false
		}

		if crit.empty() {
			// A negated empty criterion would be "NOT ALL", which some servers
			// reject; there is nothing sound to send.
			return Criteria{}, false
		}

		return Criteria{Not: []Criteria{crit}}, true
	case *Scope:
		// A scope not at the top level (under OR or a group) is a per-folder
		// test the caller's single-folder search cannot express soundly.
		return Criteria{}, false
	case *Text:
		return Criteria{Text: []string{v.Value}}, true
	case *Field:
		return b.compileField(v)
	case *Flag:
		return compileFlag(v), true
	case *Date:
		return compileDate(v), true
	case *Size:
		// A zero threshold cannot be expressed: the keys are omitted when zero,
		// so `larger:0` would send no key at all (the server returns
		// everything) while `smaller:0` matches nothing locally. Treat it as an
		// unexpressible term, like has:attachment: safe to drop in a positive
		// conjunct (the local check still applies), unsound under OR/negation.
		if v.Bytes == 0 {
			if dropSafe {
				b.dropped = append(b.dropped, n.String())

				return Criteria{}, true
			}

			return Criteria{}, false
		}

		if v.Kind == SizeLarger {
			return Criteria{Larger: v.Bytes}, true
		}

		return Criteria{Smaller: v.Bytes}, true
	case *MessageID:
		return Criteria{Header: []HeaderField{{Key: "Message-ID", Value: v.Value}}}, true
	case *HasAttachment, *Filename, *Nothing:
		if dropSafe {
			b.dropped = append(b.dropped, n.String())

			return Criteria{}, true
		}

		return Criteria{}, false
	default:
		if dropSafe {
			b.dropped = append(b.dropped, n.String())

			return Criteria{}, true
		}

		return Criteria{}, false
	}
}

// compileAnd intersects child criteria. A nested And inside a positive top-level
// conjunct stays drop-safe; an And reached under OR/Not is not.
func (b *imapBuilder) compileAnd(children []Node, dropSafe bool) (Criteria, bool) {
	var out Criteria

	for _, child := range children {
		crit, ok := b.compile(child, dropSafe)
		if !ok {
			return Criteria{}, false
		}

		out = mergeCriteria(out, crit)
	}

	return out, true
}

// compileField expresses header terms. from:, to:, cc:, bcc: and subject: all
// become HEADER keys; all are IMAP-expressible, including bcc: (which the cache
// does not store, so the server pass is the only local source of bcc matches).
func (b *imapBuilder) compileField(f *Field) (Criteria, bool) {
	key := ""

	switch f.Kind {
	case FieldFrom:
		key = "From"
	case FieldTo:
		key = "To"
	case FieldCc:
		key = "Cc"
	case FieldBcc:
		key = "Bcc"
	case FieldSubject:
		key = "Subject"
	}

	if key == "" {
		return Criteria{}, false
	}

	return Criteria{Header: []HeaderField{{Key: key, Value: f.Value}}}, true
}

// compileFlag maps a flag term onto IMAP flag keys: is:read needs \Seen,
// is:unread forbids it, is:starred needs \Flagged (SPEC §11.2).
func compileFlag(f *Flag) Criteria {
	switch f.Kind {
	case FlagRead:
		return Criteria{Flags: []string{`\Seen`}}
	case FlagStarred:
		return Criteria{Flags: []string{`\Flagged`}}
	default:
		return Criteria{NotFlags: []string{`\Seen`}}
	}
}

// compileDate maps both absolute and relative date terms onto SINCE/BEFORE.
func compileDate(d *Date) Criteria {
	switch d.Kind {
	case DateBefore:
		return Criteria{Before: d.Time}
	case DateAfter:
		return Criteria{Since: d.Time}
	case DateOlderThan:
		return Criteria{Before: d.Cutoff}
	default:
		return Criteria{Since: d.Cutoff}
	}
}

// addScope records a top-level folder scope for the caller's folder choice.
func (b *imapBuilder) addScope(s *Scope) {
	switch s.Kind {
	case ScopeAnywhere:
		b.scope.Anywhere = true
	case ScopeRole:
		b.scope.Roles = append(b.scope.Roles, s.Role)
	case ScopeLabel:
		b.scope.Labels = append(b.scope.Labels, s.Label)
	}
}

// mergeCriteria intersects two criteria into one, appending each key (IMAP
// treats multiple keys of the same kind as AND). The scalar range keys keep the
// tighter bound, matching how the SQL side ANDs duplicate date/size terms (and
// go-imap's own intersectSince/intersectBefore): Since and Larger take the
// maximum, Before and Smaller the minimum. Overwriting with the last term would
// silently drop a positive conjunct and let the server pass return a superset
// while reporting Complete (review B2).
func mergeCriteria(a, b Criteria) Criteria {
	a.Text = append(a.Text, b.Text...)
	a.Body = append(a.Body, b.Body...)
	a.Header = append(a.Header, b.Header...)
	a.Flags = append(a.Flags, b.Flags...)
	a.NotFlags = append(a.NotFlags, b.NotFlags...)
	a.Not = append(a.Not, b.Not...)
	a.Or = append(a.Or, b.Or...)

	// Since: the later instant is the tighter lower bound.
	if !b.Since.IsZero() && (a.Since.IsZero() || b.Since.After(a.Since)) {
		a.Since = b.Since
	}

	// Before: the earlier instant is the tighter upper bound.
	if !b.Before.IsZero() && (a.Before.IsZero() || b.Before.Before(a.Before)) {
		a.Before = b.Before
	}

	// Larger: the bigger threshold is the tighter lower bound.
	if b.Larger != 0 && (a.Larger == 0 || b.Larger > a.Larger) {
		a.Larger = b.Larger
	}

	// Smaller: the smaller threshold is the tighter upper bound.
	if b.Smaller != 0 && (a.Smaller == 0 || b.Smaller < a.Smaller) {
		a.Smaller = b.Smaller
	}

	return a
}

// orFold combines an accumulated OR with a new operand, nesting right so any
// number of operands fits IMAP's binary OR. The first operand of an empty
// accumulator is the operand itself.
func orFold(acc, operand Criteria) Criteria {
	if acc.empty() {
		return operand
	}

	return Criteria{Or: [][2]Criteria{{acc, operand}}}
}

// String renders a criteria for goldens and debugging, listing each key the way
// an IMAP SEARCH command would.
func (c Criteria) String() string {
	parts := make([]string, 0, 8)

	for _, t := range c.Text {
		parts = append(parts, "TEXT "+quoteArg(t))
	}

	for _, t := range c.Body {
		parts = append(parts, "BODY "+quoteArg(t))
	}

	for _, h := range c.Header {
		parts = append(parts, "HEADER "+h.Key+" "+quoteArg(h.Value))
	}

	if !c.Since.IsZero() {
		parts = append(parts, "SINCE "+c.Since.Format(imapDateLayout))
	}

	if !c.Before.IsZero() {
		parts = append(parts, "BEFORE "+c.Before.Format(imapDateLayout))
	}

	if c.Larger != 0 {
		parts = append(parts, "LARGER "+itoa(c.Larger))
	}

	if c.Smaller != 0 {
		parts = append(parts, "SMALLER "+itoa(c.Smaller))
	}

	parts = append(parts, c.Flags...)

	for _, f := range c.NotFlags {
		parts = append(parts, "UN"+strings.TrimPrefix(f, `\`))
	}

	for _, n := range c.Not {
		parts = append(parts, "NOT ("+n.String()+")")
	}

	for _, or := range c.Or {
		parts = append(parts, "OR ("+or[0].String()+") ("+or[1].String()+")")
	}

	return strings.Join(parts, " ")
}

// imapDateLayout is the day-granular IMAP SEARCH date syntax (RFC 3501
// date-text). Criteria.String renders each date in the time's own zone, so an
// absolute before:/after: typed for a calendar day in Options.Location is sent
// as that same day (go-imap formats the time it is given without converting
// zones either).
const imapDateLayout = "02-Jan-2006"

// quoteArg quotes an argument the way IMAP does.
func quoteArg(s string) string { return `"` + strings.ReplaceAll(s, `"`, `\"`) + `"` }

// itoa renders an int64 without importing strconv into the goldens' hot path.
func itoa(n int64) string {
	if n == 0 {
		return "0"
	}

	neg := n < 0
	if neg {
		n = -n
	}

	var buf [20]byte

	i := len(buf)

	for n > 0 {
		i--
		buf[i] = byte('0' + n%10)
		n /= 10
	}

	if neg {
		i--
		buf[i] = '-'
	}

	return string(buf[i:])
}
