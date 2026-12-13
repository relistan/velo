// Package mailbox owns the pure part of Velo's mailbox model (SPEC.md §2,
// §8.1): classifying a server's folders into the special-use roles and
// splitting folder names into their hierarchy.
//
// It is pure by design: stdlib only, no store, imapc or config import, no
// clock and no I/O. The account worker (internal/worker) owns the I/O and the
// persistence; this package only decides what a folder is.
//
// Role strings equal store.Role* by construction; a worker test pins the
// mapping (mailbox may not import store without breaking its purity).
//
// # Role classification (SPEC §8.1)
//
// A folder's role comes from its SPECIAL-USE attribute first and its name
// second. The fixed attribute set is \Inbox, \Sent, \Drafts, \Trash, \Junk,
// \Archive and \All (compared case-insensitively). The name table, matched
// case-insensitively at the top level or directly under INBOX, is:
//
//	inbox    INBOX
//	sent     Sent, Sent Items, Sent Messages, Sent Mail
//	drafts   Drafts
//	trash    Trash, Deleted Items, Deleted Messages, Bin
//	junk     Junk, Spam, Junk E-mail, Junk Email
//	archive  Archive, Archives
//	all      (\All attribute only; no name ever maps to it)
//
// Per-user overrides win over both an attribute and a name, and an override
// that names a folder the server does not have is ignored.
//
// # Precedence (the tie the spec leaves open)
//
// At most one folder gets a role. When more than one qualifies, the order is
//
//	override > SPECIAL-USE attribute > name,
//
// and within one tier a top-level folder beats one nested under INBOX, then
// the lexicographically smaller name (case-insensitive) wins. Folders marked
// \Noselect never take a role: they cannot be selected, so they would only
// mislead the navigation and the role lookups.
//
// # Hierarchy
//
// The server is the source of truth for nesting (P5): SplitParent splits a
// full folder name on the server's delimiter, so the worker can persist the
// parent relationship without inventing a hierarchy of its own.
package mailbox
