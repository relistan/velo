// Package search parses Gmail's search syntax into an expression tree and
// translates that tree into a cache SQL predicate and IMAP UID SEARCH criteria
// (SPEC §11.1, §11.2; INTENT §5).
//
// It is pure by design (SPEC §2): standard library only, no clock, no store, no
// imapc, no network. The caller injects the reference instant and calendar zone
// through Options, and adapts Criteria onto imapc itself (029). Running the SQL
// against cache.db, grouping results into conversations and merging the server
// pass are 029/030's job; this package stops at the translations.
//
// # Operator table
//
//	word, "exact phrase"   subject, participants and body (one FTS phrase each)
//	from: to: cc: bcc:     address or name
//	subject:               subject
//	has:attachment         a message with an attachment
//	filename:              an attachment file name (substring)
//	is:unread is:read      the \Seen flag
//	is:starred             the \Flagged flag
//	in:inbox in:sent       folder role: inbox, sent, drafts, spam, trash,
//	in:drafts in:spam      anywhere; any other value is a folder name
//	in:trash in:anywhere
//	label:                 folder by name (lowercased comparison)
//	before: after:         absolute date, YYYY/MM/DD (also YYYY-MM-DD)
//	older_than: newer_than: relative age, Nd/Nw/Nm/Ny
//	larger: smaller:       size, bytes with optional K/M/G
//	rfc822msgid:           Message-ID (with or without angle brackets)
//	OR  -term  ( )         boolean structure
//
// Implicit AND joins adjacent terms and binds tighter than OR, so `a b OR c`
// is `(a AND b) OR c`, as in Gmail. Operator names and in:/is: values are
// case-insensitive; text keeps its case and is folded only by the FTS tokenizer.
//
// # Text fallback
//
// Parsing is total (SPEC §11.1: unknown operators are text, never errors). An
// unknown operator, an empty value (`subject:` alone), or a known operator with
// an unparseable value (`before:yesterday`, `larger:big`) becomes a single text
// term holding the whole typed token — not the value alone — so nothing the
// user typed is dropped. A lone `-` contributes nothing, a stray top-level `)`
// is skipped, an unclosed `(` runs to the end, and an unterminated quote runs
// to the end of the input.
//
// # Scope
//
// The default scope is All Mail minus Spam and Trash (SPEC §11.1). `in:anywhere`
// lifts the exclusion, as does any positive `in:spam`/`in:trash` term wherever it
// sits among the conjuncts (the lift is a tree property, so term order never
// changes which folders the query reaches). Top-level positive `in:`/`label:`
// terms are unioned, so `in:inbox in:sent` searches both folders rather than
// intersecting to nothing. A negated scope (`-in:inbox`) narrows per row and
// never lifts the default exclusion; because a folder's role is NULL when it has
// no special use (any custom folder), the per-row role test is NULL-safe, so
// `-in:inbox` still returns mail in role-less folders rather than silently
// dropping it. The scope lives in the SQL, not the caller: SQL embeds it as a
// folder predicate, and IMAP reports it in ServerPlan.Scope for 029's folder
// choice.
//
// # SQL
//
// SQL returns one predicate plus its bound arguments over the fixed alias
// contract `messages m JOIN folders f ON f.id = m.folder_id`. Each text leaf is
// an FTS rowid subquery with a bound, quoted phrase; structural nodes are SQL
// boolean operators; header/flag/date/size leaves are WHERE predicates. User
// input is always a bound value, never statement or FTS syntax, so a query with
// quotes, `*`, `NEAR`, `AND` or `'; DROP` cannot escape.
//
// # IMAP expressibility
//
// IMAP rewrites the tree to Criteria (text, from:/to:/cc:/bcc:/subject:, dates,
// sizes, flags, rfc822msgid:) and reports whether a sound server pass exists.
// `has:attachment` and `filename:` cannot be expressed; dropping one is safe
// only as a positive top-level conjunct (the server superset is narrowed
// locally), so ServerPlan.Dropped lists them and Complete is false. Under OR or
// a negation, dropping would narrow or mislead, so ServerPass is false and 029
// must not run a server pass. `bcc:` is IMAP-expressible (HEADER Bcc) but is not
// cached, so its SQL predicate matches nothing and the query is incomplete
// locally: 029's pass finds and caches such hits, but its never-matching local
// predicate still hides them until 030 merges server hits into the local page,
// so `bcc:` alone shows no results in 029 (a known, recorded limitation).
//
// # Decisions the spec leaves open
//
//   - Size suffixes are binary: 1K = 1024, 1M = 1024², 1G = 1024³; a bare
//     number is bytes. `larger:`/`smaller:` are strict (> and <). Several
//     `larger:`/`smaller:`/`before:`/`after:` terms conjunct: the tighter bound
//     wins on both sides (SQL ANDs them, IMAP keeps max Since/Larger and min
//     Before/Smaller), so the server pass never returns a looser set than the
//     query. A zero threshold (`larger:0`) is unexpressible on the server side
//     (IMAP omits zero-valued keys), so it is dropped like `has:attachment`:
//     the SQL still applies it, and the server pass is only run when dropping
//     widens a positive conjunct.
//   - before: is exclusive (date < day), after: is inclusive (date >= day), both
//     compared against the Date header falling back to the internal date, at
//     midnight of Options.Location. Relative dates resolve to the instant Days
//     days before Options.Now; w = 7d, m = 30d, y = 365d (calendar-independent).
//     A relative age over ~100 years is treated as an unparseable value and
//     becomes text, so the day count cannot overflow.
//   - IMAP SINCE/BEFORE are day-granular and are rendered as the calendar day
//     of the resolved time in its own zone (the zone Options.Location gave it),
//     matching how go-imap formats the time it is sent. Local checks are
//     instant-granular, so on the boundary day the server set is the narrower
//     one and the local result still wins.
//   - Several OR operands are accepted and flattened, left-associative.
//   - String() is canonical, not verbatim: it re-parses to the same tree. Every
//     leaf value that would otherwise lex as several terms or as a different
//     one (a space, a quote, a paren) is quoted, including a quoted
//     rfc822msgid: value.
//   - label:/in:<name> compares folder names case-insensitively and in full (a
//     nested IMAP name must be typed in full).
package search
