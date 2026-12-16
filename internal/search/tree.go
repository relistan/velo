package search

import (
	"fmt"
	"strings"
	"time"
)

// This file holds the expression tree (SPEC §11.1): a small set of nodes, all
// built by Parse. Everything downstream — SQL, IMAP, String — walks this tree
// and nothing else.

// Node is one node of a parsed query.
type Node interface {
	// String renders the node in the canonical query syntax.
	String() string

	node()
}

// And matches when every child matches.
type And struct{ Children []Node }

// Or matches when any child matches.
type Or struct{ Children []Node }

// Not inverts its child.
type Not struct{ Child Node }

// Text matches a word or phrase anywhere the FTS index records text: subject,
// participants and body (SPEC §11.1).
type Text struct {
	Value  string
	Phrase bool // the query used "quotes"
}

// FieldKind is which header an Address or Subject terms searches.
type FieldKind int

// The header fields `from:`, `to:`, `cc:`, `bcc:` and `subject:` search.
const (
	FieldFrom FieldKind = iota
	FieldTo
	FieldCc
	FieldBcc
	FieldSubject
)

// fieldNames maps a FieldKind to its query spelling.
var fieldNames = map[FieldKind]string{ //nolint:gochecknoglobals // immutable name table
	FieldFrom:    "from",
	FieldTo:      "to",
	FieldCc:      "cc",
	FieldBcc:     "bcc",
	FieldSubject: "subject",
}

// Field matches one header: an address/name (from:, to:, cc:, bcc:) or the
// subject (subject:).
type Field struct {
	Kind   FieldKind
	Value  string
	Phrase bool
}

// HasAttachment matches a message carrying an attachment.
type HasAttachment struct{}

// Filename matches an attachment's file name.
type Filename struct{ Value string }

// FlagKind is which message flag an Is term tests.
type FlagKind int

// The `is:` values SPEC §11.1 lists.
const (
	FlagUnread FlagKind = iota
	FlagRead
	FlagStarred
)

// flagNames maps a FlagKind to its query spelling.
var flagNames = map[FlagKind]string{FlagUnread: "unread", FlagRead: "read", FlagStarred: "starred"} //nolint:gochecknoglobals // immutable name table

// Flag is `is:unread`, `is:read` or `is:starred`.
type Flag struct{ Kind FlagKind }

// ScopeKind is the folder scope an In term names: a role, a folder name, or
// anywhere.
type ScopeKind int

// The scope spellings: a role (`in:inbox`), a folder by name (`label:`,
// `in:<name>`) or everything (`in:anywhere`).
const (
	ScopeRole ScopeKind = iota
	ScopeLabel
	ScopeAnywhere
)

// Scope narrows a query to a folder. Several scopes in one query union (plan
// §2), and the default when none is given is all mail minus junk and trash.
type Scope struct {
	Kind  ScopeKind
	Role  string // role spelling as typed, lowercased (ScopeRole)
	Label string // folder name as typed (ScopeLabel)
}

// DateKind is the shape of a date term.
type DateKind int

// The date terms: absolute `before:`/`after:` and relative
// `older_than:`/`newer_than:`.
const (
	DateBefore    DateKind = iota // before:YYYY/MM/DD
	DateAfter                     // after:YYYY/MM/DD
	DateOlderThan                 // older_than:7d
	DateNewerThan                 // newer_than:7d
)

// Date resolves to a bound time range. For the absolute kinds, Time is the
// parsed calendar day in Options.Location and the comparison is strict
// (before:) or inclusive (after:). For the relative kinds, Cutoff is the instant
// Days days before Options.Now (resolved at parse time, so the translation holds
// no clock).
type Date struct {
	Kind   DateKind
	Time   time.Time
	Cutoff time.Time
	Days   int
	Value  string // the value as typed, for String()
}

// SizeKind is `larger:` (greater than) or `smaller:` (less than).
type SizeKind int

// The two size comparisons.
const (
	SizeLarger SizeKind = iota
	SizeSmaller
)

// Size matches a message's total size in bytes.
type Size struct {
	Kind  SizeKind
	Bytes int64
	Value string // the value as typed, for String()
}

// MessageID matches an RFC 822 Message-ID.
type MessageID struct{ Value string }

// Nothing matches no message. It is the translation of a term that cannot be
// evaluated where it is asked for — `bcc:` locally, which the cache does not
// store — so the caller can report the query as requiring a server pass rather
// than silently matching everything.
type Nothing struct{ Reason string }

func (*And) node()           {}
func (*Or) node()            {}
func (*Not) node()           {}
func (*Text) node()          {}
func (*Field) node()         {}
func (*HasAttachment) node() {}
func (*Filename) node()      {}
func (*Flag) node()          {}
func (*Scope) node()         {}
func (*Date) node()          {}
func (*Size) node()          {}
func (*MessageID) node()     {}
func (*Nothing) node()       {}

// String renders a node canonically: the same query parses back to the same
// tree (plan §5). An OR child of an AND is parenthesized so the grouping
// survives a re-parse; a bare AND or NOT child needs none.
func (n *And) String() string {
	return joinNodes(n.Children, " ", func(c Node) bool {
		_, isOr := c.(*Or)
		return isOr
	})
}

// String renders an OR: its operands are always parenthesized so a nested OR or
// AND re-parses with the same shape.
func (n *Or) String() string { return joinNodes(n.Children, " OR ", compound) }

// String renders a negation, quoting a phrase or grouping a compound operand.
func (n *Not) String() string {
	switch child := n.Child.(type) {
	case *And, *Or:
		return "-(" + child.String() + ")"
	default:
		return "-" + child.String()
	}
}

// String renders a text term, quoting it when the query did or when it must be
// quoted to parse back as one term.
func (n *Text) String() string { return renderValue(n.Value, n.Phrase, false) }

// String renders a header field term.
func (n *Field) String() string {
	return fieldNames[n.Kind] + ":" + renderValue(n.Value, n.Phrase, true)
}

// String renders `has:attachment`.
func (*HasAttachment) String() string { return "has:attachment" }

// String renders a filename term.
func (n *Filename) String() string { return "filename:" + renderValue(n.Value, false, true) }

// String renders a flag term.
func (n *Flag) String() string { return "is:" + flagNames[n.Kind] }

// roleDisplay maps an internal role onto the query spelling users type.
var roleDisplay = map[string]string{ //nolint:gochecknoglobals // immutable name table
	roleInbox:   "inbox",
	roleSent:    "sent",
	roleDrafts:  "drafts",
	roleJunk:    "spam",
	roleTrash:   "trash",
	roleArchive: "archive",
	roleAll:     "all",
}

// String renders a folder scope.
func (n *Scope) String() string {
	switch n.Kind {
	case ScopeAnywhere:
		return "in:anywhere"
	case ScopeLabel:
		return "label:" + renderValue(n.Label, needsQuote(n.Label), true)
	default:
		word := n.Role
		if display, ok := roleDisplay[n.Role]; ok {
			word = display
		}

		return "in:" + word
	}
}

// String renders a date term.
func (n *Date) String() string {
	switch n.Kind {
	case DateBefore:
		return "before:" + n.Time.Format("2006/01/02")
	case DateAfter:
		return "after:" + n.Time.Format("2006/01/02")
	case DateOlderThan:
		return "older_than:" + n.Value
	default:
		return "newer_than:" + n.Value
	}
}

// String renders a size term.
func (n *Size) String() string {
	if n.Kind == SizeLarger {
		return "larger:" + n.Value
	}

	return "smaller:" + n.Value
}

// String renders a Message-ID term, keeping the angle brackets the user typed
// and quoting a value that would otherwise re-parse as several terms or as a
// different one (a space, a quote, a paren).
func (n *MessageID) String() string { return "rfc822msgid:" + renderValue(n.Value, false, true) }

// String renders a never-matching term as the term it stood for.
func (n *Nothing) String() string { return "none:" + n.Reason }

// joinNodes renders children with sep, parenthesizing a child when wrap reports
// it needs parens to re-parse as one operand.
func joinNodes(children []Node, sep string, wrap func(Node) bool) string {
	parts := make([]string, 0, len(children))

	for _, child := range children {
		s := child.String()
		if wrap != nil && wrap(child) {
			s = "(" + s + ")"
		}

		parts = append(parts, s)
	}

	return strings.Join(parts, sep)
}

// compound reports whether a node has child structure that needs parens to
// re-parse as one operand.
func compound(n Node) bool {
	switch v := n.(type) {
	case *And:
		return len(v.Children) > 1
	case *Or:
		return true
	case *Not:
		return compound(v.Child)
	default:
		return false
	}
}

// renderValue renders a value, quoting it when it was quoted, when force says
// the value position needs it, or when it could not otherwise lex as one term.
func renderValue(value string, quoted, force bool) string {
	if quoted || (force && needsQuote(value)) {
		return quote(value)
	}

	return value
}

// needsQuote reports whether a value must be quoted to lex as a single value:
// empty, holding whitespace, a quote, or a character the lexer treats as
// structure.
func needsQuote(value string) bool {
	if value == "" {
		return true
	}

	return strings.ContainsAny(value, " \t\r\n\"()")
}

// quote wraps value in quotes, doubling internal quotes.
func quote(value string) string { return `"` + strings.ReplaceAll(value, `"`, `""`) + `"` }

// debugString renders a tree's type and value structure, for tests: two trees
// are structurally equal exactly when their debug strings match.
func debugString(n Node) string {
	if n == nil {
		return "<nil>"
	}

	switch v := n.(type) {
	case *And:
		return fmt.Sprintf("And(%s)", debugChildren(v.Children))
	case *Or:
		return fmt.Sprintf("Or(%s)", debugChildren(v.Children))
	case *Not:
		return fmt.Sprintf("Not(%s)", debugString(v.Child))
	case *Text:
		return fmt.Sprintf("Text(%q,%v)", v.Value, v.Phrase)
	case *Field:
		return fmt.Sprintf("Field(%d,%q,%v)", v.Kind, v.Value, v.Phrase)
	case *HasAttachment:
		return "HasAttachment()"
	case *Filename:
		return fmt.Sprintf("Filename(%q)", v.Value)
	case *Flag:
		return fmt.Sprintf("Flag(%d)", v.Kind)
	case *Scope:
		return fmt.Sprintf("Scope(%d,%q,%q)", v.Kind, v.Role, v.Label)
	case *Date:
		return fmt.Sprintf("Date(%d,%q,%q,%d,%q)", v.Kind,
			v.Time.Format(time.RFC3339), v.Cutoff.Format(time.RFC3339), v.Days, v.Value)
	case *Size:
		return fmt.Sprintf("Size(%d,%d,%q)", v.Kind, v.Bytes, v.Value)
	case *MessageID:
		return fmt.Sprintf("MessageID(%q)", v.Value)
	case *Nothing:
		return fmt.Sprintf("Nothing(%q)", v.Reason)
	default:
		return fmt.Sprintf("%T(%v)", n, n)
	}
}

// debugChildren renders a slice of children for debugString.
func debugChildren(children []Node) string {
	parts := make([]string, 0, len(children))

	for _, child := range children {
		parts = append(parts, debugString(child))
	}

	return strings.Join(parts, ",")
}

// Folder role spellings, matching store.Role* / imapc's role names (SPEC §8.1).
// They are repeated here rather than imported: this package is pure (SPEC §2)
// and the SQL alias contract is documented on Clause instead.
const (
	roleInbox   = "inbox"
	roleSent    = "sent"
	roleDrafts  = "drafts"
	roleJunk    = "junk"
	roleTrash   = "trash"
	roleArchive = "archive"
	roleAll     = "all"
)

// DebugString renders a tree's structure for tests: two trees are structurally
// equal exactly when their debug strings match.
func DebugString(n Node) string { return debugString(n) }
