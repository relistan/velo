package search

import (
	"encoding/json"
	"fmt"
	"strings"
)

// This file compiles a parsed query into one SQL predicate over the cache
// (SPEC §11.2, plan §2).
//
// # Alias contract
//
// The emitted clause is written for a message row aliased m with its folder
// aliased f, exactly the join the list queries already use:
//
//	messages m JOIN folders f ON f.id = m.folder_id
//
// The clause is a predicate on that row alone: it never names threads, bodies or
// parts as the driving table, and it never adds its own joins at the top level.
// The caller embeds it as
//
//	WHERE <Clause.SQL> AND m.pending = ''
//
// binding Clause.Args in order. 029 does exactly that beside the pending-marker
// filter; no other translation is needed.
//
// # Injection safety
//
// User input is only ever a bound argument. Text leaves become an FTS rowid
// subquery whose MATCH value is a quoted phrase, so quotes, '*', NEAR, AND and
// ':' inside a query are literal text rather than FTS syntax; every other
// predicate binds its value with '?'. Statement text is never built from the
// query (plan §3).

// Clause is one SQL predicate and the arguments to bind for its '?' markers, in
// order.
type Clause struct {
	SQL  string
	Args []any
}

// String renders the clause with its arguments, for goldens and debugging.
func (c Clause) String() string {
	args := make([]string, 0, len(c.Args))

	for _, a := range c.Args {
		switch v := a.(type) {
		case string:
			args = append(args, fmt.Sprintf("%q", v))
		case int64:
			args = append(args, fmt.Sprintf("%d", v))
		default:
			args = append(args, fmt.Sprintf("%v", a))
		}
	}

	return c.SQL + " [" + strings.Join(args, " ") + "]"
}

// SQL compiles the query to a cache predicate. An empty query yields "1=1": it
// matches everything in scope, which for the default scope is all mail except
// junk and trash.
func (q *Query) SQL() Clause {
	tree, args := compileNode(stripTopScopes(q.Root), guard{})

	return q.scoped(tree, args)
}

// SQLWithHits compiles the query once the server has answered it: hits are the
// cache row ids of the server's matches. A row matches when the local predicate
// does, or when it is a hit that also satisfies the terms only the cache applies
// (top-level conjuncts with no text term, so has:attachment stays exact and a
// just-changed flag takes effect). A negated word only matches locally where
// body text is stored, since the index cannot tell what an uncached body holds.
func (q *Query) SQLWithHits(hits []int64) Clause {
	root := stripTopScopes(q.Root)
	tree, args := compileNode(root, guard{held: true})

	conjuncts := []Node{root}
	if and, ok := root.(*And); ok {
		conjuncts = and.Children
	}

	// Marshalling integers cannot fail; a nil slice must still be an array.
	ids, _ := json.Marshal(append([]int64{}, hits...))

	hit := "m.id IN (SELECT value FROM json_each(?))"
	hitArgs := []any{string(ids)}

	for _, n := range conjuncts {
		if hasTextTerm(n) {
			continue
		}

		local, localArgs := compileNode(n, guard{})
		hit += " AND (" + local + ")"
		hitArgs = append(hitArgs, localArgs...)
	}

	return q.scoped("("+tree+") OR ("+hit+")", append(args, hitArgs...))
}

// scoped narrows a compiled tree to the query's folder scope.
func (q *Query) scoped(tree string, args []any) Clause {
	scope, scopeArgs := q.scopeSQL()

	switch {
	case scope == "":
		return Clause{SQL: tree, Args: args}
	case tree == "1=1":
		// No non-scope terms (or only folder scopes): the scope is the query.
		return Clause{SQL: scope, Args: scopeArgs}
	default:
		return Clause{SQL: "(" + tree + ") AND (" + scope + ")", Args: append(args, scopeArgs...)}
	}
}

// stripTopScopes removes the top-level Scope conjuncts from the tree: they are
// compiled once as the global scope predicate, not again per row. A nested
// scope (inside an OR or a group) is left in place for compileNode.
func stripTopScopes(root Node) Node {
	and, ok := root.(*And)
	if !ok {
		if _, isScope := root.(*Scope); isScope {
			return &And{}
		}

		return root
	}

	kept := make([]Node, 0, len(and.Children))

	for _, child := range and.Children {
		if _, isScope := child.(*Scope); isScope {
			continue
		}

		kept = append(kept, child)
	}

	return &And{Children: kept}
}

// scopeSQL returns the folder-scope predicate: all mail minus junk and trash by
// default, the union of the query's positive folder scopes when it has any, and
// nothing at all for in:anywhere (plan §2).
//
// Only positive top-level scopes reach here, so this predicate is never negated:
// `f.role = ?` is enough, and a role-less folder simply is not in the union.
// Negated and nested scopes compile per row through scopeNodeSQL, which is
// NULL-safe.
func (q *Query) scopeSQL() (string, []any) {
	// A scope narrows the whole query only when it is a top-level conjunct;
	// inside an OR or a negation it is a per-row folder test (compileNode),
	// not a global filter (plan §2).
	scopes := topScopes(q.Root)

	if len(scopes) == 0 {
		// No top-level scope: the default is all mail minus junk and trash,
		// lifted when the query itself names spam, trash or anywhere positively
		// so the per-row scope tests can reach them (`in:spam OR in:trash`). The
		// decision is a tree property, so it does not depend on where the
		// positive term sits among its siblings.
		if liftsJunkTrash(q.Root) {
			return "", nil
		}

		return defaultScopeSQL, nil
	}

	parts := make([]string, 0, len(scopes))

	var args []any

	for _, s := range scopes {
		switch s.Kind {
		case ScopeAnywhere:
			return "", nil
		case ScopeRole:
			parts = append(parts, "f.role = ?")
			args = append(args, s.Role)
		case ScopeLabel:
			parts = append(parts, "lower(f.name) = lower(?)")
			args = append(args, s.Label)
		}
	}

	if len(parts) == 0 {
		return defaultScopeSQL, nil
	}

	return strings.Join(parts, " OR "), args
}

// defaultScopeSQL is the default All Mail scope: everything except junk and
// trash (SPEC §11.1).
const defaultScopeSQL = "(f.role IS NULL OR f.role NOT IN ('" + roleJunk + "', '" + roleTrash + "'))"

// topScopes returns the Scope nodes that are top-level conjuncts: the root
// itself when it is a Scope, or a direct child of the root And. Scopes nested in
// a group or an OR are not global narrowing.
func topScopes(root Node) []*Scope {
	if s, ok := root.(*Scope); ok {
		return []*Scope{s}
	}

	and, ok := root.(*And)
	if !ok {
		return nil
	}

	var out []*Scope

	for _, child := range and.Children {
		if s, ok := child.(*Scope); ok {
			out = append(out, s)
		}
	}

	return out
}

// liftsJunkTrash reports whether the tree positively names junk, trash or
// anywhere, which lifts the default junk/trash exclusion (plan §2, §5). It is
// a pure, order-independent property: any positive position in the tree counts,
// so `-filename:pdf (in:spam OR x)` and `(in:spam OR x) -filename:pdf` reach
// spam alike. A negated scope only restricts rows, so it never lifts.
func liftsJunkTrash(n Node) bool {
	switch v := n.(type) {
	case *And:
		for _, child := range v.Children {
			if liftsJunkTrash(child) {
				return true
			}
		}
	case *Or:
		for _, child := range v.Children {
			if liftsJunkTrash(child) {
				return true
			}
		}
	case *Not:
		// Negation does not widen what the query can reach; a double negation
		// is positive again (`--in:spam`).
		if inner, ok := v.Child.(*Not); ok {
			return liftsJunkTrash(inner.Child)
		}

		return false
	case *Scope:
		if v.Kind == ScopeAnywhere {
			return true
		}

		return v.Kind == ScopeRole && (v.Role == roleJunk || v.Role == roleTrash)
	}

	return false
}

// guard tracks whether a server answer is held and whether a node sits under an
// odd number of negations.
type guard struct{ held, negated bool }

// hasStoredText is true for a row whose body text the index holds.
const hasStoredText = "EXISTS (SELECT 1 FROM bodies b " +
	"WHERE b.message_rowid = m.id AND b.text IS NOT NULL)"

// compileNode renders one node as a SQL predicate and its arguments.
func compileNode(n Node, g guard) (string, []any) {
	switch v := n.(type) {
	case *And:
		return compileAll(v.Children, " AND ", "1=1", g)
	case *Or:
		return compileAll(v.Children, " OR ", "1=0", g)
	case *Not:
		g.negated = !g.negated
		inner, args := compileNode(v.Child, g)

		return "NOT (" + inner + ")", args
	case *Text:
		if g.held && g.negated {
			// The enclosing NOT then requires both no match and stored text.
			return ftsSQL + " OR NOT " + hasStoredText, []any{ftsPhrase("", v.Value)}
		}

		return ftsSQL, []any{ftsPhrase("", v.Value)}
	case *Field:
		return fieldSQL(v)
	case *HasAttachment:
		return hasAttachmentSQL, nil
	case *Filename:
		return filenameSQL, []any{strings.ToLower(v.Value)}
	case *Flag:
		return flagSQL(v.Kind), nil
	case *Scope:
		inner, args := scopeNodeSQL(v)
		return inner, args
	case *Date:
		return dateSQL(v)
	case *Size:
		col := "m.size > ?"
		if v.Kind == SizeSmaller {
			col = "m.size < ?"
		}

		return col, []any{v.Bytes}
	case *MessageID:
		bare := strings.Trim(strings.TrimSpace(v.Value), "<>")

		return messageIDSQL, []any{v.Value, bare}
	case *Nothing:
		return "1=0", nil
	default:
		// Unknown node: match everything rather than silently nothing.
		return "1=1", nil
	}
}

// compileAll joins children with sep, wrapping each child in parentheses. An
// empty child list is emptySQL: "1=1" for AND (nothing to require) and "1=0" for
// OR (nothing to match).
func compileAll(children []Node, sep, emptySQL string, g guard) (string, []any) {
	if len(children) == 0 {
		return emptySQL, nil
	}

	parts := make([]string, 0, len(children))

	var args []any

	for _, child := range children {
		s, a := compileNode(child, g)
		parts = append(parts, "("+s+")")
		args = append(args, a...)
	}

	return strings.Join(parts, sep), args
}

// fieldSQL translates one header term. from:, to: and subject: are FTS columns;
// cc: has no FTS column and searches the cached cc_json; bcc: is never cached
// (SPEC §12.2: Bcc appears only on Drafts and Sent copies), so it matches
// nothing locally and the query is incomplete without a server pass.
func fieldSQL(f *Field) (string, []any) {
	switch f.Kind {
	case FieldFrom:
		return ftsSQL, []any{ftsPhrase("from_text", f.Value)}
	case FieldTo:
		return ftsSQL, []any{ftsPhrase("to_text", f.Value)}
	case FieldSubject:
		return ftsSQL, []any{ftsPhrase("subject", f.Value)}
	case FieldCc:
		return ccSQL, ccArgs(strings.ToLower(f.Value))
	case FieldBcc:
		// Nothing: bcc is not cached (SPEC §12.2), so no local row can prove a
		// match and the query needs the server pass.
		return "1=0", nil
	default:
		return "1=0", nil
	}
}

// SQL fragments. They are constants so a golden diff shows the predicate change
// and no fragment is ever assembled from user input.
const (
	// hasAttachmentSQL matches a message with an attachment: the cached flag, or
	// a named part (which the ingest sets even when the cheap flag is stale).
	hasAttachmentSQL = "m.has_attachment <> 0 OR EXISTS (" +
		"SELECT 1 FROM parts p WHERE p.message_rowid = m.id AND p.filename <> '')"

	// filenameSQL matches an attachment whose name contains the bound value,
	// lowercased in both sides so `filename:pdf` finds `Report.PDF`.
	filenameSQL = "EXISTS (SELECT 1 FROM parts p WHERE p.message_rowid = m.id " +
		"AND p.filename <> '' AND instr(lower(p.filename), ?) > 0)"

	// ccSQL matches a Cc name or address containing the bound value.
	ccSQL = "EXISTS (SELECT 1 FROM json_each(" +
		"CASE WHEN json_valid(m.cc_json) THEN m.cc_json ELSE '[]' END) j " +
		"WHERE instr(lower(COALESCE(json_extract(j.value, '$.addr'), '')), ?) > 0 " +
		"OR instr(lower(COALESCE(json_extract(j.value, '$.name'), '')), ?) > 0)"

	// messageIDSQL matches the Message-ID with or without its angle brackets;
	// the cache stores it bare, users type it bracketed.
	messageIDSQL = "(m.message_id = ? OR m.message_id = ?)"
)

// ccArgs returns the two bound values ccSQL needs.
func ccArgs(value string) []any { return []any{value, value} }

// flagSQL is the predicate for one is: value. flags is a JSON array of names.
func flagSQL(kind FlagKind) string {
	switch kind {
	case FlagRead:
		return `EXISTS (SELECT 1 FROM json_each(m.flags) j WHERE j.value = '\Seen')`
	case FlagStarred:
		return `EXISTS (SELECT 1 FROM json_each(m.flags) j WHERE j.value = '\Flagged')`
	default:
		return `NOT EXISTS (SELECT 1 FROM json_each(m.flags) j WHERE j.value = '\Seen')`
	}
}

// scopeNodeSQL compiles the in-place folder test a Scope node stands for. The
// top-level narrowing is added by scopeSQL; this keeps a scope under a negation
// meaningful (`-in:inbox`).
//
// folders.role is nullable: AssignRoles writes a role only for the special-use
// folders, so any user-created folder keeps NULL. A bare `f.role = ?` would then
// leave those rows NULL under NOT (three-valued logic), and `-in:inbox` would
// silently drop every message in a role-less folder. COALESCE makes the per-row
// test two-valued, so its negation includes exactly the mail the rest of the
// scope model treats as in scope (review B3). `lower(f.name)` needs no such
// guard: folders.name is NOT NULL.
func scopeNodeSQL(s *Scope) (string, []any) {
	switch s.Kind {
	case ScopeAnywhere:
		return "1=1", nil
	case ScopeRole:
		return "COALESCE(f.role, '') = ?", []any{s.Role}
	default:
		return "lower(f.name) = lower(?)", []any{s.Label}
	}
}

// dateSQL translates a date term. Absolute dates compare the display date (the
// Date header, falling back to the internal date) at day granularity: before: is
// exclusive, after: inclusive. Relative dates count days back from Options.Now
// (plan §2, doc.go).
func dateSQL(d *Date) (string, []any) {
	switch d.Kind {
	case DateBefore:
		return `COALESCE(NULLIF(m.date, 0), m.internal_date) < ?`, []any{d.Time.Unix()}
	case DateAfter:
		return `COALESCE(NULLIF(m.date, 0), m.internal_date) >= ?`, []any{d.Time.Unix()}
	default:
		cutoff := d.Cutoff.Unix()

		if d.Kind == DateNewerThan {
			return `COALESCE(NULLIF(m.date, 0), m.internal_date) >= ?`, []any{cutoff}
		}

		return `COALESCE(NULLIF(m.date, 0), m.internal_date) < ?`, []any{cutoff}
	}
}

// ftsSQL is the FTS rowid subquery every text and header-text leaf compiles to.
// The MATCH value is a bound, quoted phrase (ftsPhrase), never statement text.
const ftsSQL = "m.id IN (SELECT rowid FROM message_fts WHERE message_fts MATCH ?)"

// ftsPhrase renders a value as an FTS5 phrase, optionally column-scoped,
// doubling internal quotes so the whole value is literal text (plan §3). A
// column scope restricts the phrase to that indexed column
// (subject/from_text/to_text); an empty column searches every column.
func ftsPhrase(column, value string) string {
	scope := ""
	if column != "" {
		scope = column + ":"
	}

	return scope + `"` + strings.ReplaceAll(value, `"`, `""`) + `"`
}
