package store

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"sort"
	"strings"
	"time"
)

// This file implements the conversation detail read (018, SPEC §8.3, §10): one
// conversation with its copies of a Message-ID de-duplicated server-side, plus
// the mark-seen cache helper 018 and later actions reuse. It reads the cache,
// except MarkSeen which the worker calls only after a successful IMAP STORE.

// DetailMessage is one de-duplicated conversation member, shaped for the
// conversation view. ID is the canonical cache row id consumed by /html, parts
// and raw, so the SPA can reuse those endpoints unchanged (plan §2.1).
type DetailMessage struct {
	ID            int64
	From          Address
	To            []Address
	Cc            []Address
	ReplyTo       string
	MessageID     string
	InReplyTo     string
	References    []string
	Subject       string
	Snippet       string
	Date          time.Time
	Folders       []ThreadFolder
	Unread        bool
	Starred       bool
	HasAttachment bool
	Parts         []Part
}

// ThreadDetail is one conversation opened from a list row (plan §2.1). Messages
// are ordered oldest first; Folders is the union of every copy's folder chips.
type ThreadDetail struct {
	Key           string
	Subject       string
	Folders       []ThreadFolder
	Messages      []DetailMessage
	Unread        bool
	Starred       bool
	HasAttachment bool
}

// detailCopy is one cache row of a conversation's display set.
type detailCopy struct {
	id            int64
	folderID      int64
	messageID     string
	inReplyTo     string
	refs          string
	fromName      string
	fromAddr      string
	toJSON        sql.NullString
	ccJSON        sql.NullString
	replyTo       string
	subject       string
	snippet       string
	flags         []string
	hasAttachment bool
	bodyState     string
	date          time.Time
}

// detailGroup is one Message-ID's copies; rows without an id stand alone.
type detailGroup struct {
	canonical detailCopy
	copies    []detailCopy
}

// ThreadByKey returns the conversation whose thread key is key under view's
// display predicate. Junk/trash copies are excluded by default (the list
// default) and included for Spam/Trash (plan §2.2). A key from another user's
// cache is simply absent, so it is ErrNotFound (P4).
func (c *Cache) ThreadByKey(ctx context.Context, key string, v View) (ThreadDetail, error) {
	var threadID int64

	err := c.db.QueryRowContext(ctx, `SELECT id FROM threads WHERE key = ?`, key).Scan(&threadID)
	if errors.Is(err, sql.ErrNoRows) {
		return ThreadDetail{}, fmt.Errorf("store: thread %q: %w", key, ErrNotFound)
	}

	if err != nil {
		return ThreadDetail{}, fmt.Errorf("store: thread by key: %w", err)
	}

	display, err := c.detailDisplay(ctx, v)
	if err != nil {
		return ThreadDetail{}, err
	}

	copies, err := c.detailCopies(ctx, threadID, display)
	if err != nil {
		return ThreadDetail{}, err
	}

	// A thread with no message in the requested display set (e.g. only junk
	// copies under the default view) is not visible here: 404, not an empty
	// conversation (plan §2.2).
	if len(copies) == 0 {
		return ThreadDetail{}, fmt.Errorf("store: thread %q: %w", key, ErrNotFound)
	}

	groups := groupDetailCopies(copies)
	sort.Slice(groups, func(i, j int) bool {
		if groups[i].canonical.date.Equal(groups[j].canonical.date) {
			return groups[i].canonical.id < groups[j].canonical.id
		}

		return groups[i].canonical.date.Before(groups[j].canonical.date)
	})

	detail := ThreadDetail{Key: key}
	allFolders := make(map[int64]struct{})

	for _, g := range groups {
		msg, err := c.detailMessage(ctx, g)
		if err != nil {
			return ThreadDetail{}, err
		}

		detail.Messages = append(detail.Messages, msg)
		detail.Unread = detail.Unread || msg.Unread
		detail.Starred = detail.Starred || msg.Starred
		detail.HasAttachment = detail.HasAttachment || msg.HasAttachment

		for _, f := range msg.Folders {
			allFolders[f.ID] = struct{}{}
		}
	}

	if n := len(detail.Messages); n > 0 {
		detail.Subject = detail.Messages[n-1].Subject
	}

	detail.Folders, err = c.folderChips(ctx, allFolders)
	if err != nil {
		return ThreadDetail{}, err
	}

	if detail.Messages == nil {
		detail.Messages = []DetailMessage{}
	}

	return detail, nil
}

// detailDisplay resolves the display predicate for a detail request. An empty
// view is the list default: the whole conversation minus junk and trash. A
// search view shows the conversation whole, junk and trash included: the SPA
// sends view=search (without q) for detail and actions, so the api cannot
// recompute the query's scope here; the conversation the user opened from a
// search is opened as itself, and its own copies decide what is shown (029
// review B5). This matches the list, which lifts the display exclusion whenever
// the search reaches junk/trash, so a hit shown by a search is also openable and
// actionable.
func (c *Cache) detailDisplay(ctx context.Context, v View) (predicate, error) {
	switch v.Kind {
	case "":
		return andPredicate(displayPredicate(true, true), notPendingSQL()), nil
	case ViewSearch:
		return andPredicate(displayPredicate(false, false), notPendingSQL()), nil
	}

	_, display, err := c.viewPredicates(ctx, v)
	if err != nil {
		return predicate{}, err
	}

	return display, nil
}

// detailCopies loads the conversation's display rows, oldest first.
func (c *Cache) detailCopies(ctx context.Context, threadID int64, display predicate) ([]detailCopy, error) {
	q := `
		SELECT m.id, m.folder_id, m.message_id, m.in_reply_to, m.refs, m.from_name, m.from_addr,
		       m.to_json, m.cc_json, m.reply_to, m.subject, m.snippet, m.flags, m.has_attachment,
		       m.body_state, ` + newestDateSQL + `
		FROM messages m JOIN folders f ON f.id = m.folder_id
		WHERE m.thread_id = ? AND ` + display.sql + `
		ORDER BY ` + newestDateSQL + ` ASC, m.id ASC`

	args := append([]any{threadID}, display.args...)

	rows, err := c.db.QueryContext(ctx, q, args...)
	if err != nil {
		return nil, fmt.Errorf("store: load detail copies: %w", err)
	}

	defer func() { _ = rows.Close() }()

	var out []detailCopy

	for rows.Next() {
		var (
			m     detailCopy
			flags string
			date  int64
		)

		if err := rows.Scan(&m.id, &m.folderID, &m.messageID, &m.inReplyTo, &m.refs, &m.fromName, &m.fromAddr,
			&m.toJSON, &m.ccJSON, &m.replyTo, &m.subject, &m.snippet, &flags,
			&m.hasAttachment, &m.bodyState, &date); err != nil {
			return nil, fmt.Errorf("store: scan detail copy: %w", err)
		}

		m.date = time.Unix(date, 0).UTC()

		if jerr := json.Unmarshal([]byte(flags), &m.flags); jerr != nil {
			m.flags = nil
		}

		out = append(out, m)
	}

	if err := rows.Err(); err != nil {
		return nil, fmt.Errorf("store: load detail copies: %w", err)
	}

	return out, nil
}

// groupDetailCopies groups copies by non-empty message_id. Rows without an id
// stand alone (the same rule as ThreadRow.MessageCount). The canonical copy is
// the lowest-id body-bearing row (body_state full/text), else the lowest-id
// row, so opening does not refetch a body another copy already holds.
func groupDetailCopies(copies []detailCopy) []detailGroup {
	order := make([]string, 0, len(copies))
	groups := make(map[string]*detailGroup, len(copies))

	for _, copy := range copies {
		key := copy.messageID
		if key == "" {
			key = fmt.Sprintf("row:%d", copy.id)
		}

		g, ok := groups[key]
		if !ok {
			g = &detailGroup{canonical: copy}
			groups[key] = g
			order = append(order, key)
		}

		g.copies = append(g.copies, copy)
		if betterCanonical(copy, g.canonical) {
			g.canonical = copy
		}
	}

	out := make([]detailGroup, 0, len(order))
	for _, key := range order {
		out = append(out, *groups[key])
	}

	return out
}

// bodyBearing reports whether a body_state means the body is already cached.
func bodyBearing(state string) bool {
	return state == "full" || state == "text"
}

// betterCanonical reports whether candidate is a better canonical row than
// current: a body-bearing copy wins, and within a tier the lower row id wins.
func betterCanonical(candidate, current detailCopy) bool {
	candBody := bodyBearing(candidate.bodyState)
	curBody := bodyBearing(current.bodyState)

	if candBody != curBody {
		return candBody
	}

	return candidate.id < current.id
}

// detailMessage builds one wire-shaped message from a Message-ID group. Flags
// and folders are the union of every copy; header fields and parts come from the
// canonical copy (plan §2.2).
func (c *Cache) detailMessage(ctx context.Context, g detailGroup) (DetailMessage, error) {
	canon := g.canonical

	msg := DetailMessage{
		ID:            canon.id,
		From:          Address{Name: canon.fromName, Addr: canon.fromAddr},
		ReplyTo:       canon.replyTo,
		MessageID:     canon.messageID,
		InReplyTo:     canon.inReplyTo,
		References:    splitRefs(canon.refs),
		Subject:       canon.subject,
		Snippet:       canon.snippet,
		Date:          canon.date,
		HasAttachment: canon.hasAttachment,
	}

	if err := json.Unmarshal([]byte(nullString(canon.toJSON)), &msg.To); err != nil {
		msg.To = nil
	}

	if err := json.Unmarshal([]byte(nullString(canon.ccJSON)), &msg.Cc); err != nil {
		msg.Cc = nil
	}

	folders := make(map[int64]struct{})

	for _, copy := range g.copies {
		folders[copy.folderID] = struct{}{}

		if !messageHasFlag(copy.flags, "\\Seen") {
			msg.Unread = true
		}

		if messageHasFlag(copy.flags, "\\Flagged") {
			msg.Starred = true
		}

		if copy.hasAttachment {
			msg.HasAttachment = true
		}
	}

	var err error

	msg.Folders, err = c.folderChips(ctx, folders)
	if err != nil {
		return DetailMessage{}, err
	}

	msg.Parts, err = c.Parts(ctx, canon.id)
	if err != nil {
		return DetailMessage{}, err
	}

	if msg.Parts == nil {
		msg.Parts = []Part{}
	}

	return msg, nil
}

// nullString returns a nullable string's value or the empty string.
func nullString(s sql.NullString) string {
	if s.Valid {
		return s.String
	}

	return ""
}

// splitRefs splits the space-separated References column into ids, dropping
// empty fields. A message with no References yields an empty (non-nil) slice so
// the wire form is [] rather than null.
func splitRefs(raw string) []string {
	fields := strings.Fields(raw)
	if fields == nil {
		return []string{}
	}

	return fields
}

// MarkSeen adds \Seen to the named message rows in one transaction, preserving
// every other flag. Missing rows are skipped (a raced delete). It is the cache
// half of mark-read-on-open, called by the worker only after the IMAP STORE
// succeeded (plan §2.3).
func (c *Cache) MarkSeen(ctx context.Context, ids []int64) error {
	if len(ids) == 0 {
		return nil
	}

	tx, err := c.db.BeginTx(ctx, nil)
	if err != nil {
		return fmt.Errorf("store: begin mark seen: %w", err)
	}

	defer func() { _ = tx.Rollback() }()

	for _, id := range ids {
		var raw string

		err := tx.QueryRowContext(ctx, `SELECT flags FROM messages WHERE id = ?`, id).Scan(&raw)
		if errors.Is(err, sql.ErrNoRows) {
			continue
		}

		if err != nil {
			return fmt.Errorf("store: read flags for seen: %w", err)
		}

		var flags []string
		if jerr := json.Unmarshal([]byte(raw), &flags); jerr != nil {
			flags = nil
		}

		if messageHasFlag(flags, "\\Seen") {
			continue
		}

		flags = append(flags, "\\Seen")

		next, merr := json.Marshal(flags)
		if merr != nil {
			return fmt.Errorf("store: encode seen flags: %w", merr)
		}

		if _, uerr := tx.ExecContext(ctx,
			`UPDATE messages SET flags = ? WHERE id = ?`, string(next), id); uerr != nil {
			return fmt.Errorf("store: mark seen: %w", uerr)
		}
	}

	if err := tx.Commit(); err != nil {
		return fmt.Errorf("store: commit mark seen: %w", err)
	}

	return nil
}
