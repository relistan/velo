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

// # Action planning (SPEC §8.4, §8.5)
//
// Plan is a pure, deterministic function from (action, selection, view, folder
// catalog, server capabilities, whole-folder set) to an ordered list of logical
// IMAP operations plus the inverse list for undo. It performs no I/O and never
// imports store, imapc or config; the account worker (internal/worker) adapts
// the operations onto imapc.Session and owns execution, the undo registry and
// the 30-second window.
//
// The operation vocabulary is CreateFolder, StoreFlags, Move and Expunge. Moves
// are logical: whether a move is MOVE or COPY+STORE+EXPUNGE is decided inside
// imapc.Move, so the plan is identical for a MOVE server and a UIDPLUS-only
// one. Capabilities change the plan only in the archive destination (Gmail's
// \All beats the archive role) and in whether a missing Archive may be created.
//
// Archive moves only the conversation's Inbox copies. Delete moves all scoped
// messages to Trash. Move-to acts within the current view's folder for folder
// views (dropping messages from other folders) and groups by each message's own
// folder for Starred, All Mail and Search. Report spam and Not spam set and
// clear $Junk/$NotJunk on the source folder before moving, and only when that
// folder's PERMANENTFLAGS allow keywords; the inverse restores prior keyword
// membership. Star and mark-unread act on the newest message only; unstar and
// mark-read act on every message already in the opposite state.
//
// Delete forever and emptying Trash or Spam store \Deleted then expunge exactly
// the supplied UIDs; they are not undoable. The empty actions treat the supplied
// whole-folder UID set as authoritative and never emit a bare folder-wide
// EXPUNGE. Every undoable plan carries per-message inverses: flag deltas restore
// the prior flag state, and a move inverse references its forward op by index
// (CopyOf) and carries the forward MessageIDs, because destination UIDs exist
// only after execution (COPYUID) and the planner never invents them.
