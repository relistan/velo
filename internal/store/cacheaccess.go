package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// Address is one mail address with its display name, stored in messages'
// to_json/cc_json as {name,addr} (SPEC §9.2).
type Address struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

// CachedFolder is one folder in a user's cache. Role is nil until 011 assigns a
// special-use role; sync owns the UIDVALIDITY/UIDNEXT/HIGHESTMODSEQ and counter
// columns.
type CachedFolder struct {
	ID              int64
	Name            string
	Delim           string
	Role            *string
	ParentID        *int64
	Subscribed      bool
	UIDValidity     uint32
	UIDNext         uint32
	HighestModSeq   uint64
	Total           int
	Unread          int
	OldestSyncedUID uint32
}

// CachedMessage is one message header (and optimistic state) in the cache. The
// body text and raw MIME live in bodies; parts and address counters are
// separate tables. ThreadID is nil until 010 threads the message.
type CachedMessage struct {
	ID            int64
	FolderID      int64
	UID           uint32
	ModSeq        uint64
	Flags         []string
	Keywords      []string
	MessageID     string
	InReplyTo     string
	Refs          string
	ThreadID      *int64
	InternalDate  time.Time
	Date          time.Time
	FromName      string
	FromAddr      string
	To            []Address
	Cc            []Address
	ReplyTo       string
	Subject       string
	Snippet       string
	Size          int64
	HasAttachment bool
	BodyState     string
	Pending       string
}

// Thread is one conversation thread row (010 owns the algorithm that fills it).
type Thread struct {
	ID           int64
	Key          string
	SubjectNorm  string
	LastDate     time.Time
	MessageCount int
}

// Body is one message's cached text and raw MIME (SPEC §9.2, §9.4). Text is the
// searchable text; Mime is the deflated raw message when it is small enough.
type Body struct {
	Text string
	Mime []byte
}

// Part is one attachment/inline part listing for a message.
type Part struct {
	MessageRowID int64
	Part         string
	Filename     string
	ContentType  string
	Size         int64
	ContentID    string
	Inline       bool
}

// SaveFolder inserts or updates a folder. A zero ID inserts (or updates the row
// with the same parent and name, since names are unique per parent); a set ID
// updates that row. It returns the row id either way.
func (c *Cache) SaveFolder(ctx context.Context, f CachedFolder) (int64, error) {
	var (
		id  int64
		err error
	)

	if f.ID != 0 {
		res, uerr := c.db.ExecContext(ctx, `
			UPDATE folders SET name = ?, delim = ?, role = ?, parent_id = ?, subscribed = ?,
				uidvalidity = ?, uidnext = ?, highestmodseq = ?, total = ?, unread = ?,
				oldest_synced_uid = ?
			WHERE id = ?`,
			f.Name, f.Delim, nullableString(f.Role), nullableInt(f.ParentID), boolInt(f.Subscribed),
			f.UIDValidity, f.UIDNext, f.HighestModSeq, f.Total, f.Unread, f.OldestSyncedUID, f.ID)
		err = uerr

		if err == nil {
			if n, _ := res.RowsAffected(); n == 0 {
				return 0, fmt.Errorf("store: save folder %d: %w", f.ID, ErrNotFound)
			}

			return f.ID, nil
		}
	} else {
		err = c.db.QueryRowContext(ctx, `
			INSERT INTO folders
				(name, delim, role, parent_id, subscribed, uidvalidity, uidnext, highestmodseq,
				 total, unread, oldest_synced_uid)
			VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
			ON CONFLICT DO UPDATE SET
				delim = excluded.delim, role = excluded.role, subscribed = excluded.subscribed,
				uidvalidity = excluded.uidvalidity, uidnext = excluded.uidnext,
				highestmodseq = excluded.highestmodseq, total = excluded.total,
				unread = excluded.unread, oldest_synced_uid = excluded.oldest_synced_uid
			RETURNING id`,
			f.Name, f.Delim, nullableString(f.Role), nullableInt(f.ParentID), boolInt(f.Subscribed),
			f.UIDValidity, f.UIDNext, f.HighestModSeq, f.Total, f.Unread, f.OldestSyncedUID).Scan(&id)
	}

	if err != nil {
		return 0, fmt.Errorf("store: save folder: %w", err)
	}

	return id, nil
}

// Folders lists every folder in the cache, ordered by id.
func (c *Cache) Folders(ctx context.Context) ([]CachedFolder, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT id, name, delim, role, parent_id, subscribed, uidvalidity, uidnext,
		       highestmodseq, total, unread, oldest_synced_uid
		FROM folders ORDER BY id`)
	if err != nil {
		return nil, fmt.Errorf("store: list folders: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []CachedFolder

	for rows.Next() {
		var (
			f      CachedFolder
			role   sql.NullString
			parent sql.NullInt64
		)

		if err := rows.Scan(&f.ID, &f.Name, &f.Delim, &role, &parent, &f.Subscribed,
			&f.UIDValidity, &f.UIDNext, &f.HighestModSeq, &f.Total, &f.Unread,
			&f.OldestSyncedUID); err != nil {
			return nil, fmt.Errorf("store: scan folder: %w", err)
		}

		if role.Valid {
			f.Role = &role.String
		}

		if parent.Valid {
			f.ParentID = &parent.Int64
		}

		out = append(out, f)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list folders: %w", err)
	}

	return out, nil
}

// DeleteFolder removes a folder and, by cascade, its messages, their bodies,
// parts and FTS rows (SPEC §9.2). Before the rows vanish, the address counters
// its messages earned, and the counts of the threads they belonged to, are
// reconciled from the surviving rows — so a folder that vanishes and reappears
// does not double-count (review B1). Deleting an unknown folder is not an error.
func (c *Cache) DeleteFolder(ctx context.Context, id int64) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin folder delete: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if err := c.dropFolderRows(ctx, tx, id); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx, `DELETE FROM folders WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: delete folder: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit folder delete: %w", err)
	}

	return nil
}

// SaveMessage inserts or updates a message by (folder, uid) and returns its row
// id. The FTS triggers re-index it if any indexed header column changed.
func (c *Cache) SaveMessage(ctx context.Context, m CachedMessage) (int64, error) {
	flags, err := json.Marshal(m.Flags)
	if err != nil {
		return 0, fmt.Errorf("store: marshal message flags: %w", err)
	}

	keywords, err := json.Marshal(m.Keywords)
	if err != nil {
		return 0, fmt.Errorf("store: marshal message keywords: %w", err)
	}

	toJSON, err := marshalAddresses(m.To)
	if err != nil {
		return 0, err
	}

	ccJSON, err := marshalAddresses(m.Cc)
	if err != nil {
		return 0, err
	}

	st, err := c.prepared(ctx, sqlSaveMessage)
	if err != nil {
		return 0, fmt.Errorf("store: save message: %w", err)
	}

	var id int64

	err = st.QueryRowContext(ctx,
		m.ID, m.FolderID, m.UID, m.ModSeq, string(flags), string(keywords), m.MessageID,
		m.InReplyTo, m.Refs, nullableInt(m.ThreadID), m.InternalDate.Unix(), m.Date.Unix(),
		m.FromName, m.FromAddr, toJSON, ccJSON, m.ReplyTo, m.Subject, m.Snippet, m.Size,
		boolInt(m.HasAttachment), m.BodyState, m.Pending).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: save message: %w", err)
	}

	c.log.Info("store: cache message saved", "user_hash", c.hash.prefix())

	return id, nil
}

// sqlSaveMessage inserts or updates a message by (folder, uid); it is
// SaveMessage's prepared statement, hoisted so the cache reuses the parsed
// program (plan 3.1).
const sqlSaveMessage = `
		INSERT INTO messages
			(id, folder_id, uid, modseq, flags, keywords, message_id, in_reply_to, refs,
			 thread_id, internal_date, date, from_name, from_addr, to_json, cc_json,
			 reply_to, subject, snippet, size, has_attachment, body_state, pending)
		VALUES (NULLIF(?, 0), ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(folder_id, uid) DO UPDATE SET
			modseq = excluded.modseq, flags = excluded.flags, keywords = excluded.keywords,
			message_id = excluded.message_id, in_reply_to = excluded.in_reply_to,
			refs = excluded.refs, thread_id = excluded.thread_id,
			internal_date = excluded.internal_date, date = excluded.date,
			from_name = excluded.from_name, from_addr = excluded.from_addr,
			to_json = excluded.to_json, cc_json = excluded.cc_json,
			reply_to = excluded.reply_to, subject = excluded.subject,
			snippet = excluded.snippet, size = excluded.size,
			has_attachment = excluded.has_attachment, body_state = excluded.body_state,
			pending = excluded.pending
		RETURNING id`

// Message reads one message by row id. An unknown id yields ErrNotFound.
func (c *Cache) Message(ctx context.Context, id int64) (CachedMessage, error) {
	row := c.db.QueryRowContext(ctx, `
		SELECT id, folder_id, uid, modseq, flags, keywords, message_id, in_reply_to, refs,
		       thread_id, internal_date, date, from_name, from_addr, to_json, cc_json,
		       reply_to, subject, snippet, size, has_attachment, body_state, pending
		FROM messages WHERE id = ?`, id)

	m, err := scanMessage(row)
	if errors.Is(err, sql.ErrNoRows) {
		return CachedMessage{}, fmt.Errorf("store: message %d: %w", id, ErrNotFound)
	}

	if err != nil {
		return CachedMessage{}, fmt.Errorf("store: read message: %w", err)
	}

	return m, nil
}

// Messages lists a folder's messages, newest first, for tests and 012.
func (c *Cache) Messages(ctx context.Context, folderID int64) ([]CachedMessage, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT id, folder_id, uid, modseq, flags, keywords, message_id, in_reply_to, refs,
		       thread_id, internal_date, date, from_name, from_addr, to_json, cc_json,
		       reply_to, subject, snippet, size, has_attachment, body_state, pending
		FROM messages WHERE folder_id = ? ORDER BY internal_date DESC, uid DESC`, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []CachedMessage

	for rows.Next() {
		m, err := scanMessage(rows)
		if err != nil {
			return nil, fmt.Errorf("store: scan message: %w", err)
		}

		out = append(out, m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list messages: %w", err)
	}

	return out, nil
}

// DeleteMessage removes a message and cascade-deletes its body, parts and FTS
// row. Deleting an unknown message is not an error.
func (c *Cache) DeleteMessage(ctx context.Context, id int64) error {
	if _, err := c.db.ExecContext(ctx, `DELETE FROM messages WHERE id = ?`, id); err != nil {
		return fmt.Errorf("store: delete message: %w", err)
	}

	return nil
}

// SaveThread inserts or updates a thread by its stable key and returns its id.
func (c *Cache) SaveThread(ctx context.Context, t Thread) (int64, error) {
	var id int64

	err := c.db.QueryRowContext(ctx, `
		INSERT INTO threads (id, key, subject_norm, last_date, message_count)
		VALUES (NULLIF(?, 0), ?, ?, ?, ?)
		ON CONFLICT(key) DO UPDATE SET
			subject_norm = excluded.subject_norm,
			last_date = excluded.last_date,
			message_count = excluded.message_count
		RETURNING id`,
		t.ID, t.Key, t.SubjectNorm, t.LastDate.Unix(), t.MessageCount).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: save thread: %w", err)
	}

	return id, nil
}

// Thread reads one thread by id. An unknown id yields ErrNotFound.
func (c *Cache) Thread(ctx context.Context, id int64) (Thread, error) {
	var (
		t        Thread
		lastDate int64
	)

	err := c.db.QueryRowContext(ctx, `
		SELECT id, key, subject_norm, last_date, message_count FROM threads WHERE id = ?`, id).
		Scan(&t.ID, &t.Key, &t.SubjectNorm, &lastDate, &t.MessageCount)
	if errors.Is(err, sql.ErrNoRows) {
		return Thread{}, fmt.Errorf("store: thread %d: %w", id, ErrNotFound)
	}

	if err != nil {
		return Thread{}, fmt.Errorf("store: read thread: %w", err)
	}

	t.LastDate = time.Unix(lastDate, 0).UTC()

	return t, nil
}

// SetThreadRef records that a Message-ID belongs to a thread, replacing any
// existing mapping (SPEC §9.2 thread_refs).
func (c *Cache) SetThreadRef(ctx context.Context, refID string, threadID int64) error {
	if _, err := c.db.ExecContext(ctx, `
		INSERT INTO thread_refs (ref_id, thread_id) VALUES (?, ?)
		ON CONFLICT(ref_id) DO UPDATE SET thread_id = excluded.thread_id`,
		refID, threadID); err != nil {
		return fmt.Errorf("store: set thread ref: %w", err)
	}

	return nil
}

// ThreadRef returns the thread a Message-ID maps to, if any.
func (c *Cache) ThreadRef(ctx context.Context, refID string) (int64, bool, error) {
	var id int64

	err := c.db.QueryRowContext(ctx,
		`SELECT thread_id FROM thread_refs WHERE ref_id = ?`, refID).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}

	if err != nil {
		return 0, false, fmt.Errorf("store: read thread ref: %w", err)
	}

	return id, true, nil
}

// PutBody stores or replaces a message's body text and raw MIME, re-indexing its
// search terms. The FTS triggers require a replace to be a delete-then-insert,
// which an upsert gives us.
func (c *Cache) PutBody(ctx context.Context, messageRowID int64, body Body) error {
	var mime any
	if body.Mime != nil {
		mime = body.Mime
	}

	if _, err := c.db.ExecContext(ctx, `
		INSERT INTO bodies (message_rowid, text, mime) VALUES (?, ?, ?)
		ON CONFLICT(message_rowid) DO UPDATE SET text = excluded.text, mime = excluded.mime`,
		messageRowID, body.Text, mime); err != nil {
		return fmt.Errorf("store: put body: %w", err)
	}

	c.log.Info("store: cache body saved", "user_hash", c.hash.prefix())

	return nil
}

// Body reads a message's cached body. A missing body yields ok=false.
func (c *Cache) Body(ctx context.Context, messageRowID int64) (Body, bool, error) {
	var (
		text string
		mime []byte
	)

	err := c.db.QueryRowContext(ctx,
		`SELECT COALESCE(text, ''), mime FROM bodies WHERE message_rowid = ?`, messageRowID).
		Scan(&text, &mime)
	if errors.Is(err, sql.ErrNoRows) {
		return Body{}, false, nil
	}

	if err != nil {
		return Body{}, false, fmt.Errorf("store: read body: %w", err)
	}

	return Body{Text: text, Mime: mime}, true, nil
}

// DeleteBody removes a message's body, leaving its header terms in the FTS
// index via the bodies delete trigger.
func (c *Cache) DeleteBody(ctx context.Context, messageRowID int64) error {
	if _, err := c.db.ExecContext(ctx,
		`DELETE FROM bodies WHERE message_rowid = ?`, messageRowID); err != nil {
		return fmt.Errorf("store: delete body: %w", err)
	}

	return nil
}

// EvictBodies deletes cached bodies oldest-first until their combined text and
// raw MIME size is at most maxBytes. "Oldest" is the owning message's
// internal_date, tie-broken by rowid; headers, threads and parts are never
// touched (SPEC §9.2, "metadata outranks bytes"). It returns how many bodies
// were evicted. A non-positive maxBytes evicts every body.
func (c *Cache) EvictBodies(ctx context.Context, maxBytes int64) (int, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT b.message_rowid,
		       COALESCE(length(CAST(b.text AS BLOB)), 0) + COALESCE(length(b.mime), 0) AS sz
		FROM bodies b
		JOIN messages m ON m.id = b.message_rowid
		ORDER BY m.internal_date ASC, b.message_rowid ASC`)
	if err != nil {
		return 0, fmt.Errorf("store: list bodies for eviction: %w", err)
	}

	type candidate struct {
		rowid int64
		size  int64
	}

	var (
		candidates []candidate
		total      int64
	)

	for rows.Next() {
		var cand candidate
		if err := rows.Scan(&cand.rowid, &cand.size); err != nil {
			_ = rows.Close()

			return 0, fmt.Errorf("store: scan body size: %w", err)
		}

		candidates = append(candidates, cand)
		total += cand.size
	}

	if err := rows.Close(); err != nil {
		return 0, fmt.Errorf("store: list bodies for eviction: %w", err)
	}

	var evicted int

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, fmt.Errorf("store: begin eviction: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, cand := range candidates {
		if total <= maxBytes {
			break
		}

		if _, err := tx.ExecContext(ctx, `DELETE FROM bodies WHERE message_rowid = ?`, cand.rowid); err != nil {
			return 0, fmt.Errorf("store: evict body: %w", err)
		}

		total -= cand.size
		evicted++
	}

	if err := tx.Commit(); err != nil {
		return 0, fmt.Errorf("store: commit eviction: %w", err)
	}

	if evicted > 0 {
		c.log.Info("store: cache bodies evicted", "user_hash", c.hash.prefix(), "count", evicted)
	}

	return evicted, nil
}

// PutPart stores or replaces one message part listing.
func (c *Cache) PutPart(ctx context.Context, p Part) error {
	if _, err := c.db.ExecContext(ctx, `
		INSERT INTO parts (message_rowid, part, filename, content_type, size, content_id, inline)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(message_rowid, part) DO UPDATE SET
			filename = excluded.filename, content_type = excluded.content_type,
			size = excluded.size, content_id = excluded.content_id, inline = excluded.inline`,
		p.MessageRowID, p.Part, p.Filename, p.ContentType, p.Size, p.ContentID,
		boolInt(p.Inline)); err != nil {
		return fmt.Errorf("store: put part: %w", err)
	}

	return nil
}

// Parts lists a message's parts, ordered by part id.
func (c *Cache) Parts(ctx context.Context, messageRowID int64) ([]Part, error) {
	rows, err := c.db.QueryContext(ctx, `
		SELECT message_rowid, part, filename, content_type, size, content_id, inline
		FROM parts WHERE message_rowid = ? ORDER BY part`, messageRowID)
	if err != nil {
		return nil, fmt.Errorf("store: list parts: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []Part

	for rows.Next() {
		var p Part
		if err := rows.Scan(&p.MessageRowID, &p.Part, &p.Filename, &p.ContentType, &p.Size,
			&p.ContentID, &p.Inline); err != nil {
			return nil, fmt.Errorf("store: scan part: %w", err)
		}

		out = append(out, p)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: list parts: %w", err)
	}

	return out, nil
}

// RecordAddresses bumps the sent or received counter for each address and
// records when it was last seen. sent selects the counter; last_seen comes from
// the caller's now (the cache reads no clock).
func (c *Cache) RecordAddresses(ctx context.Context, addrs []Address, sent bool, now time.Time) error {
	var sentInc, recvInc int
	if sent {
		sentInc = 1
	} else {
		recvInc = 1
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin record addresses: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, a := range addrs {
		if a.Addr == "" {
			return fmt.Errorf("store: record address: empty address")
		}

		if _, err := tx.ExecContext(ctx, `
			INSERT INTO addresses (addr, name, sent_count, recv_count, last_seen)
			VALUES (?, ?, ?, ?, ?)
			ON CONFLICT(addr) DO UPDATE SET
				name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE addresses.name END,
				sent_count = addresses.sent_count + excluded.sent_count,
				recv_count = addresses.recv_count + excluded.recv_count,
				last_seen = excluded.last_seen`,
			a.Addr, a.Name, sentInc, recvInc, now.Unix()); err != nil {
			return fmt.Errorf("store: record address: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit record addresses: %w", err)
	}

	return nil
}

// Address reads one address counter. A missing address yields ok=false.
func (c *Cache) Address(ctx context.Context, addr string) (Address, bool, int, int, time.Time, error) {
	var (
		a        Address
		sent     int
		recv     int
		lastSeen int64
	)

	err := c.db.QueryRowContext(ctx,
		`SELECT addr, name, sent_count, recv_count, last_seen FROM addresses WHERE addr = ?`, addr).
		Scan(&a.Addr, &a.Name, &sent, &recv, &lastSeen)
	if errors.Is(err, sql.ErrNoRows) {
		return Address{}, false, 0, 0, time.Time{}, nil
	}

	if err != nil {
		return Address{}, false, 0, 0, time.Time{}, fmt.Errorf("store: read address: %w", err)
	}

	return a, true, sent, recv, time.Unix(lastSeen, 0).UTC(), nil
}

// scanMessage reads one message row, decoding the JSON columns.
func scanMessage(s interface{ Scan(...any) error }) (CachedMessage, error) {
	var (
		m           CachedMessage
		flags       string
		keywords    string
		threadID    sql.NullInt64
		internalSec int64
		dateSec     int64
		toJSON      sql.NullString
		ccJSON      sql.NullString
		hasAttach   int
	)

	if err := s.Scan(&m.ID, &m.FolderID, &m.UID, &m.ModSeq, &flags, &keywords, &m.MessageID,
		&m.InReplyTo, &m.Refs, &threadID, &internalSec, &dateSec, &m.FromName, &m.FromAddr,
		&toJSON, &ccJSON, &m.ReplyTo, &m.Subject, &m.Snippet, &m.Size, &hasAttach,
		&m.BodyState, &m.Pending); err != nil {
		return CachedMessage{}, err
	}

	if err := json.Unmarshal([]byte(flags), &m.Flags); err != nil {
		return CachedMessage{}, fmt.Errorf("store: decode message flags: %w", err)
	}

	if err := json.Unmarshal([]byte(keywords), &m.Keywords); err != nil {
		return CachedMessage{}, fmt.Errorf("store: decode message keywords: %w", err)
	}

	if threadID.Valid {
		m.ThreadID = &threadID.Int64
	}

	m.InternalDate = time.Unix(internalSec, 0).UTC()
	m.Date = time.Unix(dateSec, 0).UTC()
	m.HasAttachment = hasAttach != 0

	to, err := unmarshalAddresses(toJSON)
	if err != nil {
		return CachedMessage{}, err
	}

	cc, err := unmarshalAddresses(ccJSON)
	if err != nil {
		return CachedMessage{}, err
	}

	m.To = to
	m.Cc = cc

	return m, nil
}

// marshalAddresses encodes a recipient list for a to_json/cc_json column; an
// empty list becomes SQL NULL.
func marshalAddresses(addrs []Address) (any, error) {
	if len(addrs) == 0 {
		return nil, nil
	}

	b, err := json.Marshal(addrs)
	if err != nil {
		return nil, fmt.Errorf("store: marshal addresses: %w", err)
	}

	return string(b), nil
}

// unmarshalAddresses decodes a to_json/cc_json value; NULL or empty is nil.
func unmarshalAddresses(v sql.NullString) ([]Address, error) {
	if !v.Valid || v.String == "" {
		return nil, nil
	}

	var addrs []Address
	if err := json.Unmarshal([]byte(v.String), &addrs); err != nil {
		return nil, fmt.Errorf("store: decode recipients: %w", err)
	}

	return addrs, nil
}

// nullableString maps an optional string to a SQL value.
func nullableString(s *string) any {
	if s == nil {
		return nil
	}

	return *s
}

// nullableInt maps an optional int64 to a SQL value.
func nullableInt(n *int64) any {
	if n == nil {
		return nil
	}

	return *n
}

// MessagesByMessageID returns every cached copy of one Message-ID, with the
// folder each lives in, so the send executor can resolve a reply's In-Reply-To
// (or a forward's origin) to a folder+UID to flag (SPEC §12.4). An unknown id
// returns an empty slice, not an error: a missing original is fine.
func (c *Cache) MessagesByMessageID(ctx context.Context, messageID string) ([]MessageCopy, error) {
	if messageID == "" {
		return nil, nil
	}

	rows, err := c.db.QueryContext(ctx, `
		SELECT m.id, m.folder_id, f.name, f.role, m.uid
		FROM messages m JOIN folders f ON f.id = m.folder_id
		WHERE m.message_id = ?`, messageID)
	if err != nil {
		return nil, fmt.Errorf("store: messages by id: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []MessageCopy

	for rows.Next() {
		var (
			cp   MessageCopy
			role *string
		)

		if err := rows.Scan(&cp.ID, &cp.FolderID, &cp.Folder, &role, &cp.UID); err != nil {
			return nil, fmt.Errorf("store: scan message copy: %w", err)
		}

		if role != nil {
			cp.Role = *role
		}

		out = append(out, cp)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: messages by id: %w", err)
	}

	return out, nil
}

// MessageCopy is one cached copy of a message: its row id, folder and UID, which
// is what an IMAP flag command needs (SPEC §12.4).
type MessageCopy struct {
	ID       int64
	FolderID int64
	Folder   string
	Role     string
	UID      uint32
}

// RebaseRowIDs shifts every folder, thread and message row id by delta (a
// positive offset) and rewrites the foreign keys that point at them: a folder's
// parent, a message's folder and thread, a thread ref's thread, and a body's or
// part's message row. It exists for the integration isolation sweep: two caches
// seeded identically both mint row id 1, so a replayed "foreign" id would
// silently be the caller's own row. Rebasing one user's cache into a disjoint
// range makes a replayed id genuinely absent from the caller's cache (SPEC §19,
// P4). It is a test seam, not part of normal use.
func (c *Cache) RebaseRowIDs(ctx context.Context, delta int64) error {
	if delta <= 0 {
		return nil
	}

	// Foreign keys are enforced per statement, and no single shift order keeps
	// every reference valid mid-way. defer_foreign_keys postpones the checks to
	// COMMIT, by which point every column is consistent again; the pragma is
	// per-connection and transaction-scoped, so it runs on a dedicated conn.
	conn, err := c.db.Conn(ctx)
	if err != nil {
		return fmt.Errorf("store: rebase ids: %w", err)
	}

	defer func() { _ = conn.Close() }()

	if _, err := conn.ExecContext(ctx, "PRAGMA defer_foreign_keys = ON"); err != nil {
		return fmt.Errorf("store: rebase ids: defer foreign keys: %w", err)
	}

	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: rebase ids: begin: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	steps := []struct {
		sql  string
		args []any
	}{
		{"UPDATE parts SET message_rowid = message_rowid + ?", []any{delta}},
		{"UPDATE bodies SET message_rowid = message_rowid + ?", []any{delta}},
		{"UPDATE thread_refs SET thread_id = thread_id + ?", []any{delta}},
		{"UPDATE messages SET folder_id = folder_id + ?, thread_id = thread_id + ? WHERE thread_id IS NOT NULL", []any{delta, delta}},
		{"UPDATE messages SET folder_id = folder_id + ? WHERE thread_id IS NULL", []any{delta}},
		{"UPDATE folders SET parent_id = parent_id + ? WHERE parent_id IS NOT NULL", []any{delta}},
		{"UPDATE messages SET id = id + ?", []any{delta}},
		{"UPDATE threads SET id = id + ?", []any{delta}},
		{"UPDATE folders SET id = id + ?", []any{delta}},
		// messages.id is message_fts's rowid but not one of the columns the
		// messages_au trigger watches, so the shift above re-indexes nothing:
		// the old rowids would survive and the new ones would be missing. Rebuild
		// the contentless index in the same transaction so every match still
		// resolves to the shifted id (SPEC §9.2, plan 035 B1). Body text comes
		// from bodies for the same reason the triggers read it.
		{"DELETE FROM message_fts", nil},
		{`
			INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
			SELECT m.id,
				COALESCE(m.subject, ''),
				COALESCE(m.from_name, '') || ' ' || COALESCE(m.from_addr, ''),
				COALESCE((SELECT group_concat(
					COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
					COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
					FROM json_each(CASE WHEN json_valid(m.to_json) THEN m.to_json ELSE '[]' END) AS j), ''),
				COALESCE((SELECT text FROM bodies WHERE message_rowid = m.id), '')
			FROM messages m`, nil},
	}

	for _, step := range steps {
		if _, err := tx.ExecContext(ctx, step.sql, step.args...); err != nil {
			return fmt.Errorf("store: rebase ids: %w", err)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit rebase ids: %w", err)
	}

	return nil
}
