package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"time"
)

// The hot ingest, drop and read statements, hoisted to package constants so the
// prepared-statement cache (plan 3.1) keys on a stable literal and the heavy
// corpus path never re-parses them per message.
const (
	sqlLookupMessageRow = `SELECT id FROM messages WHERE folder_id = ? AND uid = ?`
	sqlMessageIsNew     = `SELECT count(*) FROM messages WHERE message_id = ?`
	sqlThreadByKey      = `SELECT id FROM threads WHERE key = ?`

	sqlInsertThread = `
		INSERT INTO threads (key, subject_norm, last_date, message_count)
		VALUES (?, ?, ?, ?)
		RETURNING id`

	sqlBumpThread = `
		UPDATE threads
		SET message_count = message_count + 1,
			last_date = CASE WHEN ? > last_date THEN ? ELSE last_date END
		WHERE id = ?`

	sqlMergeLoser = `SELECT message_count, last_date FROM threads WHERE id = ?`

	sqlRepointRefs = `UPDATE thread_refs SET thread_id = ? WHERE thread_id = ?`
	sqlRepointMsgs = `UPDATE messages SET thread_id = ? WHERE thread_id = ?`
	sqlFoldCounts  = `
		UPDATE threads
		SET message_count = message_count + ?,
			last_date = CASE WHEN ? > last_date THEN ? ELSE last_date END
		WHERE id = ?`
	sqlDeleteThread = `DELETE FROM threads WHERE id = ?`

	sqlUpsertIngestMessage = `
		INSERT INTO messages
			(folder_id, uid, modseq, flags, keywords, message_id, in_reply_to, refs,
			 thread_id, internal_date, date, from_name, from_addr, to_json, cc_json,
			 reply_to, subject, snippet, size, has_attachment, body_state, pending)
		VALUES (?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(folder_id, uid) DO UPDATE SET
			modseq = excluded.modseq, flags = excluded.flags, keywords = excluded.keywords,
			message_id = excluded.message_id, in_reply_to = excluded.in_reply_to,
			refs = excluded.refs, thread_id = excluded.thread_id,
			internal_date = excluded.internal_date, date = excluded.date,
			from_name = excluded.from_name, from_addr = excluded.from_addr,
			to_json = excluded.to_json, cc_json = excluded.cc_json,
			reply_to = excluded.reply_to, subject = excluded.subject,
			snippet = COALESCE(NULLIF(excluded.snippet, ''), messages.snippet), size = excluded.size,
			has_attachment = excluded.has_attachment, body_state = excluded.body_state,
			pending = excluded.pending
		RETURNING id`

	sqlClearParts = `DELETE FROM parts WHERE message_rowid = ?`

	sqlUpsertPart = `
		INSERT INTO parts (message_rowid, part, filename, content_type, size, content_id, inline)
		VALUES (?, ?, ?, ?, ?, ?, ?)
		ON CONFLICT(message_rowid, part) DO UPDATE SET
			filename = excluded.filename, content_type = excluded.content_type,
			size = excluded.size, content_id = excluded.content_id, inline = excluded.inline`

	sqlInsertRefIfAbsent = `
		INSERT INTO thread_refs (ref_id, thread_id) VALUES (?, ?)
		ON CONFLICT(ref_id) DO NOTHING`

	sqlBumpAddress = `
			INSERT INTO addresses (addr, name, sent_count, recv_count, last_seen)
			VALUES (?, ?, MAX(?, 0), MAX(?, 0), ?)
			ON CONFLICT(addr) DO UPDATE SET
				name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE addresses.name END,
				sent_count = MAX(addresses.sent_count + ?, 0),
				recv_count = MAX(addresses.recv_count + ?, 0),
				last_seen = excluded.last_seen`

	sqlAddressDirection = `
		SELECT COALESCE(f.role, '')
		FROM messages m JOIN folders f ON f.id = m.folder_id
		WHERE m.message_id = ?`

	sqlDroppedAddresses = `
		SELECT message_id, from_name, from_addr, to_json, cc_json
		FROM messages WHERE folder_id = ? AND message_id <> ''`

	sqlDroppedThreads = `SELECT DISTINCT thread_id FROM messages WHERE folder_id = ? AND thread_id IS NOT NULL`

	sqlDeleteFolderMessages = `DELETE FROM messages WHERE folder_id = ?`

	sqlRecomputeThread = `
		SELECT COUNT(DISTINCT CASE WHEN message_id <> '' THEN message_id ELSE 'row:' || id END),
		       MAX(date)
		FROM messages WHERE thread_id = ?`

	sqlUpdateRecomputedThread = `UPDATE threads SET message_count = ?, last_date = ? WHERE id = ?`

	sqlReconcileAddress = `
			INSERT INTO addresses (addr, name, sent_count, recv_count)
			VALUES (?, ?, MAX(?, 0), MAX(?, 0))
			ON CONFLICT(addr) DO UPDATE SET
				name = CASE WHEN excluded.name <> '' THEN excluded.name ELSE addresses.name END,
				sent_count = MAX(addresses.sent_count + ?, 0),
				recv_count = MAX(addresses.recv_count + ?, 0)`
)

// IngestMessage is one message ingest: the header row, the threading decision
// the worker derived from thread.Assign, the message's parts and the address
// counters its folder set implies. It is the store-owned shape the worker adapts
// a thread.Assignment onto, so internal/thread types never reach this package
// (plan 2.2).
//
// A zero Thread.ID with New set creates a thread; otherwise the message joins
// Thread.ID. Merge lists losing thread ids folded into the winner. Refs are the
// extra reference ids to map, each only if unmapped (first seen wins); the
// message's own Message-ID is always mapped by the primitive.
//
// The address counters are derived from the message's *folder set*, not the
// folder of the copy being ingested (SPEC §12.4/§12.5). A copy in the sent
// folder credits To+Cc as sent contacts and does not count the sender as
// received; otherwise a copy in junk, trash or drafts suppresses both
// directions; otherwise the sender counts as received (the All-Mail mirror is
// neutral evidence, so an archived-only message still counts while Junk+All Mail
// stays uncounted). The contribution is applied once per distinct Message-ID, so
// a copy in a second folder never double-counts (plan 2.3).
type IngestMessage struct {
	Message CachedMessage
	Thread  Thread
	New     bool
	Merge   []int64
	Refs    []string
	Parts   []Part

	From []Address
	To   []Address
	Cc   []Address

	Now time.Time
}

// IngestMessage persists one message, its thread and refs, its parts and the
// address counters it earns, all in one transaction, so a reader can never see
// a message with no thread_id or a ref pointing at a missing thread (plan 2.2).
//
// It returns the message row id and whether the message is new to the cache.
// "New" means nothing else explains this message: not when the (folder, uid)
// row already exists (a re-fetch) and not when another row already carries the
// same Message-ID (a copy in a second folder, synthetic ids included). Thread
// message_count/last_date and the address counters only move for a new message,
// so a copy or a re-fetch never double-counts (plan 2.3, plan-review note 2).
func (c *Cache) IngestMessage(ctx context.Context, in IngestMessage) (int64, bool, error) {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return 0, false, fmt.Errorf("store: begin ingest: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	m := in.Message

	existingID, _, err := c.lookupMessageRow(ctx, tx, m.FolderID, m.UID)
	if err != nil {
		return 0, false, err
	}

	newToCache, err := c.messageIsNew(ctx, tx, m.MessageID, existingID)
	if err != nil {
		return 0, false, err
	}

	// Decide the address-counter directions from the message's *folder set* before
	// and after this copy lands, so the counters reflect the whole conversation
	// (Inbox, Sent, junk, All Mail) no matter which folder sync reaches first
	// (SPEC §12.4/§12.5, plan-review note 1). The change is a signed delta: a
	// neutral All-Mail copy that arrives first bumps a direction, and a later
	// decisive copy (Sent, or Junk) reverses it.
	beforeRecv, beforeSent, err := c.addressDirection(ctx, tx, m.MessageID)
	if err != nil {
		return 0, false, err
	}

	winnerID, err := c.resolveThread(ctx, tx, in, m, newToCache)
	if err != nil {
		return 0, false, err
	}

	m.ThreadID = &winnerID

	rowID, err := c.upsertMessage(ctx, tx, m)
	if err != nil {
		return 0, false, err
	}

	if err := c.replaceParts(ctx, tx, rowID, in.Parts); err != nil {
		return 0, false, err
	}

	if err := c.recordRefs(ctx, tx, in.Thread, winnerID, m.MessageID, in.Refs); err != nil {
		return 0, false, err
	}

	afterRecv, afterSent, err := c.addressDirection(ctx, tx, m.MessageID)
	if err != nil {
		return 0, false, err
	}

	if err := c.bumpIngestAddresses(ctx, tx, in,
		intDelta(beforeRecv, afterRecv), intDelta(beforeSent, afterSent)); err != nil {
		return 0, false, err
	}

	if err := tx.Commit(); err != nil {
		return 0, false, fmt.Errorf("store: commit ingest: %w", err)
	}

	if newToCache {
		c.log.Info("store: cache message saved", "user_hash", c.hash.prefix())
	}

	return rowID, newToCache, nil
}

// lookupMessageRow returns the existing message row id for (folder, uid) if one
// exists, else 0 and false.
func (c *Cache) lookupMessageRow(ctx context.Context, tx *sql.Tx, folderID int64, uid uint32) (int64, bool, error) {
	st, err := c.txStmt(ctx, tx, sqlLookupMessageRow)
	if err != nil {
		return 0, false, fmt.Errorf("store: lookup message row: %w", err)
	}

	var id int64

	err = st.QueryRowContext(ctx, folderID, uid).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}

	if err != nil {
		return 0, false, fmt.Errorf("store: lookup message row: %w", err)
	}

	return id, true, nil
}

// messageIsNew reports whether a message with messageID is not already explained
// by an existing row. selfID is the (folder, uid) row id when it exists. A
// non-empty id matches any other row; an empty id (never for an ingested header,
// which always gets a synthetic one) cannot match.
func (c *Cache) messageIsNew(ctx context.Context, tx *sql.Tx, messageID string, selfID int64) (bool, error) {
	if selfID != 0 {
		return false, nil
	}

	if messageID == "" {
		return true, nil
	}

	st, err := c.txStmt(ctx, tx, sqlMessageIsNew)
	if err != nil {
		return false, fmt.Errorf("store: check message id: %w", err)
	}

	var n int

	if err := st.QueryRowContext(ctx, messageID).Scan(&n); err != nil {
		return false, fmt.Errorf("store: check message id: %w", err)
	}

	return n == 0, nil
}

// resolveThread creates or updates the winner thread, applies merges and folds
// this message's contribution to message_count/last_date when it is new.
func (c *Cache) resolveThread(ctx context.Context, tx *sql.Tx, in IngestMessage, m CachedMessage, newToCache bool) (int64, error) {
	var winnerID int64

	if in.New {
		created := in.Thread
		if created.Key == "" {
			return 0, errors.New("store: ingest: new thread without key")
		}

		// A drop keeps threads and refs so keys stay stable (plan 2.4). If a
		// caller still asks to create a thread whose key already exists — a
		// re-ingest of a dropped message whose own ref was not consulted —
		// reuse the existing thread rather than fail the UNIQUE(key) insert.
		if existing, ok, err := c.threadByKey(ctx, tx, created.Key); err != nil {
			return 0, err
		} else if ok {
			if newToCache {
				if err := c.bumpThread(ctx, tx, existing, m.Date); err != nil {
					return 0, err
				}
			}

			return existing, nil
		}

		count := 0
		lastDate := int64(0)
		if newToCache {
			count = 1
			lastDate = m.Date.Unix()
		}

		id, err := c.insertThread(ctx, tx, created, lastDate, count)
		if err != nil {
			return 0, err
		}

		winnerID = id
	} else {
		if in.Thread.ID == 0 {
			return 0, errors.New("store: ingest: join without thread id")
		}

		winnerID = in.Thread.ID

		if err := c.foldMerges(ctx, tx, in.Merge, winnerID); err != nil {
			return 0, err
		}

		if newToCache {
			if err := c.bumpThread(ctx, tx, winnerID, m.Date); err != nil {
				return 0, err
			}
		}
	}

	return winnerID, nil
}

// insertThread creates a thread row and returns its id.
func (c *Cache) insertThread(ctx context.Context, tx *sql.Tx, t Thread, lastDate int64, count int) (int64, error) {
	st, err := c.txStmt(ctx, tx, sqlInsertThread)
	if err != nil {
		return 0, fmt.Errorf("store: insert thread: %w", err)
	}

	var id int64

	if err := st.QueryRowContext(ctx, t.Key, t.SubjectNorm, lastDate, count).Scan(&id); err != nil {
		return 0, fmt.Errorf("store: insert thread: %w", err)
	}

	return id, nil
}

// threadByKey returns the id of an existing thread with key, if any.
func (c *Cache) threadByKey(ctx context.Context, tx *sql.Tx, key string) (int64, bool, error) {
	st, err := c.txStmt(ctx, tx, sqlThreadByKey)
	if err != nil {
		return 0, false, fmt.Errorf("store: thread by key: %w", err)
	}

	var id int64

	err = st.QueryRowContext(ctx, key).Scan(&id)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, false, nil
	}

	if err != nil {
		return 0, false, fmt.Errorf("store: thread by key: %w", err)
	}

	return id, true, nil
}

// bumpThread advances a thread's message_count and last_date for one new
// message. The key and id never change (plan 2.2).
func (c *Cache) bumpThread(ctx context.Context, tx *sql.Tx, threadID int64, date time.Time) error {
	st, err := c.txStmt(ctx, tx, sqlBumpThread)
	if err != nil {
		return fmt.Errorf("store: bump thread: %w", err)
	}

	if _, err := st.ExecContext(ctx, date.Unix(), date.Unix(), threadID); err != nil {
		return fmt.Errorf("store: bump thread: %w", err)
	}

	return nil
}

// foldMerges moves every losing thread's refs and messages onto the winner, adds
// the loser's message_count and last_date to the winner, and deletes the loser.
// The winner's key and id never change, so a merge is identity repair (plan 2.2,
// SPEC §10).
func (c *Cache) foldMerges(ctx context.Context, tx *sql.Tx, losers []int64, winnerID int64) error {
	for _, loser := range losers {
		if loser == winnerID || loser == 0 {
			continue
		}

		var loserCount int

		var loserLast int64

		readStmt, err := c.txStmt(ctx, tx, sqlMergeLoser)
		if err != nil {
			return fmt.Errorf("store: read merge loser: %w", err)
		}

		err = readStmt.QueryRowContext(ctx, loser).Scan(&loserCount, &loserLast)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			return fmt.Errorf("store: read merge loser: %w", err)
		}

		if _, err := c.execTx(ctx, tx, sqlRepointRefs, winnerID, loser); err != nil {
			return fmt.Errorf("store: re-point merged refs: %w", err)
		}

		if _, err := c.execTx(ctx, tx, sqlRepointMsgs, winnerID, loser); err != nil {
			return fmt.Errorf("store: re-point merged messages: %w", err)
		}

		if _, err := c.execTx(ctx, tx, sqlFoldCounts, loserCount, loserLast, loserLast, winnerID); err != nil {
			return fmt.Errorf("store: fold merged counts: %w", err)
		}

		if _, err := c.execTx(ctx, tx, sqlDeleteThread, loser); err != nil {
			return fmt.Errorf("store: delete merged thread: %w", err)
		}
	}

	return nil
}

// upsertMessage inserts or updates a message row by (folder, uid) and returns its
// row id. It mirrors SaveMessage's column set but runs inside the ingest
// transaction.
func (c *Cache) upsertMessage(ctx context.Context, tx *sql.Tx, m CachedMessage) (int64, error) {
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

	st, err := c.txStmt(ctx, tx, sqlUpsertIngestMessage)
	if err != nil {
		return 0, fmt.Errorf("store: upsert ingest message: %w", err)
	}

	var id int64

	err = st.QueryRowContext(ctx,
		m.FolderID, m.UID, m.ModSeq, string(flags), string(keywords), m.MessageID,
		m.InReplyTo, m.Refs, nullableInt(m.ThreadID), m.InternalDate.Unix(), m.Date.Unix(),
		m.FromName, m.FromAddr, toJSON, ccJSON, m.ReplyTo, m.Subject, m.Snippet, m.Size,
		boolInt(m.HasAttachment), m.BodyState, m.Pending).Scan(&id)
	if err != nil {
		return 0, fmt.Errorf("store: upsert ingest message: %w", err)
	}

	return id, nil
}

// replaceParts replaces a message's part rows with the given set.
func (c *Cache) replaceParts(ctx context.Context, tx *sql.Tx, messageRowID int64, parts []Part) error {
	if len(parts) == 0 {
		// Nothing to store; skip the clear-and-insert pair for a plain message.
		return nil
	}

	if _, err := c.execTx(ctx, tx, sqlClearParts, messageRowID); err != nil {
		return fmt.Errorf("store: clear message parts: %w", err)
	}

	st, err := c.txStmt(ctx, tx, sqlUpsertPart)
	if err != nil {
		return fmt.Errorf("store: insert ingest part: %w", err)
	}

	for _, p := range parts {
		if _, err := st.ExecContext(ctx,
			messageRowID, p.Part, p.Filename, p.ContentType, p.Size, p.ContentID,
			boolInt(p.Inline)); err != nil {
			return fmt.Errorf("store: insert ingest part: %w", err)
		}
	}

	return nil
}

// recordRefs maps the message's own id and then the extra refs to the winner,
// each only when unmapped (first seen wins, SPEC §10 rule 7). The own id is
// always mapped when it has no mapping yet; an existing mapping is never stolen.
func (c *Cache) recordRefs(ctx context.Context, tx *sql.Tx, winner Thread, winnerID int64, own string, refs []string) error {
	if own != "" {
		if err := c.insertRefIfAbsent(ctx, tx, own, winnerID); err != nil {
			return err
		}
	}

	for _, id := range refs {
		if id == "" {
			continue
		}

		if err := c.insertRefIfAbsent(ctx, tx, id, winnerID); err != nil {
			return err
		}
	}

	return nil
}

// insertRefIfAbsent maps refID to threadID only when it is unmapped.
func (c *Cache) insertRefIfAbsent(ctx context.Context, tx *sql.Tx, refID string, threadID int64) error {
	if _, err := c.execTx(ctx, tx, sqlInsertRefIfAbsent, refID, threadID); err != nil {
		return fmt.Errorf("store: insert thread ref: %w", err)
	}

	return nil
}

// bumpIngestAddresses adjusts the address counters a message's folder set earns,
// as changed by this ingest: From counts as received by recvDelta, To+Cc count as
// sent by sentDelta. Each delta is in [-1, 1] (a direction either flips on, off
// or not at all) and is applied to every address once even when it appears in
// several recipient lists, so a later copy in a decisive folder can reverse an
// earlier neutral bump.
func (c *Cache) bumpIngestAddresses(ctx context.Context, tx *sql.Tx, in IngestMessage, recvDelta, sentDelta int) error {
	recv := dedupeAddresses(in.From)

	var sent []Address

	sent = append(sent, in.To...)
	sent = append(sent, in.Cc...)
	sent = dedupeAddresses(sent)

	if recvDelta != 0 {
		if err := c.bumpAddresses(ctx, tx, recv, false, recvDelta, in.Now); err != nil {
			return err
		}
	}

	if sentDelta != 0 {
		if err := c.bumpAddresses(ctx, tx, sent, true, sentDelta, in.Now); err != nil {
			return err
		}
	}

	return nil
}

// addressDirection reports whether a Message-ID currently counts as sent (its
// To+Cc are sent contacts) and as received (its From is a received contact),
// decided from the whole set of folders its copies live in, not the one copy
// being ingested (SPEC §12.4/§12.5, plan-review note 1).
//
// Precedence over the set:
//   - a copy in the sent folder means the message was authored: sent contacts
//     are credited, the sender is not received (they are the user);
//   - else a copy in junk, trash or drafts suppresses both directions — spam
//     must never poison autocomplete, and a draft is not yet delivered;
//   - else the message is received: its From counts, whether it also lives in
//     All Mail and whether that mirror is the only copy (an archived message).
//
// The All-Mail mirror is neutral evidence: it never grants a direction on its
// own when a decisive folder is present, so Junk+All Mail stays uncounted while
// an archived-only message still counts as received.
func (c *Cache) addressDirection(ctx context.Context, tx *sql.Tx, messageID string) (bool, bool, error) {
	if messageID == "" {
		return false, false, nil
	}

	st, err := c.txStmt(ctx, tx, sqlAddressDirection)
	if err != nil {
		return false, false, fmt.Errorf("store: address direction: %w", err)
	}

	rows, err := st.QueryContext(ctx, messageID)
	if err != nil {
		return false, false, fmt.Errorf("store: address direction: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var anySent, anySuppress, anyCopy bool

	for rows.Next() {
		var role string
		if err := rows.Scan(&role); err != nil {
			return false, false, fmt.Errorf("store: scan address direction: %w", err)
		}

		anyCopy = true

		switch role {
		case RoleSent:
			anySent = true
		case RoleJunk, RoleTrash, RoleDrafts:
			anySuppress = true
		case RoleInbox, RoleArchive, RoleAll, "":
			// Received evidence (All Mail and unnamed folders included).
		}
	}

	if err := rows.Err(); err != nil {
		return false, false, fmt.Errorf("store: address direction rows: %w", err)
	}

	recv, sent := directionFromRoles(anySent, anySuppress, anyCopy)

	return recv, sent, nil
}

// directionFromRoles maps the roles seen across a message's copies to the
// counters its From (received) and To+Cc (sent) addresses earn. Precedence:
// authored (sent) wins, then suppression (junk/trash/drafts), then received.
func directionFromRoles(anySent, anySuppress, anyCopy bool) (recv bool, sent bool) {
	switch {
	case anySent:
		return false, true
	case anySuppress:
		return false, false
	case anyCopy:
		return true, false
	default:
		return false, false
	}
}

// intDelta returns the signed change in a counter direction: +1 when it turned
// on, -1 when it turned off, 0 when unchanged.
func intDelta(before, after bool) int {
	switch {
	case after && !before:
		return 1
	case before && !after:
		return -1
	default:
		return 0
	}
}

// bumpAddresses applies a signed delta to one counter for every address in a
// transaction. A negative delta reverses an earlier bump when a decisive folder
// arrives after a neutral copy.
func (c *Cache) bumpAddresses(ctx context.Context, tx *sql.Tx, addrs []Address, sent bool, delta int, now time.Time) error {
	var sentInc, recvInc int
	if sent {
		sentInc = delta
	} else {
		recvInc = delta
	}

	st, err := c.txStmt(ctx, tx, sqlBumpAddress)
	if err != nil {
		return fmt.Errorf("store: bump ingest address: %w", err)
	}

	for _, a := range addrs {
		if a.Addr == "" {
			continue
		}

		if _, err := st.ExecContext(ctx,
			a.Addr, a.Name, sentInc, recvInc, now.Unix(), sentInc, recvInc); err != nil {
			return fmt.Errorf("store: bump ingest address: %w", err)
		}
	}

	return nil
}

// dedupeAddresses removes duplicate and empty addresses, keeping the first
// display name seen and a stable order.
func dedupeAddresses(addrs []Address) []Address {
	seen := make(map[string]struct{}, len(addrs))

	out := make([]Address, 0, len(addrs))

	for _, a := range addrs {
		if a.Addr == "" {
			continue
		}

		if _, ok := seen[a.Addr]; ok {
			continue
		}

		seen[a.Addr] = struct{}{}

		out = append(out, a)
	}

	return out
}

// DropFolderMessages deletes every cached message in a folder (bodies, parts and
// FTS cascade) and resets the folder's backfill cursor, keeping `threads` and
// `thread_refs` so re-ingest rejoins the same conversations with stable keys
// (SPEC §10 P5, plan 2.4). Thread counts, last dates and address counters are
// reconciled from the surviving rows, so a re-ingest under a new UIDVALIDITY
// counts each message once rather than twice (plan 2.3, plan-review note 4, review
// B1).
//
// Zero-message threads are kept rather than pruned: with newest-first ingest a
// thread's older messages may not have returned yet, and pruning would discard
// its refs and regenerate its key.
func (c *Cache) DropFolderMessages(ctx context.Context, folderID int64) error {
	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin folder drop: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	if err := c.dropFolderRows(ctx, tx, folderID); err != nil {
		return err
	}

	if _, err := tx.ExecContext(ctx,
		`UPDATE folders SET oldest_synced_uid = 0 WHERE id = ?`, folderID); err != nil {
		return fmt.Errorf("store: reset backfill cursor: %w", err)
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit folder drop: %w", err)
	}

	c.log.Info("store: cache folder messages dropped", "user_hash", c.hash.prefix())

	return nil
}

// dropFolderRows deletes a folder's messages inside tx and reconciles the thread
// counts and address counters the deleted copies had earned, from the surviving
// rows. It is the shared body of DropFolderMessages (a validity bump, cursor
// reset) and DeleteFolder (a vanished folder, row removed). Address counters are
// reversed exactly as a drop removes evidence, so a re-ingest neither doubles nor
// negates sent_count/recv_count; the clamp in reconcileAddresses keeps a counter
// from going negative on a transient intermediate state (review B1).
func (c *Cache) dropFolderRows(ctx context.Context, tx *sql.Tx, folderID int64) error {
	dropped, err := c.droppedAddressContribution(ctx, tx, folderID)
	if err != nil {
		return err
	}

	// Record the address direction each dropped Message-ID has *before* the rows
	// vanish, so the post-delete direction (from the surviving copies) can be
	// diffed against it.
	before := make(map[string]direction, len(dropped))

	for _, id := range dropped {
		recv, sent, err := c.addressDirection(ctx, tx, id.MessageID)
		if err != nil {
			return err
		}

		before[id.MessageID] = direction{recv: recv, sent: sent}
	}

	threadIDs, err := c.droppedThreadIDs(ctx, tx, folderID)
	if err != nil {
		return err
	}

	if _, err := c.execTx(ctx, tx, sqlDeleteFolderMessages, folderID); err != nil {
		return fmt.Errorf("store: drop folder messages: %w", err)
	}

	for _, id := range threadIDs {
		if err := c.recomputeThread(ctx, tx, id); err != nil {
			return err
		}
	}

	return c.reconcileAddresses(ctx, tx, dropped, before)
}

// direction is the pair of address-counter directions a message's folder set
// implies: its From counts as received, its To+Cc as sent.
type direction struct {
	recv bool
	sent bool
}

// droppedAddress is one distinct Message-ID a folder drop removes, with the
// address lists its counters were bumped from (taken from the stored copy so the
// reversal credits the same addresses).
type droppedAddress struct {
	MessageID string
	From      []Address
	To        []Address
	Cc        []Address
}

// droppedAddressContribution lists the distinct non-empty Message-IDs a folder's
// messages carry, with their From/To/Cc address lists, before the rows are
// deleted. Synthetic ids (always non-empty) are included: they too can earn a
// received counter.
func (c *Cache) droppedAddressContribution(ctx context.Context, tx *sql.Tx, folderID int64) ([]droppedAddress, error) {
	st, err := c.txStmt(ctx, tx, sqlDroppedAddresses)
	if err != nil {
		return nil, fmt.Errorf("store: list dropped addresses: %w", err)
	}

	rows, err := st.QueryContext(ctx, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: list dropped addresses: %w", err)
	}

	defer func() { _ = rows.Close() }()

	seen := make(map[string]struct{})

	var out []droppedAddress

	for rows.Next() {
		var (
			id       string
			fromName string
			fromAddr string
			toJSON   sql.NullString
			ccJSON   sql.NullString
			to, cc   []Address
		)

		if err := rows.Scan(&id, &fromName, &fromAddr, &toJSON, &ccJSON); err != nil {
			return nil, fmt.Errorf("store: scan dropped address: %w", err)
		}

		if _, dup := seen[id]; dup {
			continue
		}

		seen[id] = struct{}{}

		to, err = unmarshalAddresses(toJSON)
		if err != nil {
			return nil, err
		}

		cc, err = unmarshalAddresses(ccJSON)
		if err != nil {
			return nil, err
		}

		item := droppedAddress{MessageID: id, To: to, Cc: cc}
		if fromAddr != "" {
			item.From = []Address{{Name: fromName, Addr: fromAddr}}
		}

		out = append(out, item)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: dropped addresses rows: %w", err)
	}

	return out, nil
}

// droppedThreadIDs lists the distinct thread ids a folder's messages point at,
// so their counts can be recomputed after the rows are removed.
func (c *Cache) droppedThreadIDs(ctx context.Context, tx *sql.Tx, folderID int64) ([]int64, error) {
	st, err := c.txStmt(ctx, tx, sqlDroppedThreads)
	if err != nil {
		return nil, fmt.Errorf("store: list dropped threads: %w", err)
	}

	rows, err := st.QueryContext(ctx, folderID)
	if err != nil {
		return nil, fmt.Errorf("store: list dropped threads: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var ids []int64

	for rows.Next() {
		var id int64
		if err := rows.Scan(&id); err != nil {
			return nil, fmt.Errorf("store: scan dropped thread: %w", err)
		}

		ids = append(ids, id)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: dropped threads rows: %w", err)
	}

	return ids, nil
}

// reconcileAddresses reverses the address-counter bumps a drop removes. For each
// dropped Message-ID it diffs the direction the message implied before the drop
// against the direction its surviving copies imply now and applies the signed
// change, using the same From/To/Cc lists the original bump used. A message
// fully removed turns its direction off; a message whose only surviving copy
// moves it from sent to received (a Sent copy dropped, an All-Mail mirror kept)
// flips both directions. No last_seen change on the reversal path: a subsequent
// re-ingest stamps it.
func (c *Cache) reconcileAddresses(ctx context.Context, tx *sql.Tx, dropped []droppedAddress, before map[string]direction) error {
	for _, item := range dropped {
		afterRecv, afterSent, err := c.addressDirection(ctx, tx, item.MessageID)
		if err != nil {
			return err
		}

		was := before[item.MessageID]
		recvDelta := intDelta(was.recv, afterRecv)
		sentDelta := intDelta(was.sent, afterSent)

		if recvDelta != 0 {
			if err := c.reconcileAddressCounts(ctx, tx, item.From, false, recvDelta); err != nil {
				return err
			}
		}

		if sentDelta != 0 {
			sent := dedupeAddresses(append(append([]Address(nil), item.To...), item.Cc...))
			if err := c.reconcileAddressCounts(ctx, tx, sent, true, sentDelta); err != nil {
				return err
			}
		}
	}

	return nil
}

// reconcileAddressCounts applies a signed delta to the sent or received counter,
// clamped at zero, without moving last_seen (the reversal path has no clock, and
// a re-ingest re-stamps it).
func (c *Cache) reconcileAddressCounts(ctx context.Context, tx *sql.Tx, addrs []Address, sent bool, delta int) error {
	var sentInc, recvInc int
	if sent {
		sentInc = delta
	} else {
		recvInc = delta
	}

	st, err := c.txStmt(ctx, tx, sqlReconcileAddress)
	if err != nil {
		return fmt.Errorf("store: reconcile address: %w", err)
	}

	for _, a := range dedupeAddresses(addrs) {
		if a.Addr == "" {
			continue
		}

		if _, err := st.ExecContext(ctx,
			a.Addr, a.Name, sentInc, recvInc, sentInc, recvInc); err != nil {
			return fmt.Errorf("store: reconcile address: %w", err)
		}
	}

	return nil
}

// recomputeThread rebuilds a thread's message_count (distinct Message-IDs, copies
// once) and last_date from its surviving message rows. A thread with no
// surviving rows keeps its row with zero count and date (plan 2.4).
func (c *Cache) recomputeThread(ctx context.Context, tx *sql.Tx, threadID int64) error {
	var (
		count    int
		lastDate sql.NullInt64
	)

	st, err := c.txStmt(ctx, tx, sqlRecomputeThread)
	if err != nil {
		return fmt.Errorf("store: recompute thread: %w", err)
	}

	if err := st.QueryRowContext(ctx, threadID).Scan(&count, &lastDate); err != nil {
		return fmt.Errorf("store: recompute thread: %w", err)
	}

	last := int64(0)
	if lastDate.Valid {
		last = lastDate.Int64
	}

	if _, err := c.execTx(ctx, tx, sqlUpdateRecomputedThread, count, last, threadID); err != nil {
		return fmt.Errorf("store: update recomputed thread: %w", err)
	}

	return nil
}

// MessageUIDBounds returns a folder's highest and lowest cached UID and the row
// count. A folder with no cached messages reports zeroes. The worker uses it to
// pick the new-message window (above the highest) and to know how much is cached.
func (c *Cache) MessageUIDBounds(ctx context.Context, folderID int64) (uint32, uint32, int, error) {
	var (
		highest sql.NullInt64
		lowest  sql.NullInt64
		count   int
	)

	err := c.db.QueryRowContext(ctx,
		`SELECT MAX(uid), MIN(uid), COUNT(*) FROM messages WHERE folder_id = ?`, folderID).
		Scan(&highest, &lowest, &count)
	if err != nil {
		return 0, 0, 0, fmt.Errorf("store: message uid bounds: %w", err)
	}

	var hi, lo uint32
	if highest.Valid {
		hi = uint32(highest.Int64)
	}

	if lowest.Valid {
		lo = uint32(lowest.Int64)
	}

	return hi, lo, count, nil
}

// SetOldestSyncedUID records a folder's backfill cursor. 1 means the folder is
// complete (every UID down to 1 is cached); a larger value resumes backfill
// below it; 0 means unstarted (SPEC §9.2, plan 2.5).
func (c *Cache) SetOldestSyncedUID(ctx context.Context, folderID int64, uid uint32) error {
	if _, err := c.db.ExecContext(ctx,
		`UPDATE folders SET oldest_synced_uid = ? WHERE id = ?`, uid, folderID); err != nil {
		return fmt.Errorf("store: set oldest synced uid: %w", err)
	}

	return nil
}

// OldestSyncedUID returns a folder's backfill cursor (1 = complete, 0 =
// unstarted).
func (c *Cache) OldestSyncedUID(ctx context.Context, folderID int64) (uint32, error) {
	var uid uint32

	err := c.db.QueryRowContext(ctx,
		`SELECT oldest_synced_uid FROM folders WHERE id = ?`, folderID).Scan(&uid)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: folder %d: %w", folderID, ErrNotFound)
	}

	if err != nil {
		return 0, fmt.Errorf("store: read oldest synced uid: %w", err)
	}

	return uid, nil
}

// FolderUIDValidity returns a folder row's current UIDVALIDITY, read fresh from
// the cache so a select-time reconcile compares against what syncFolders just
// recorded rather than a pass-start snapshot.
func (c *Cache) FolderUIDValidity(ctx context.Context, folderID int64) (uint32, error) {
	var v uint32

	err := c.db.QueryRowContext(ctx,
		`SELECT uidvalidity FROM folders WHERE id = ?`, folderID).Scan(&v)
	if errors.Is(err, sql.ErrNoRows) {
		return 0, fmt.Errorf("store: folder %d: %w", folderID, ErrNotFound)
	}

	if err != nil {
		return 0, fmt.Errorf("store: read folder uidvalidity: %w", err)
	}

	return v, nil
}

// SaveFolderUIDValidity records a folder's UIDVALIDITY without touching its
// other columns, for the select-time reconcile.
func (c *Cache) SaveFolderUIDValidity(ctx context.Context, folderID int64, uidValidity uint32) error {
	if _, err := c.db.ExecContext(ctx,
		`UPDATE folders SET uidvalidity = ? WHERE id = ?`, uidValidity, folderID); err != nil {
		return fmt.Errorf("store: save folder uidvalidity: %w", err)
	}

	return nil
}
