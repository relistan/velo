package search

import "slices"

// This file holds the small exported accessors 029 needs: they are the single
// source both the SQL display predicate and the IMAP server pass read, so
// matching and display cannot disagree (029 plan §2.4).

// LiftsJunkTrash reports whether the query positively names junk, trash or
// anywhere, which lifts the default junk/trash exclusion for the display set.
// It is the same tree property scopeSQL and liftsJunkTrash use, exported so the
// api can hand it to the store's search view without re-deriving it.
func (q *Query) LiftsJunkTrash() bool {
	if q == nil || q.Root == nil {
		return false
	}

	return liftsJunkTrash(q.Root)
}

// ScopeLabels returns the folder names the query positively reaches through a
// `label:` term or a folder name after `in:`, so the display side can ask the
// store which roles those folders carry (029 review B2). `search` is pure and
// does not know folder roles, so this names the folders and the store decides
// whether they are junk/trash.
//
// It follows the same positive-position rule liftsJunkTrash uses: a negation
// does not widen reach (a double negation is positive again), and labels inside
// an OR or a group count because the tree can reach those folders there.
func (q *Query) ScopeLabels() []string {
	if q == nil || q.Root == nil {
		return nil
	}

	return positiveLabels(q.Root)
}

// positiveLabels walks the tree collecting ScopeLabel names in positive
// positions.
func positiveLabels(n Node) []string {
	switch v := n.(type) {
	case *And:
		var out []string

		for _, child := range v.Children {
			out = append(out, positiveLabels(child)...)
		}

		return out
	case *Or:
		var out []string

		for _, child := range v.Children {
			out = append(out, positiveLabels(child)...)
		}

		return out
	case *Not:
		if inner, ok := v.Child.(*Not); ok {
			return positiveLabels(inner.Child)
		}

		return nil
	case *Scope:
		if v.Kind == ScopeLabel && v.Label != "" {
			return []string{v.Label}
		}
	}

	return nil
}

// HasTextTerm reports whether the tree carries a term the server pass can only
// answer by searching message content: a bare word/phrase or a from:/to:/cc:/
// bcc:/subject: header text term (029 plan §2.2). A query of dates, sizes,
// flags and attachment terms is answered by the cached headers alone, so no
// server pass is submitted for it.
func (q *Query) HasTextTerm() bool {
	if q == nil || q.Root == nil {
		return false
	}

	return hasTextTerm(q.Root)
}

// hasTextTerm walks the tree for a Text or Field leaf.
func hasTextTerm(n Node) bool {
	switch v := n.(type) {
	case *And:
		for _, child := range v.Children {
			if hasTextTerm(child) {
				return true
			}
		}
	case *Or:
		for _, child := range v.Children {
			if hasTextTerm(child) {
				return true
			}
		}
	case *Not:
		return hasTextTerm(v.Child)
	case *Text, *Field:
		return true
	case *Scope, *Date, *Size, *Flag, *HasAttachment, *Filename, *MessageID, *Nothing:
		return false
	}

	return false
}

// CacheCanAnswer reports whether cached headers alone can answer the query once
// every folder is backfilled: no bare word or phrase, whose matches may be in an
// uncached body, and no bcc: term, which is never cached.
func (q *Query) CacheCanAnswer() bool {
	if q == nil || q.Root == nil {
		return true
	}

	return !needsServer(q.Root)
}

// needsServer walks the tree for a Text or bcc: leaf.
func needsServer(n Node) bool {
	switch v := n.(type) {
	case *And:
		return slices.ContainsFunc(v.Children, needsServer)
	case *Or:
		return slices.ContainsFunc(v.Children, needsServer)
	case *Not:
		return needsServer(v.Child)
	case *Text:
		return true
	case *Field:
		return v.Kind == FieldBcc
	case *Scope, *Date, *Size, *Flag, *HasAttachment, *Filename, *MessageID, *Nothing:
		return false
	}

	return false
}
