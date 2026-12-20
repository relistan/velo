package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"sort"
	"strings"
	"time"
)

// This file implements the cache reads the thread/message list API needs
// (013, SPEC §8.3): the view predicate, conversation aggregation and the
// conversation-off message rows. It reads only; the worker stays the sole
// writer.

// ViewKind is the §8.3 view vocabulary, plus the §11 search view (029).
type ViewKind string

// The named views (SPEC §8.3, §11). ViewFolder requires View.FolderID.
const (
	ViewInbox   ViewKind = "inbox"
	ViewStarred ViewKind = "starred"
	ViewSent    ViewKind = "sent"
	ViewDrafts  ViewKind = "drafts"
	ViewSpam    ViewKind = "spam"
	ViewTrash   ViewKind = "trash"
	ViewAll     ViewKind = "all"
	ViewFolder  ViewKind = "folder"
	// ViewSearch is §11.2: a search query's predicate over the cache. It
	// requires View.Search.
	ViewSearch ViewKind = "search"
)

// SearchPredicate is a plain SQL fragment over the messages m / folders f
// aliases plus its bound arguments. The api compiles search.Query.SQL() into
// one and hands it here, so the store never imports internal/search (§029 plan
// §2.1).
type SearchPredicate struct {
	SQL  string
	Args []any
}

// View is one list request's predicate: a named view and, for ViewFolder, the
// folder row id to scope to. For ViewSearch, Search is the compiled query and
// LiftJunkTrash says whether the query's own scope reaches junk/trash, which
// lifts the default display exclusion (§029 plan §2.4).
type View struct {
	Kind          ViewKind
	FolderID      int64
	Search        *SearchPredicate
	LiftJunkTrash bool
}

// ThreadFolder is one folder chip on a conversation row.
type ThreadFolder struct {
	ID   int64
	Name string
	Role *string
}

// MessageRef is one display-set message on a list page: its cache row id and
// body state, so the API can schedule first-page prefetches for every view
// (velo-39k).
type MessageRef struct {
	ID        int64
	BodyState string
}

// ThreadRow is one conversation in a §8.3 list: the row the SPA renders.
// Messages are its display-set messages, newest-first; UnreadMessageIDs are
// the unread subset kept for list prefetch callers (velo-qin, velo-39k).
type ThreadRow struct {
	Key              string
	Subject          string
	Participants     []Address
	MessageCount     int
	Snippet          string
	Date             time.Time
	Folders          []ThreadFolder
	Unread           bool
	Starred          bool
	HasAttachment    bool
	UnreadMessageIDs []int64
	Messages         []MessageRef
}

// ThreadPage is one page of conversations plus the total match count.
type ThreadPage struct {
	Total int
	Items []ThreadRow
}

// MessageRow is one conversation-off list row (SPEC §8.3, view off).
type MessageRow struct {
	ID            int64
	ThreadKey     string
	MessageID     string
	From          Address
	Subject       string
	Snippet       string
	Date          time.Time
	Folder        ThreadFolder
	Unread        bool
	Starred       bool
	HasAttachment bool
	BodyState     string
}

// MessagePage is one page of message rows plus the total match count.
type MessagePage struct {
	Total int
	Items []MessageRow
}

// predicate is a SQL fragment over the messages m and folders f aliases plus
// its bound arguments.
type predicate struct {
	sql  string
	args []any
}

// viewPredicates resolves a View into its matching and display predicates
// (SPEC §8.3). Matching decides which conversations/messages appear; display
// decides which of a conversation's messages contribute to the row: junk and
// trash are excluded unless the view is spam or trash (or a folder scope whose
// role is junk/trash), so a conversation viewed in Inbox never shows its spam
// copy. It returns ErrNotFound when a folder view names no cached folder.
func (c *Cache) viewPredicates(ctx context.Context, v View) (match, display predicate, err error) {
	excludeJunk, excludeTrash := true, true

	switch v.Kind {
	case ViewInbox:
		match = predicate{sql: "f.role = ?", args: []any{RoleInbox}}
	case ViewSent:
		match = predicate{sql: "f.role = ?", args: []any{RoleSent}}
	case ViewDrafts:
		match = predicate{sql: "f.role = ?", args: []any{RoleDrafts}}
	case ViewSpam:
		match = predicate{sql: "f.role = ?", args: []any{RoleJunk}}
		excludeJunk = false
	case ViewTrash:
		match = predicate{sql: "f.role = ?", args: []any{RoleTrash}}
		excludeTrash = false
	case ViewStarred:
		match = predicate{sql: notJunkTrashSQL() + " AND " + flaggedSQL()}
	case ViewAll:
		// All Mail is the `all` folder if the server has one; otherwise every
		// folder except junk and trash (SPEC §8.3).
		match = predicate{sql: "(f.role = ? OR (" + notJunkTrashSQL() +
			" AND NOT EXISTS (SELECT 1 FROM folders fa WHERE fa.role = ?)))",
			args: []any{RoleAll, RoleAll}}
	case ViewFolder:
		f, ferr := c.Folder(ctx, v.FolderID)
		if ferr != nil {
			return predicate{}, predicate{}, ferr
		}

		match = predicate{sql: "f.id = ?", args: []any{v.FolderID}}

		if f.Role != nil {
			switch *f.Role {
			case RoleJunk:
				excludeJunk = false
			case RoleTrash:
				excludeTrash = false
			}
		}
	case ViewSearch:
		// Matching is the query's own predicate, which already carries its
		// folder scope (plan §3 "double scoping": the store must not add a
		// junk/trash test to matching). Junk/trash only affect display, and are
		// lifted when the query's scope reaches them so matching and display
		// cannot disagree (plan §2.4).
		if v.Search == nil {
			return predicate{}, predicate{}, fmt.Errorf("store: search view needs a predicate")
		}

		match = predicate{sql: v.Search.SQL, args: append([]any{}, v.Search.Args...)}
		excludeJunk = !v.LiftJunkTrash
		excludeTrash = !v.LiftJunkTrash
	default:
		return predicate{}, predicate{}, fmt.Errorf("store: unknown view %q", v.Kind)
	}

	display = displayPredicate(excludeJunk, excludeTrash)

	// A row carrying a pending marker is mid-action and must not appear in any
	// list or count until its IMAP round-trip settles (021, plan §2).
	match = andPredicate(match, notPendingSQL())
	display = andPredicate(display, notPendingSQL())

	return match, display, nil
}

// notPendingSQL excludes rows with a pending marker.
func notPendingSQL() predicate {
	return predicate{sql: "m.pending = ''"}
}

// andPredicate joins two predicates with AND, preserving argument order.
func andPredicate(a, b predicate) predicate {
	return predicate{sql: "(" + a.sql + ") AND (" + b.sql + ")", args: append(append([]any{}, a.args...), b.args...)}
}

// displayPredicate builds the "minus spam/trash" filter from the two flags.
func displayPredicate(excludeJunk, excludeTrash bool) predicate {
	var parts []string

	if excludeJunk {
		parts = append(parts, "(f.role IS NULL OR f.role <> '"+RoleJunk+"')")
	}

	if excludeTrash {
		parts = append(parts, "(f.role IS NULL OR f.role <> '"+RoleTrash+"')")
	}

	if len(parts) == 0 {
		return predicate{sql: "1=1"}
	}

	return predicate{sql: strings.Join(parts, " AND ")}
}

// notJunkTrashSQL is the "not in junk or trash" folder predicate.
func notJunkTrashSQL() string {
	return "(f.role IS NULL OR f.role NOT IN ('" + RoleJunk + "', '" + RoleTrash + "'))"
}

// flaggedSQL matches a message carrying \Flagged (flags is a JSON array).
func flaggedSQL() string {
	return `EXISTS (SELECT 1 FROM json_each(m.flags) j WHERE j.value = '\Flagged')`
}

// newestDateSQL is a message's display date: its Date header, falling back to
// the server internal date when the header is absent.
const newestDateSQL = "COALESCE(NULLIF(m.date, 0), m.internal_date)"

// ListThreads returns one page of conversations for view, newest-first with the
// greater thread id breaking ties (SPEC §8.3). Each row aggregates the
// conversation's display set; total counts the matching conversations.
func (c *Cache) ListThreads(ctx context.Context, v View, page, size int) (ThreadPage, error) {
	match, display, err := c.viewPredicates(ctx, v)
	if err != nil {
		return ThreadPage{}, err
	}

	page, size = clampPage(page, size)

	total, err := c.countThreads(ctx, match)
	if err != nil {
		return ThreadPage{}, err
	}

	rows, err := c.threadPage(ctx, match, display, page, size)
	if err != nil {
		return ThreadPage{}, err
	}

	items, err := c.aggregateThreads(ctx, rows, display)
	if err != nil {
		return ThreadPage{}, err
	}

	return ThreadPage{Total: total, Items: items}, nil
}

// threadRef is a matched thread id and key from the page query.
type threadRef struct {
	id  int64
	key string
}

// countThreads counts conversations with at least one matching message.
//
// The match is evaluated once as a set of matching thread ids, then joined to
// threads. A correlated `EXISTS (… m.thread_id = t.id AND <match>)` re-runs a
// text-match subquery for every thread in the cache; on a 100k mailbox a broad
// FTS term made a count take tens of seconds (036), while the set form is
// millisecond-scale and returns the same count.
func (c *Cache) countThreads(ctx context.Context, match predicate) (int, error) {
	q := `
		SELECT count(*) FROM threads t
		WHERE t.id IN (
			SELECT m.thread_id FROM messages m JOIN folders f ON f.id = m.folder_id
			WHERE m.thread_id IS NOT NULL AND ` + match.sql + `)`

	var n int
	if err := c.db.QueryRowContext(ctx, q, match.args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count threads: %w", err)
	}

	return n, nil
}

// threadPage selects one page of matched threads ordered by the newest date of
// the conversation's *display set* — the same aggregate the row shows — then
// thread id descending (SPEC §8.3). Ordering on the display date (not the
// matching set's date) is what makes replying to a conversation bring it to the
// top even when the reply lives in another folder (Inbox + Sent); pagination
// follows the same order so a page boundary never splits the wrong way.
//
// Membership is a set of matched thread ids, evaluated once; the display date
// is then aggregated only over those threads' messages. The earlier shape
// aggregated every thread in the cache and joined afterwards, which on a 100k
// mailbox scanned all 100k messages for a 50-row page (036).
func (c *Cache) threadPage(
	ctx context.Context, match, display predicate, page, size int,
) ([]threadRef, error) {
	q := threadPageSQL(match, display)

	// Arg order follows the textual `?` order: the membership set, then the
	// display predicate, then size/offset.
	args := append(append([]any{}, match.args...), display.args...)
	args = append(args, size, (page-1)*size)

	rows, err := c.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list threads: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []threadRef

	for rows.Next() {
		var (
			ref    threadRef
			newest int64
		)

		if err := rows.Scan(&ref.id, &ref.key, &newest); err != nil {
			return nil, fmt.Errorf("store: scan thread ref: %w", err)
		}

		out = append(out, ref)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list threads: %w", err)
	}

	return out, nil
}

// threadPageSQL is the page statement: the matched thread ids as a set, each
// joined to its display messages so the newest display date orders the page.
func threadPageSQL(match, display predicate) string {
	return `
		SELECT t.id, t.key, MAX(` + newestDateSQL + `) AS newest
		FROM threads t
		JOIN (
			SELECT DISTINCT m.thread_id AS tid
			FROM messages m JOIN folders f ON f.id = m.folder_id
			WHERE m.thread_id IS NOT NULL AND ` + match.sql + `
		) mt ON mt.tid = t.id
		JOIN messages m ON m.thread_id = t.id
		JOIN folders f ON f.id = m.folder_id
		WHERE ` + display.sql + `
		GROUP BY t.id, t.key
		ORDER BY newest DESC, t.id DESC
		LIMIT ? OFFSET ?`
}

// displayMessage is one row of a conversation's display set, enough to build the
// aggregated ThreadRow.
type displayMessage struct {
	id            int64
	folderID      int64
	messageID     string
	fromName      string
	fromAddr      string
	subject       string
	snippet       string
	flags         []string
	hasAttachment bool
	bodyState     string
	date          time.Time
}

// aggregateThreads builds one ThreadRow per page ref from the conversations'
// display sets. The page's whole display set loads in one query and its folder
// chips in another: a per-row query made a 50-row page issue 50 display-set
// statements plus one per folder chip, which is the §15.10 list-page cost (036).
func (c *Cache) aggregateThreads(
	ctx context.Context, refs []threadRef, display predicate,
) ([]ThreadRow, error) {
	items := make([]ThreadRow, 0, len(refs))
	if len(refs) == 0 {
		return items, nil
	}

	byThread, err := c.displaySets(ctx, refs, display)
	if err != nil {
		return nil, err
	}

	allFolders := make(map[int64]struct{})

	for _, msgs := range byThread {
		for _, m := range msgs {
			allFolders[m.folderID] = struct{}{}
		}
	}

	chips, err := c.foldersByID(ctx, allFolders)
	if err != nil {
		return nil, err
	}

	for _, ref := range refs {
		items = append(items, aggregateRow(ref.key, byThread[ref.id], chips))
	}

	return items, nil
}

// aggregateRow builds one ThreadRow from a conversation's display messages
// (newest-first) and the page's folder chips.
func aggregateRow(key string, msgs []displayMessage, chips map[int64]ThreadFolder) ThreadRow {
	row := ThreadRow{Key: key}

	if len(msgs) == 0 {
		// A matched conversation always has at least one display message; guard
		// anyway so a raced deletion cannot panic.
		return row
	}

	// Messages arrive newest-first.
	row.Date = msgs[0].date
	row.Subject = msgs[0].subject
	row.Snippet = msgs[0].snippet

	seenMessageID := make(map[string]struct{}, len(msgs))
	seenSender := make(map[string]struct{}, len(msgs))
	seenFolder := make(map[int64]struct{}, len(msgs))
	countedEmpty := 0

	for _, m := range msgs {
		row.Messages = append(row.Messages, MessageRef{ID: m.id, BodyState: m.bodyState})

		if m.messageID != "" {
			if _, ok := seenMessageID[m.messageID]; !ok {
				seenMessageID[m.messageID] = struct{}{}
			}
		} else {
			countedEmpty++
		}

		if m.fromAddr != "" {
			key := strings.ToLower(m.fromAddr)
			if _, ok := seenSender[key]; !ok {
				seenSender[key] = struct{}{}
				row.Participants = append(row.Participants, Address{Name: m.fromName, Addr: m.fromAddr})
			}
		}

		if _, ok := seenFolder[m.folderID]; !ok {
			seenFolder[m.folderID] = struct{}{}
		}

		if !messageHasFlag(m.flags, "\\Seen") {
			row.Unread = true
			row.UnreadMessageIDs = append(row.UnreadMessageIDs, m.id)
		}

		if messageHasFlag(m.flags, "\\Flagged") {
			row.Starred = true
		}

		if m.hasAttachment {
			row.HasAttachment = true
		}
	}

	row.MessageCount = len(seenMessageID) + countedEmpty

	ordered := make([]int64, 0, len(seenFolder))
	for id := range seenFolder {
		ordered = append(ordered, id)
	}

	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })

	for _, id := range ordered {
		if chip, ok := chips[id]; ok {
			row.Folders = append(row.Folders, chip)
		}
	}

	return row
}

// displaySets loads the display messages for every page ref in one query,
// grouped by thread id, each conversation newest-first.
func (c *Cache) displaySets(
	ctx context.Context, refs []threadRef, display predicate,
) (map[int64][]displayMessage, error) {
	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(refs)), ",")
	args := make([]any, 0, len(refs)+len(display.args))

	for _, ref := range refs {
		args = append(args, ref.id)
	}

	args = append(args, display.args...)

	q := `
		SELECT m.thread_id, m.folder_id, m.message_id, m.from_name, m.from_addr, m.subject,
		       m.snippet, m.flags, m.has_attachment, m.body_state, ` + newestDateSQL + `, m.id
		FROM messages m JOIN folders f ON f.id = m.folder_id
		WHERE m.thread_id IN (` + placeholders + `) AND ` + display.sql + `
		ORDER BY m.thread_id, ` + newestDateSQL + ` DESC, m.id DESC`

	rows, err := c.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: load display sets: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make(map[int64][]displayMessage, len(refs))

	for rows.Next() {
		var (
			threadID int64
			m        displayMessage
			flags    string
			date     int64
			id       int64
		)

		if err := rows.Scan(&threadID, &m.folderID, &m.messageID, &m.fromName, &m.fromAddr,
			&m.subject, &m.snippet, &flags, &m.hasAttachment, &m.bodyState, &date, &id); err != nil {
			return nil, fmt.Errorf("store: scan display message: %w", err)
		}

		m.date = time.Unix(date, 0).UTC()
		m.id = id

		if err := json.Unmarshal([]byte(flags), &m.flags); err != nil {
			m.flags = nil
		}

		out[threadID] = append(out[threadID], m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: load display sets: %w", err)
	}

	return out, nil
}

// folderChips reads the folders behind a set of folder ids, ordered by id so the
// chips are deterministic.
func (c *Cache) folderChips(ctx context.Context, ids map[int64]struct{}) ([]ThreadFolder, error) {
	byID, err := c.foldersByID(ctx, ids)
	if err != nil {
		return nil, err
	}

	ordered := make([]int64, 0, len(byID))
	for id := range byID {
		ordered = append(ordered, id)
	}

	sort.Slice(ordered, func(i, j int) bool { return ordered[i] < ordered[j] })

	chips := make([]ThreadFolder, 0, len(ordered))

	for _, id := range ordered {
		chips = append(chips, byID[id])
	}

	return chips, nil
}

// foldersByID reads a set of folder chips in one query. A folder that vanished
// mid-read is simply absent from the map.
func (c *Cache) foldersByID(ctx context.Context, ids map[int64]struct{}) (map[int64]ThreadFolder, error) {
	if len(ids) == 0 {
		return nil, nil
	}

	ordered := make([]int64, 0, len(ids))
	for id := range ids {
		ordered = append(ordered, id)
	}

	placeholders := strings.TrimSuffix(strings.Repeat("?,", len(ordered)), ",")
	args := make([]any, 0, len(ordered))

	for _, id := range ordered {
		args = append(args, id)
	}

	rows, err := c.db.QueryContext(ctx,
		`SELECT id, name, role FROM folders WHERE id IN (`+placeholders+`)`, args...)
	if err != nil {
		return nil, fmt.Errorf("store: read folder chips: %w", err)
	}

	defer func() { _ = rows.Close() }()

	out := make(map[int64]ThreadFolder, len(ordered))

	for rows.Next() {
		var (
			chip ThreadFolder
			role sql.NullString
		)

		if err := rows.Scan(&chip.ID, &chip.Name, &role); err != nil {
			return nil, fmt.Errorf("store: scan folder chip: %w", err)
		}

		if role.Valid {
			r := role.String
			chip.Role = &r
		}

		out[chip.ID] = chip
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: read folder chips: %w", err)
	}

	return out, nil
}

// messageHasFlag reports whether a stored flag list contains want
// (case-insensitive on the backslash-prefixed system flag).
func messageHasFlag(flags []string, want string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, want) {
			return true
		}
	}

	return false
}

// ListMessages returns one page of individual message rows for view (SPEC §8.3
// conversation view off). The predicate is the matching set, so a message shows
// when it matches the view.
func (c *Cache) ListMessages(ctx context.Context, v View, page, size int) (MessagePage, error) {
	match, _, err := c.viewPredicates(ctx, v)
	if err != nil {
		return MessagePage{}, err
	}

	page, size = clampPage(page, size)

	total, err := c.countMessages(ctx, match)
	if err != nil {
		return MessagePage{}, err
	}

	items, err := c.messagePage(ctx, match, page, size)
	if err != nil {
		return MessagePage{}, err
	}

	return MessagePage{Total: total, Items: items}, nil
}

// countMessages counts messages matching the view predicate.
func (c *Cache) countMessages(ctx context.Context, match predicate) (int, error) {
	q := `SELECT count(*) FROM messages m JOIN folders f ON f.id = m.folder_id WHERE ` + match.sql

	var n int
	if err := c.db.QueryRowContext(ctx, q, match.args...).Scan(&n); err != nil {
		return 0, fmt.Errorf("store: count messages: %w", err)
	}

	return n, nil
}

// messagePage selects one page of matching message rows, newest-first.
func (c *Cache) messagePage(ctx context.Context, match predicate, page, size int) ([]MessageRow, error) {
	q := `
		SELECT m.id, COALESCE(t.key, ''), m.message_id, m.from_name, m.from_addr, m.subject, m.snippet,
		       m.flags, m.has_attachment, m.body_state, ` + newestDateSQL + `,
		       f.id, f.name, f.role
		FROM messages m
		JOIN folders f ON f.id = m.folder_id
		LEFT JOIN threads t ON t.id = m.thread_id
		WHERE ` + match.sql + `
		ORDER BY ` + newestDateSQL + ` DESC, m.id DESC
		LIMIT ? OFFSET ?`

	args := append(append([]any{}, match.args...), size, (page-1)*size)

	rows, err := c.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []MessageRow

	for rows.Next() {
		var (
			m     MessageRow
			flags string
			date  int64
			role  sql.NullString
		)

		if err := rows.Scan(&m.ID, &m.ThreadKey, &m.MessageID, &m.From.Name, &m.From.Addr, &m.Subject,
			&m.Snippet, &flags, &m.HasAttachment, &m.BodyState, &date,
			&m.Folder.ID, &m.Folder.Name, &role); err != nil {
			return nil, fmt.Errorf("store: scan message row: %w", err)
		}

		m.Date = time.Unix(date, 0).UTC()

		var list []string
		if jerr := json.Unmarshal([]byte(flags), &list); jerr == nil {
			m.Unread = !messageHasFlag(list, "\\Seen")
			m.Starred = messageHasFlag(list, "\\Flagged")
		}

		if role.Valid {
			r := role.String
			m.Folder.Role = &r
		}

		out = append(out, m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}

	return out, nil
}

// clampPage normalizes pagination: page ≥ 1, size in {25,50,100} else 50.
func clampPage(page, size int) (int, int) {
	if page < 1 {
		page = 1
	}

	switch size {
	case 25, 50, 100:
	default:
		size = 50
	}

	return page, size
}
