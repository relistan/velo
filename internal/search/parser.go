package search

import (
	"math"
	"strconv"
	"strings"
	"time"
)

// This file turns the token list into the tree. Parsing is total (SPEC §11.1,
// plan §1): every input produces a tree, and anything the parser does not
// recognise becomes a text term carrying the exact source text the user typed.
//
// # Grammar
//
//	query   := expr
//	expr    := conj ( OR conj )*
//	conj    := unary+                      (implicit AND between adjacent terms)
//	unary   := '-' unary | primary
//	primary := '(' expr ')' | term
//
// OR binds looser than the implicit AND, so `a b OR c` is `(a AND b) OR c`, as
// in Gmail. A stray `)` at the top level is skipped rather than dropping the
// terms around it; an unclosed `(` runs to the end of the query.

// Options carries the injected clock and calendar zone (plan §2). There is no
// ambient time: relative dates resolve against Now and absolute dates resolve
// in Location.
type Options struct {
	// Now is the reference instant for older_than:/newer_than:. A zero Now is
	// resolved as the Unix epoch, which keeps the package deterministic; the
	// caller should always pass its own clock.
	Now time.Time
	// Location is the calendar zone for before:/after:. A nil Location is UTC.
	Location *time.Location
}

// withDefaults fills unset options so every path is deterministic.
func (o Options) withDefaults() Options {
	if o.Now.IsZero() {
		o.Now = time.Unix(0, 0).UTC()
	}

	if o.Location == nil {
		o.Location = time.UTC
	}

	return o
}

// Query is a parsed search. Root is always an *And node, possibly empty.
type Query struct {
	Root  Node
	input string
	opts  Options
}

// Parse parses a query string. It never fails: an empty query, an unknown
// operator, a malformed value, a lone '-' or an unbalanced parenthesis all
// produce a usable tree (SPEC §11.1, plan §2).
func Parse(text string, opts Options) *Query {
	p := &parser{tokens: lex(text), opts: opts.withDefaults()}

	return &Query{Root: p.parseAll(), input: text, opts: p.opts}
}

// String renders the canonical query syntax; Parse(String(q)) has the same
// tree as q (plan §5).
func (q *Query) String() string {
	if q == nil || q.Root == nil {
		return ""
	}

	return q.Root.String()
}

// Input returns the query as the user typed it.
func (q *Query) Input() string { return q.input }

// parser walks the token list.
type parser struct {
	tokens []token
	pos    int
	opts   Options
}

// eof, and the two token predicates the grammar needs.
func (p *parser) peek() (token, bool) {
	if p.pos >= len(p.tokens) {
		return token{}, false
	}

	return p.tokens[p.pos], true
}

// next consumes and returns one token.
func (p *parser) next() token {
	t := p.tokens[p.pos]
	p.pos++

	return t
}

// parseAll parses the whole token list. A stray top-level ')' is skipped so it
// cannot swallow the terms after it. A top-level And's children are spliced in
// so one query has one root And, not nested Ands (which would hide top-level
// scopes from the SQL/IMAP translators).
func (p *parser) parseAll() Node {
	var children []Node

	for {
		t, ok := p.peek()
		if !ok {
			break
		}

		if t.kind == tokRParen {
			p.next()

			continue
		}

		before := p.pos

		if node := p.parseExpr(); node != nil {
			if a, ok := node.(*And); ok {
				children = append(children, a.Children...)
			} else {
				children = append(children, node)
			}
		}

		if p.pos == before { // defensive: never loop on a token the grammar skips
			p.next()
		}
	}

	return &And{Children: children}
}

// parseExpr parses one OR expression, flattening `a OR b OR c` into one Or.
func (p *parser) parseExpr() Node {
	operands := nonEmpty(p.parseConj())

	for {
		t, ok := p.peek()
		if !ok || t.kind != tokOr {
			break
		}

		p.next()
		operands = append(operands, nonEmpty(p.parseConj())...)
	}

	return orNode(operands)
}

// parseConj parses a run of terms joined by the implicit AND.
func (p *parser) parseConj() []Node {
	var children []Node

	for {
		t, ok := p.peek()
		if !ok || t.kind == tokRParen || t.kind == tokOr {
			break
		}

		before := p.pos

		if node := p.parseUnary(); node != nil {
			children = append(children, node)
		}

		if p.pos == before {
			p.next()
		}
	}

	return children
}

// parseUnary parses a possibly-negated primary. A '-' with nothing after it
// contributes nothing, so `foo -` still searches `foo`.
func (p *parser) parseUnary() Node {
	t, ok := p.peek()
	if !ok {
		return nil
	}

	if t.kind == tokMinus {
		p.next()

		child := p.parseUnary()
		if child == nil {
			return nil
		}

		return &Not{Child: child}
	}

	return p.parsePrimary()
}

// parsePrimary parses a group or a single term.
func (p *parser) parsePrimary() Node {
	t, ok := p.peek()
	if !ok {
		return nil
	}

	switch t.kind {
	case tokLParen:
		p.next()

		node := p.parseExpr()

		if after, ok := p.peek(); ok && after.kind == tokRParen {
			p.next()
		}

		return node
	case tokRParen, tokOr, tokMinus:
		return nil
	case tokPhrase:
		p.next()

		return textNode(t, true)
	case tokField:
		p.next()

		return p.fieldNode(t)
	default:
		p.next()

		return textNode(t, false)
	}
}

// textNode builds a text term, dropping an empty one.
func textNode(t token, phrase bool) Node {
	if t.value == "" {
		return nil
	}

	return &Text{Value: t.value, Phrase: phrase || t.quoted}
}

// fieldNode maps a `name:value` token onto an operator, falling back to a text
// term holding the whole token when the name or value is not understood
// (SPEC §11.1: unknown operators are text, never errors).
func (p *parser) fieldNode(t token) Node {
	name, value := t.field, t.value

	// An empty value, or a value that is itself a dangling operator (`from:to:`),
	// has nothing useful to match: search the whole typed token as text
	// (plan §3).
	if value == "" || strings.HasSuffix(value, ":") {
		return textNode(token{value: t.raw}, needsQuote(t.raw))
	}

	switch name {
	case "from":
		return &Field{Kind: FieldFrom, Value: value, Phrase: t.quoted}
	case "to":
		return &Field{Kind: FieldTo, Value: value, Phrase: t.quoted}
	case "cc":
		return &Field{Kind: FieldCc, Value: value, Phrase: t.quoted}
	case "bcc":
		return &Field{Kind: FieldBcc, Value: value, Phrase: t.quoted}
	case "subject":
		return &Field{Kind: FieldSubject, Value: value, Phrase: t.quoted}
	case "has":
		if strings.EqualFold(value, "attachment") {
			return &HasAttachment{}
		}
	case "filename":
		return &Filename{Value: value}
	case "is":
		if kind, ok := flagByName(value); ok {
			return &Flag{Kind: kind}
		}
	case "in":
		return scopeNode(value)
	case "label":
		return &Scope{Kind: ScopeLabel, Label: value}
	case "before", "after":
		if day, ok := parseDay(value, p.opts.Location); ok {
			kind := DateBefore
			if name == "after" {
				kind = DateAfter
			}

			return &Date{Kind: kind, Time: day}
		}
	case "older_than", "newer_than":
		if days, ok := parseRelative(value); ok {
			kind := DateOlderThan
			if name == "newer_than" {
				kind = DateNewerThan
			}

			cutoff := p.opts.Now.Add(-time.Duration(days) * 24 * time.Hour)

			return &Date{Kind: kind, Cutoff: cutoff, Days: days, Value: value}
		}
	case "larger", "smaller":
		if bytes, ok := parseSize(value); ok {
			kind := SizeLarger
			if name == "smaller" {
				kind = SizeSmaller
			}

			return &Size{Kind: kind, Bytes: bytes, Value: value}
		}
	case "rfc822msgid":
		return &MessageID{Value: value}
	}

	// Unknown operator or unusable value: the whole token is text.
	return textNode(token{value: t.raw}, needsQuote(t.raw))
}

// scopeNode maps an `in:` value onto a role, a folder name or anywhere.
func scopeNode(value string) Node {
	switch strings.ToLower(value) {
	case "anywhere":
		return &Scope{Kind: ScopeAnywhere}
	case "inbox":
		return &Scope{Kind: ScopeRole, Role: roleInbox}
	case "sent":
		return &Scope{Kind: ScopeRole, Role: roleSent}
	case "drafts":
		return &Scope{Kind: ScopeRole, Role: roleDrafts}
	case "spam":
		return &Scope{Kind: ScopeRole, Role: roleJunk}
	case "trash":
		return &Scope{Kind: ScopeRole, Role: roleTrash}
	case "junk":
		// Accept the internal name as an alias for `in:spam`.
		return &Scope{Kind: ScopeRole, Role: roleJunk}
	default:
		// Gmail also accepts a folder name after `in:`; that is the same
		// comparison `label:` makes (SPEC §11.1).
		return &Scope{Kind: ScopeLabel, Label: value}
	}
}

// flagByName maps an `is:` value onto a flag.
func flagByName(value string) (FlagKind, bool) {
	switch strings.ToLower(value) {
	case "unread":
		return FlagUnread, true
	case "read":
		return FlagRead, true
	case "starred":
		return FlagStarred, true
	default:
		return 0, false
	}
}

// parseDay parses an absolute date (`YYYY/MM/DD`, also accepting
// `YYYY-MM-DD`) as midnight in loc.
func parseDay(value string, loc *time.Location) (time.Time, bool) {
	v := strings.ReplaceAll(value, "-", "/")

	parts := strings.Split(v, "/")
	if len(parts) != 3 {
		return time.Time{}, false
	}

	year, err := strconv.Atoi(parts[0])
	if err != nil || year < 1 || year > 9999 {
		return time.Time{}, false
	}

	month, err := strconv.Atoi(parts[1])
	if err != nil || month < 1 || month > 12 {
		return time.Time{}, false
	}

	day, err := strconv.Atoi(parts[2])
	if err != nil || day < 1 {
		return time.Time{}, false
	}

	t := time.Date(year, time.Month(month), day, 0, 0, 0, 0, loc)
	// time.Date normalizes an out-of-range day (Feb 31 → Mar 3); reject that
	// rather than silently searching a different day.
	if t.Day() != day || int(t.Month()) != month {
		return time.Time{}, false
	}

	return t, true
}

// daysPerUnit fixes the relative-date units: w is a week, m a 30-day month and
// y a 365-day year, so a relative query never depends on the calendar (plan
// §2, doc.go).
var daysPerUnit = map[byte]int{'d': 1, 'w': 7, 'm': 30, 'y': 365} //nolint:gochecknoglobals // immutable unit table

// maxRelativeDays bounds a relative age so the day count and the instant cutoff
// cannot overflow (a day is 24h; 100 years is far past any real mail).
const maxRelativeDays = 36600

// parseRelative parses `7d`, `2m`, `1y` or `3w` into a day count.
func parseRelative(value string) (int, bool) {
	if len(value) < 2 {
		return 0, false
	}

	unit := lowerByte(value[len(value)-1])
	per, ok := daysPerUnit[unit]
	if !ok {
		return 0, false
	}

	n, err := strconv.Atoi(value[:len(value)-1])
	if err != nil || n < 0 {
		return 0, false
	}

	// Guard the multiplication: a huge count would wrap the day total and the
	// time.Duration cutoff, searching the wrong instant (review note 7).
	if per != 0 && n > maxRelativeDays/per {
		return 0, false
	}

	return n * per, true
}

// parseSize parses `200K`, `5M`, `1G` or a bare byte count. The suffixes are
// binary (1K = 1024), as in Gmail (doc.go).
func parseSize(value string) (int64, bool) {
	if value == "" {
		return 0, false
	}

	mult := int64(1)
	last := lowerByte(value[len(value)-1])

	if last == 'b' && len(value) > 1 {
		value = value[:len(value)-1]
		last = lowerByte(value[len(value)-1])
	}

	switch last {
	case 'k':
		mult = 1 << 10
	case 'm':
		mult = 1 << 20
	case 'g':
		mult = 1 << 30
	}

	if mult != 1 {
		value = value[:len(value)-1]
	}

	n, err := strconv.ParseInt(value, 10, 64)
	if err != nil || n < 0 {
		return 0, false
	}

	// Guard the multiplication: a huge but valid count would wrap the byte total
	// and print a negative threshold (review note 1). Treat it as unparseable so
	// the token falls back to text, as a malformed value does.
	if mult > 1 && n > math.MaxInt64/mult {
		return 0, false
	}

	return n * mult, true
}

// lowerByte lowercases one ASCII byte.
func lowerByte(b byte) byte {
	if b >= 'A' && b <= 'Z' {
		return b + ('a' - 'A')
	}

	return b
}

// andNode builds the conjunction of a child list, flattening nested Ands and
// collapsing a single child so the tree is normalized: Parse(String(q)) is
// structurally q (plan §5). An empty list is an And with no children, which
// matches everything in scope.
func andNode(children []Node) Node {
	flat := make([]Node, 0, len(children))

	for _, child := range children {
		if a, ok := child.(*And); ok {
			flat = append(flat, a.Children...)

			continue
		}

		flat = append(flat, child)
	}

	switch len(flat) {
	case 0:
		return &And{}
	case 1:
		return flat[0]
	default:
		return &And{Children: flat}
	}
}

// orNode collapses OR operands, dropping empty ones and flattening to the
// single operand when only one survives.
func orNode(operands []Node) Node {
	switch len(operands) {
	case 0:
		return &And{}
	case 1:
		return operands[0]
	default:
		return &Or{Children: operands}
	}
}

// nonEmpty wraps a parsed conjunction as one operand, or nothing when it holds
// no terms (so `foo OR` and a stray `OR` do not turn into "match everything").
func nonEmpty(children []Node) []Node {
	node := andNode(children)

	if a, ok := node.(*And); ok && len(a.Children) == 0 {
		return nil
	}

	return []Node{node}
}
