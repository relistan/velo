// This file holds the fake mail server's shared, in-memory mailbox model. Every
// connection a FakeMailServer hands out (the auth suite's Dial, the mailbox
// contract's Opener and a test's SecondClient) reads and writes the same model,
// so one connection can drive IDLE while another appends or flags — the P1
// second-client view (TESTING.md §5.1, plan §2.4). It is not a go-imap server:
// the fake implements imapc's Session interface directly.
package imapctest

import (
	"bytes"
	"encoding/base64"
	"fmt"
	"io"
	"mime"
	"mime/multipart"
	"mime/quotedprintable"
	netmail "net/mail"
	"sort"
	"strings"
	"sync"
	"time"

	"velo/internal/imapc"
)

// fakeMessage is one stored message. flags and modseq are the mutable state a
// STORE changes; raw is the immutable RFC 5322 bytes.
type fakeMessage struct {
	uid          imapc.UID
	flags        map[imapc.Flag]struct{}
	modseq       uint64
	internalDate time.Time
	raw          []byte
}

// flagList returns the message's flags sorted, so assertions are stable.
func (m *fakeMessage) flagList() []imapc.Flag {
	out := make([]imapc.Flag, 0, len(m.flags))
	for f := range m.flags {
		out = append(out, f)
	}

	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })

	return out
}

// fakeMailbox is one folder: its identity, validity and ordered messages.
type fakeMailbox struct {
	name        string
	delim       rune
	attrs       []string
	uidValidity uint32
	uidNext     imapc.UID
	modseq      uint64
	messages    []*fakeMessage
}

// fakeStore is the shared mailbox model. A single mutex guards every field:
// operations are short and a fake never needs fine-grained concurrency.
type fakeStore struct {
	mu           sync.Mutex
	boxes        map[string]*fakeMailbox
	order        []string
	nextValidity uint32
	subs         []*idleSub
	// delim is the hierarchy delimiter new folders report; zero means '/'.
	delim rune

	// omitCopyUID makes MOVE/COPY report an empty destination UID set, the
	// server that gives no COPYUID mapping (SPEC §8.5, 021 plan §3). It is
	// how a test drives the Message-ID-search undo fallback.
	omitCopyUID bool
	// noKeywords drops the \* wildcard from SELECT PERMANENTFLAGS, the server
	// that refuses keyword storage (SPEC §8.4, 021 plan §2).
	noKeywords bool
}

// idleSub is one subscribed IDLE handler for a folder.
type idleSub struct {
	folder  string
	handler imapc.UpdateHandler
}

func newFakeStore() *fakeStore {
	return &fakeStore{boxes: make(map[string]*fakeMailbox)}
}

// subscribe registers handler to receive updates for folder.
func (s *fakeStore) subscribe(folder string, handler imapc.UpdateHandler) *idleSub {
	s.mu.Lock()
	defer s.mu.Unlock()

	sub := &idleSub{folder: folder, handler: handler}
	s.subs = append(s.subs, sub)

	return sub
}

// unsubscribe removes sub.
func (s *fakeStore) unsubscribe(sub *idleSub) {
	s.mu.Lock()
	defer s.mu.Unlock()

	filtered := s.subs[:0]
	for _, existing := range s.subs {
		if existing != sub {
			filtered = append(filtered, existing)
		}
	}

	s.subs = filtered
}

// notify delivers an update to every idle subscriber of folder. It snapshots
// the handlers under the lock and calls them after unlocking, so a handler may
// re-enter the store without deadlocking.
func (s *fakeStore) notify(folder string, u imapc.Update) {
	s.mu.Lock()
	var handlers []imapc.UpdateHandler

	for _, sub := range s.subs {
		if sub.folder == folder {
			handlers = append(handlers, sub.handler)
		}
	}
	s.mu.Unlock()

	for _, h := range handlers {
		h(u)
	}
}

// nextModSeq bumps the mailbox's MODSEQ and returns the new value.
func (b *fakeMailbox) nextModSeq() uint64 {
	b.modseq++

	return b.modseq
}

// seedFolder creates a folder if it does not exist, returning its UIDVALIDITY.
// Re-creating a deleted folder gets a fresh UIDVALIDITY (matched to the memory
// server's prevUidValidity bump, plan-review note 1).
func (s *fakeStore) seedFolder(name string, attrs []string) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()

	return s.createLocked(name, attrs)
}

// createLocked creates a folder under the store lock (or refreshes an existing
// folder's attributes), returning its UIDVALIDITY.
func (s *fakeStore) createLocked(name string, attrs []string) uint32 {
	if existing, ok := s.boxes[name]; ok {
		existing.attrs = append([]string(nil), attrs...)

		return existing.uidValidity
	}

	s.nextValidity++

	delim := s.delim
	if delim == 0 {
		delim = '/'
	}

	box := &fakeMailbox{
		name:        name,
		delim:       delim,
		attrs:       append([]string(nil), attrs...),
		uidValidity: s.nextValidity,
		uidNext:     1,
		modseq:      0,
	}
	s.boxes[name] = box
	s.order = append(s.order, name)

	return box.uidValidity
}

// deleteFolder removes a folder, so a later seed gets a new UIDVALIDITY.
func (s *fakeStore) deleteFolder(name string) {
	s.mu.Lock()
	defer s.mu.Unlock()

	s.deleteLocked(name)
}

// deleteLocked removes a folder under the store lock.
func (s *fakeStore) deleteLocked(name string) {
	if _, ok := s.boxes[name]; !ok {
		return
	}

	delete(s.boxes, name)

	filtered := s.order[:0]
	for _, n := range s.order {
		if n != name {
			filtered = append(filtered, n)
		}
	}

	s.order = filtered
}

// createFolder creates a new folder, or fails with ErrFolderExists when one with
// that name already exists (013, the memory server's ALREADYEXISTS).
func (s *fakeStore) createFolder(name string, attrs []string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.boxes[name]; ok {
		return imapc.ErrFolderExists
	}

	s.createLocked(name, attrs)

	return nil
}

// renameFolder renames a folder and, like most servers, carries its subtree
// (013). A missing source is ErrFolderNotFound; an existing destination is
// ErrFolderExists.
func (s *fakeStore) renameFolder(oldName, newName string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.boxes[oldName]; !ok {
		return imapc.ErrFolderNotFound
	}

	if _, ok := s.boxes[newName]; ok {
		return imapc.ErrFolderExists
	}

	prefix := oldName + "/"

	// Rename the folder and every descendant, preserving order.
	for i, name := range s.order {
		switch {
		case name == oldName:
			s.order[i] = newName
			s.boxes[newName] = s.boxes[name]
			s.boxes[newName].name = newName
			delete(s.boxes, name)
		case strings.HasPrefix(name, prefix):
			child := newName + "/" + strings.TrimPrefix(name, prefix)
			s.order[i] = child
			s.boxes[child] = s.boxes[name]
			s.boxes[child].name = child
			delete(s.boxes, name)
		}
	}

	return nil
}

// deleteMailbox removes an existing folder, or reports ErrFolderNotFound (013).
func (s *fakeStore) deleteMailbox(name string) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	if _, ok := s.boxes[name]; !ok {
		return imapc.ErrFolderNotFound
	}

	s.deleteLocked(name)

	return nil
}

// appendMessage stores raw in name and returns its assigned UID and the new
// message count.
func (s *fakeStore) appendMessage(name string, raw []byte, flags []string, t time.Time) (imapc.UID, uint32, error) {
	s.mu.Lock()

	box, ok := s.boxes[name]
	if !ok {
		s.mu.Unlock()

		return 0, 0, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	msg := &fakeMessage{
		uid:          box.uidNext,
		flags:        make(map[imapc.Flag]struct{}),
		internalDate: t,
		raw:          append([]byte(nil), raw...),
	}
	box.uidNext++
	msg.modseq = box.nextModSeq()

	for _, f := range flags {
		msg.flags[canonFlag(f)] = struct{}{}
	}

	box.messages = append(box.messages, msg)
	uid := msg.uid
	count := uint32(len(box.messages))
	s.mu.Unlock()

	s.notify(name, imapc.Update{Kind: imapc.UpdateExists, NumMessages: count})

	return uid, count, nil
}

// canonFlag normalises a flag so \Seen and \seen collapse.
func canonFlag(f string) imapc.Flag {
	return imapc.Flag(strings.ToLower(f))
}

// uidValidityOf returns a folder's UIDVALIDITY (zero if it does not exist).
func (s *fakeStore) uidValidityOf(name string) uint32 {
	s.mu.Lock()
	defer s.mu.Unlock()

	if box, ok := s.boxes[name]; ok {
		return box.uidValidity
	}

	return 0
}

// list returns the folders matching pattern, with their attributes.
func (s *fakeStore) list(pattern string) []imapc.Folder {
	s.mu.Lock()
	defer s.mu.Unlock()

	var out []imapc.Folder

	for _, name := range s.order {
		if !matchPattern(pattern, name) {
			continue
		}

		box := s.boxes[name]
		f := imapc.Folder{Name: box.name, Delimiter: box.delim}
		f.Attributes = append(f.Attributes, box.attrs...)
		sort.Strings(f.Attributes)
		out = append(out, f)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].Name < out[j].Name })

	return out
}

// matchPattern is a small LIST matcher: "" and "*" match everything, "%" and
// "*" are wildcards within the name, and everything else is a literal prefix
// match. It is enough for the contract's rows.
func matchPattern(pattern, name string) bool {
	if pattern == "" || pattern == "*" {
		return true
	}

	// Translate the two IMAP wildcards to a simple prefix/contains test.
	if strings.HasSuffix(pattern, "*") {
		return strings.HasPrefix(name, strings.TrimSuffix(pattern, "*"))
	}

	if pattern == "%" {
		return !strings.Contains(name, string('/'))
	}

	return pattern == name
}

// selectData assembles SELECT/EXAMINE data for a folder.
func (s *fakeStore) selectData(name string) (imapc.SelectData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	box, ok := s.boxes[name]
	if !ok {
		return imapc.SelectData{}, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	permanent := append(standardFlags(), imapc.FlagWildcard)
	if s.noKeywords {
		permanent = standardFlags()
	}

	return imapc.SelectData{
		Flags:          standardFlags(),
		PermanentFlags: permanent,
		NumMessages:    uint32(len(box.messages)),
		UIDNext:        box.uidNext,
		UIDValidity:    box.uidValidity,
		HighestModSeq:  box.modseq,
	}, nil
}

// statusData assembles STATUS data for a folder.
func (s *fakeStore) statusData(name string) (imapc.StatusData, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	box, ok := s.boxes[name]
	if !ok {
		return imapc.StatusData{}, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	count := uint32(len(box.messages))
	unseen := uint32(0)

	for _, m := range box.messages {
		if _, seen := m.flags[canonFlag(string(imapc.FlagSeen))]; !seen {
			unseen++
		}
	}

	return imapc.StatusData{
		Mailbox:       name,
		NumMessages:   &count,
		NumUnseen:     &unseen,
		UIDNext:       box.uidNext,
		UIDValidity:   box.uidValidity,
		HighestModSeq: box.modseq,
	}, nil
}

// standardFlags is the set of system flags a server reports on SELECT.
func standardFlags() []imapc.Flag {
	return []imapc.Flag{imapc.FlagSeen, imapc.FlagAnswered, imapc.FlagFlagged, imapc.FlagDeleted, imapc.FlagDraft}
}

// fetch returns messages matching uids with the requested fields. The store lock
// is held while reading; envelope/body parsing happens on the copied raw bytes.
func (s *fakeStore) fetch(name string, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	s.mu.Lock()
	box, ok := s.boxes[name]
	if !ok {
		s.mu.Unlock()

		return nil, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	var copies []fakeMessage
	maxUID := imapc.UID(0)
	if n := len(box.messages); n > 0 {
		maxUID = box.messages[n-1].uid
	}

	for _, msg := range box.messages {
		if !uidSetMatches(uids, msg.uid, maxUID) {
			continue
		}

		if opts != nil && opts.ChangedSince != 0 && msg.modseq <= opts.ChangedSince {
			continue
		}

		copies = append(copies, *msg)
	}
	s.mu.Unlock()

	out := make([]imapc.Message, 0, len(copies))

	for i := range copies {
		out = append(out, buildMessage(&copies[i], opts))
	}

	return out, nil
}

// uidSetMatches evaluates one message's membership in a UID set the way RFC
// 3501 §6.4.8 defines it on the wire: an empty set means every message, "*" is
// the mailbox's largest UID, and an inverted range (as "n:*" becomes when n is
// above the largest UID) is swapped, so "5:*" on a max-3 mailbox still includes
// UID 3. This is what keeps the fake honest about a semantic real servers
// implement and velo's own UIDSet.Contains does not model (plan-review note 3).
func uidSetMatches(set imapc.UIDSet, uid, maxUID imapc.UID) bool {
	if set.IsEmpty() {
		return true
	}

	for _, r := range set {
		lo, hi := r.Start, r.Stop

		if lo == 0 {
			lo = maxUID
		}

		if hi == 0 {
			hi = maxUID
		}

		if lo > hi {
			lo, hi = hi, lo
		}

		if uid >= lo && uid <= hi {
			return true
		}
	}

	return false
}

// buildMessage assembles one Message from a snapshot, honouring the fetch
// options. It runs outside the store lock.
func buildMessage(snap *fakeMessage, opts *imapc.FetchOptions) imapc.Message {
	msg := imapc.Message{UID: snap.uid}

	if opts != nil {
		if opts.Flags {
			msg.Flags = snap.flagList()
		}

		if opts.ModSeq {
			msg.ModSeq = snap.modseq
		}

		if opts.InternalDate {
			msg.InternalDate = snap.internalDate
		}

		if opts.Size {
			msg.Size = int64(len(snap.raw))
		}

		if opts.Envelope {
			msg.Envelope = parseEnvelope(snap.raw)
		}

		if opts.BodyStructure {
			msg.Body = parseBodyStructure(snap.raw)
		}

		if opts.Body {
			msg.BodyBytes = append([]byte(nil), snap.raw...)
		}

		if len(opts.Part) > 0 {
			msg.PartMIME = partEntity(snap.raw, opts.Part)
			msg.PartBytes = decodePartEntity(msg.PartMIME)
		}

		if len(opts.PrefixPart) > 0 && opts.PrefixBytes > 0 {
			msg.Prefix = bodyPrefix(snap.raw, opts.PrefixPart, opts.PrefixBytes)
		}

		if opts.Header {
			msg.HeaderBytes = headerBlock(snap.raw)
		}

		if opts.References {
			msg.References = parseReferences(snap.raw)
		}
	}

	return msg
}

// storeFlags applies a STORE operation to matching messages, bumping each
// changed message's MODSEQ. It returns the affected UIDs.
func (s *fakeStore) storeFlags(name string, uids imapc.UIDSet, op imapc.FlagOp, flags []imapc.Flag) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	box, ok := s.boxes[name]
	if !ok {
		return fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	for _, msg := range box.messages {
		if !uids.IsEmpty() && !uids.Contains(msg.uid) {
			continue
		}

		if op == imapc.FlagOpSet {
			msg.flags = make(map[imapc.Flag]struct{})
		}

		for _, f := range flags {
			key := canonFlag(string(f))
			if op == imapc.FlagOpDel {
				delete(msg.flags, key)
			} else {
				msg.flags[key] = struct{}{}
			}
		}

		msg.modseq = box.nextModSeq()
	}

	return nil
}

// move implements MOVE (or the UIDPLUS COPY+STORE+EXPUNGE fallback) over the
// shared model. Both paths touch only the named UIDs, leaving unrelated
// \Deleted mail alone (P1, plan §3).
func (s *fakeStore) move(src string, uids imapc.UIDSet, dest string, useMove bool) (imapc.MoveResult, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	srcBox, ok := s.boxes[src]
	if !ok {
		return imapc.MoveResult{}, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, src)
	}

	destBox, ok := s.boxes[dest]
	if !ok {
		return imapc.MoveResult{}, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, dest)
	}

	var (
		sourceUIDs imapc.UIDSet
		destUIDs   imapc.UIDSet
		remaining  []*fakeMessage
	)

	for _, msg := range srcBox.messages {
		if !uids.IsEmpty() && !uids.Contains(msg.uid) {
			remaining = append(remaining, msg)

			continue
		}

		copied := &fakeMessage{
			uid:          destBox.uidNext,
			flags:        make(map[imapc.Flag]struct{}),
			internalDate: msg.internalDate,
			raw:          append([]byte(nil), msg.raw...),
		}
		destBox.uidNext++
		copied.modseq = destBox.nextModSeq()

		for f := range msg.flags {
			copied.flags[f] = struct{}{}
		}

		if useMove {
			// MOVE removes the source message directly.
			destBox.messages = append(destBox.messages, copied)
		} else {
			// Fallback: copy, mark the source \Deleted, expunge only this UID.
			destBox.messages = append(destBox.messages, copied)
			msg.flags[canonFlag(string(imapc.FlagDeleted))] = struct{}{}
			msg.modseq = srcBox.nextModSeq()
			remaining = append(remaining, msg)
		}

		sourceUIDs.Add(msg.uid)
		destUIDs.Add(copied.uid)
	}

	srcBox.messages = remaining

	if !useMove {
		// UID EXPUNGE of exactly the moved UIDs; unrelated \Deleted mail stays.
		var kept []*fakeMessage

		for _, msg := range srcBox.messages {
			if _, deleted := msg.flags[canonFlag(string(imapc.FlagDeleted))]; deleted && uids.Contains(msg.uid) {
				continue
			}

			kept = append(kept, msg)
		}

		srcBox.messages = kept
	}

	result := imapc.MoveResult{
		UIDValidity: destBox.uidValidity,
		SourceUIDs:  sourceUIDs,
		DestUIDs:    destUIDs,
	}

	// A server that omits COPYUID still moves the messages; the result just
	// carries no destination mapping (the executor falls back to a Message-ID
	// search on undo, 021 plan §3).
	if s.omitCopyUID {
		result.DestUIDs = nil
	}

	return result, nil
}

// expunge permanently removes the \Deleted messages in uids (UID EXPUNGE
// exactness, P1).
func (s *fakeStore) expunge(name string, uids imapc.UIDSet) error {
	s.mu.Lock()
	defer s.mu.Unlock()

	box, ok := s.boxes[name]
	if !ok {
		return fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	var kept []*fakeMessage

	for _, msg := range box.messages {
		_, deleted := msg.flags[canonFlag(string(imapc.FlagDeleted))]
		if deleted && (uids.IsEmpty() || uids.Contains(msg.uid)) {
			continue
		}

		kept = append(kept, msg)
	}

	box.messages = kept

	return nil
}

// search returns the UIDs matching criteria in name.
func (s *fakeStore) search(name string, criteria *imapc.SearchCriteria) (imapc.UIDSet, error) {
	s.mu.Lock()
	defer s.mu.Unlock()

	box, ok := s.boxes[name]
	if !ok {
		return nil, fmt.Errorf("%w: %s", imapc.ErrFolderNotFound, name)
	}

	var out imapc.UIDSet

	for _, msg := range box.messages {
		if matchesCriteria(msg, criteria) {
			out.Add(msg.uid)
		}
	}

	return out, nil
}

// matchesCriteria evaluates the supported subset of search keys against a
// message.
func matchesCriteria(msg *fakeMessage, c *imapc.SearchCriteria) bool {
	if c == nil {
		return true
	}

	if !c.UIDs.IsEmpty() && !c.UIDs.Contains(msg.uid) {
		return false
	}

	for _, f := range c.Flags {
		if _, ok := msg.flags[canonFlag(string(f))]; !ok {
			return false
		}
	}

	for _, f := range c.NotFlags {
		if _, ok := msg.flags[canonFlag(string(f))]; ok {
			return false
		}
	}

	if !c.Since.IsZero() && msg.internalDate.Before(c.Since) {
		return false
	}

	if !c.Before.IsZero() && !msg.internalDate.Before(c.Before) {
		return false
	}

	for _, text := range c.Body {
		// BODY matches the body only: the header block is excluded.
		if !bytes.Contains(bytes.ToLower(messageBody(msg.raw)), []byte(strings.ToLower(text))) {
			return false
		}
	}

	// TEXT matches the header block and the body alike, as RFC 3501 defines it.
	// Without this the fake matched every message for a text pass, which would
	// hide exactly the bug 029's server pass exists to avoid (029 plan §3).
	for _, text := range c.Text {
		if !bytes.Contains(bytes.ToLower(msg.raw), []byte(strings.ToLower(text))) {
			return false
		}
	}

	// Header criteria (e.g. HEADER Message-ID <id>) match against the parsed
	// header block; the fake parses the raw message on demand. The undo-of-move
	// Message-ID fallback (021, SPEC §8.5) relies on this.
	if len(c.Header) > 0 {
		hdr, err := netmail.ReadMessage(bytes.NewReader(msg.raw))
		if err != nil {
			return false
		}

		for _, hf := range c.Header {
			value := hdr.Header.Get(hf.Key)
			if value == "" || !strings.Contains(strings.ToLower(value), strings.ToLower(hf.Value)) {
				return false
			}
		}
	}

	if c.Larger != 0 && int64(len(msg.raw)) <= c.Larger {
		return false
	}

	if c.Smaller != 0 && int64(len(msg.raw)) >= c.Smaller {
		return false
	}

	for i := range c.Not {
		if matchesCriteria(msg, &c.Not[i]) {
			return false
		}
	}

	for i := range c.Or {
		if !matchesCriteria(msg, &c.Or[i][0]) && !matchesCriteria(msg, &c.Or[i][1]) {
			return false
		}
	}

	return true
}

// messageBody returns a message's body bytes, the part after the first empty
// line, so BODY excludes the header block.
func messageBody(raw []byte) []byte {
	norm := bytes.ReplaceAll(raw, []byte("\r\n"), []byte("\n"))

	if idx := bytes.Index(norm, []byte("\n\n")); idx >= 0 {
		return norm[idx+2:]
	}

	return norm
}

// partEntity returns a MIME part's headers plus its raw body, mirroring what
// BODY[part] plus BODY[part.MIME] reconstruct (017, 036 B6). A [1] path on a
// non-multipart message is the whole message entity.
func partEntity(raw []byte, path []int) []byte {
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}

	body, _ := io.ReadAll(msg.Body)

	return walkEntity(body, msg.Header, path)
}

// bodyPrefix returns the first limit bytes of a part's still-encoded body,
// mirroring BODY.PEEK[part]<0.limit>.
func bodyPrefix(raw []byte, path []int, limit int64) []byte {
	msg, err := netmail.ReadMessage(bytes.NewReader(partEntity(raw, path)))
	if err != nil {
		return nil
	}

	body, _ := io.ReadAll(msg.Body)
	if int64(len(body)) > limit {
		body = body[:limit]
	}

	return body
}

// walkEntity descends a multipart tree to path, returning the target part's
// full entity (its headers and body), mirroring BODY[part.MIME].
func walkEntity(body []byte, h netmail.Header, path []int) []byte {
	if len(path) == 0 {
		return nil
	}

	mediaType, params, _ := mime.ParseMediaType(h.Get("Content-Type"))
	if !strings.HasPrefix(mediaType, "multipart/") || params["boundary"] == "" {
		if path[0] == 1 && len(path) == 1 {
			return entityBytes(h, body)
		}

		return nil
	}

	mr := multipart.NewReader(bytes.NewReader(body), params["boundary"])

	for i := 1; ; i++ {
		part, err := mr.NextRawPart()
		if err != nil {
			return nil
		}

		partBody, _ := io.ReadAll(part)

		if i != path[0] {
			continue
		}

		if len(path) == 1 {
			return entityBytes(netmail.Header(part.Header), partBody)
		}

		return walkEntity(partBody, netmail.Header(part.Header), path[1:])
	}
}

// entityBytes renders headers plus a blank line plus body.
func entityBytes(h netmail.Header, body []byte) []byte {
	var b strings.Builder
	for k, vals := range h {
		for _, v := range vals {
			b.WriteString(k + ": " + v + "\r\n")
		}
	}
	b.WriteString("\r\n")
	b.Write(body)

	return []byte(b.String())
}

// decodePartEntity decodes a MIME entity's body for PartBytes.
func decodePartEntity(entity []byte) []byte {
	msg, err := netmail.ReadMessage(bytes.NewReader(entity))
	if err != nil {
		return entity
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil
	}

	switch strings.ToLower(strings.TrimSpace(msg.Header.Get("Content-Transfer-Encoding"))) {
	case "base64":
		clean := make([]byte, 0, len(body))
		for _, b := range body {
			if b != '\r' && b != '\n' && b != ' ' && b != '\t' {
				clean = append(clean, b)
			}
		}

		out, derr := base64.StdEncoding.DecodeString(string(clean))
		if derr != nil {
			return body
		}

		return out
	case "quoted-printable":
		out, derr := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(body)))
		if derr != nil {
			return body
		}

		return out
	default:
		return body
	}
}

// headerBlock returns the raw header block of a message (through the blank
// line), mirroring BODY.PEEK[HEADER].
func headerBlock(raw []byte) []byte {
	if idx := bytes.Index(raw, []byte("\r\n\r\n")); idx >= 0 {
		return append([]byte(nil), raw[:idx+4]...)
	}

	if idx := bytes.Index(raw, []byte("\n\n")); idx >= 0 {
		return append([]byte(nil), raw[:idx+2]...)
	}

	return append([]byte(nil), raw...)
}

// parseEnvelope builds an imapc.Envelope from raw message bytes.
func parseEnvelope(raw []byte) *imapc.Envelope {
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}

	env := &imapc.Envelope{Subject: msg.Header.Get("Subject")}

	if t, err := msg.Header.Date(); err == nil {
		env.Date = t
	}

	env.MessageID = stripAngle(msg.Header.Get("Message-Id"))
	env.From = parseAddresses(msg.Header, "From")
	env.Sender = parseAddresses(msg.Header, "Sender")
	env.ReplyTo = parseAddresses(msg.Header, "Reply-To")
	env.To = parseAddresses(msg.Header, "To")
	env.Cc = parseAddresses(msg.Header, "Cc")
	env.Bcc = parseAddresses(msg.Header, "Bcc")

	if inReplyTo := msg.Header.Get("In-Reply-To"); inReplyTo != "" {
		for _, ref := range strings.Fields(inReplyTo) {
			env.InReplyTo = append(env.InReplyTo, stripAngle(ref))
		}
	}

	return env
}

// parseAddresses parses one address header into Velo addresses.
func parseAddresses(h netmail.Header, key string) []imapc.Address {
	list, err := h.AddressList(key)
	if err != nil {
		return nil
	}

	out := make([]imapc.Address, 0, len(list))
	for _, a := range list {
		mailbox, host := splitAddress(a.Address)
		out = append(out, imapc.Address{Name: a.Name, Mailbox: mailbox, Host: host})
	}

	return out
}

// splitAddress splits "user@host" into its parts.
func splitAddress(addr string) (mailbox, host string) {
	at := strings.LastIndex(addr, "@")
	if at < 0 {
		return addr, ""
	}

	return addr[:at], addr[at+1:]
}

// stripAngle removes surrounding angle brackets from a message identifier.
func stripAngle(s string) string {
	return strings.Trim(s, "<>")
}

// parseReferences reads a message's References header value(s) from its raw
// bytes, answering FETCH BODY.PEEK[HEADER.FIELDS (References)]. An absent header
// yields nil, never an error.
func parseReferences(raw []byte) []string {
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}

	values := msg.Header["References"]

	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}

	return out
}

// parseBodyStructure summarises a message's MIME tree for FETCH BODYSTRUCTURE.
// It fills the Content-ID, filename, disposition and inline flag from the raw
// headers so the worker can derive parts and has_attachment honestly.
func parseBodyStructure(raw []byte) *imapc.BodyStructure {
	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}

	mediaType, params, _ := mime.ParseMediaType(msg.Header.Get("Content-Type"))
	if mediaType == "" {
		mediaType = "text/plain"
	}

	root := imapc.BodyPart{
		MediaType:   mediaType,
		Params:      params,
		Size:        uint32(len(raw)),
		Encoding:    msg.Header.Get("Content-Transfer-Encoding"),
		ContentID:   strings.Trim(msg.Header.Get("Content-Id"), "<>"),
		Disposition: dispositionOf(msg.Header),
		Filename:    filenameOf(msg.Header, params),
	}

	bs := &imapc.BodyStructure{MediaType: mediaType, Parts: []imapc.BodyPart{root}}

	switch {
	case !strings.HasPrefix(mediaType, "multipart/"):
		bs.Parts[0].Path = []int{1}
	case params["boundary"] != "":
		bs.Parts = append(bs.Parts, childParts(msg.Body, params["boundary"], nil)...)
	}

	return bs
}

// childParts lists a multipart body's parts depth first, each with its IMAP path.
func childParts(body io.Reader, boundary string, parent []int) []imapc.BodyPart {
	var out []imapc.BodyPart

	mr := multipart.NewReader(body, boundary)

	for i := 1; ; i++ {
		part, err := mr.NextRawPart()
		if err != nil {
			return out
		}

		mediaType, params, _ := mime.ParseMediaType(part.Header.Get("Content-Type"))
		if mediaType == "" {
			mediaType = "text/plain"
		}

		data, _ := io.ReadAll(part)
		path := append(append([]int(nil), parent...), i)

		out = append(out, imapc.BodyPart{
			Path:        path,
			MediaType:   mediaType,
			Params:      params,
			Size:        uint32(len(data)),
			Encoding:    part.Header.Get("Content-Transfer-Encoding"),
			ContentID:   strings.Trim(part.Header.Get("Content-Id"), "<>"),
			Disposition: dispositionOf(netmail.Header(part.Header)),
			Filename:    filenameOf(netmail.Header(part.Header), params),
		})

		if strings.HasPrefix(mediaType, "multipart/") && params["boundary"] != "" {
			out = append(out, childParts(bytes.NewReader(data), params["boundary"], path)...)
		}
	}
}

// dispositionOf returns a header's Content-Disposition value (lowercased), if
// any.
func dispositionOf(h netmail.Header) string {
	disp, _, err := mime.ParseMediaType(h.Get("Content-Disposition"))
	if err != nil {
		return ""
	}

	return strings.ToLower(disp)
}

// filenameOf returns a part's filename from Content-Disposition or the
// Content-Type name parameter.
func filenameOf(h netmail.Header, params map[string]string) string {
	if _, dispParams, err := mime.ParseMediaType(h.Get("Content-Disposition")); err == nil {
		if name := dispParams["filename"]; name != "" {
			return name
		}
	}

	return params["name"]
}
