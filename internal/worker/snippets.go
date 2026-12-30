package worker

import (
	"context"
	"errors"
	"slices"
	"strconv"
	"strings"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/render"
	"velo/internal/store"
)

// Snippets come from a short BODY.PEEK prefix of a message's first text part
// (SPEC §9.3, §9.4), or from a body that was fetched anyway. Nothing here marks
// a message read or stores a body. Everything runs on the loop goroutine.

const (
	snippetPrefixBytes = 2 << 10
	// snippetRetryBytes is read when the first prefix held no text, which is
	// usual for HTML mail that opens with a large style block.
	snippetRetryBytes = 32 << 10
	// snippetChunk bounds one step, so user jobs run between steps.
	snippetChunk      = 10
	snippetMaxPending = 200
)

// blankKey names a message found to have no text, so list loads do not fetch it
// again. It is kept in memory only.
type blankKey struct {
	folderID    int64
	uidValidity uint32
	uid         uint32
}

// queueSnippets puts ids ahead of those already waiting.
func (w *worker) queueSnippets(ids []int64) {
	if len(w.snippetPending) == 0 {
		w.snippetFailures = snippetFailureBudget
	}

	merged := make([]int64, 0, len(ids)+len(w.snippetPending))
	seen := make(map[int64]struct{}, cap(merged))

	for _, id := range slices.Concat(ids, w.snippetPending) {
		if _, ok := seen[id]; ok || id == 0 || len(merged) >= snippetMaxPending {
			continue
		}

		seen[id] = struct{}{}
		merged = append(merged, id)
	}

	w.snippetPending = merged
}

// takeSnippetChunk pops the next waiting messages that share a folder and still
// lack a snippet.
func (w *worker) takeSnippetChunk() (store.CachedFolder, []store.CachedMessage) {
	var (
		folder store.CachedFolder
		chunk  []store.CachedMessage
		rest   []int64
	)

	for _, id := range w.snippetPending {
		msg, err := w.cache.Message(w.ctx, id)
		if err != nil || msg.Snippet != "" {
			continue
		}

		if folder.ID == 0 {
			if folder, err = w.cache.Folder(w.ctx, msg.FolderID); err != nil {
				folder = store.CachedFolder{}

				continue
			}
		}

		if msg.FolderID != folder.ID || len(chunk) >= snippetChunk {
			rest = append(rest, id)

			continue
		}

		if _, blank := w.blankSnippets[blankKey{folder.ID, folder.UIDValidity, msg.UID}]; !blank {
			chunk = append(chunk, msg)
		}
	}

	w.snippetPending = rest

	return folder, chunk
}

// snippetFailureBudget bounds the reconnects spent halving around unreadable
// structures, per queued page. It is enough to isolate two bad messages in 50.
const snippetFailureBudget = 13

// runNextSnippets fills one folder's chunk of waiting snippets. It reports
// whether there was anything waiting. A failure drops the queue: the next list
// load asks again.
func (w *worker) runNextSnippets() bool {
	if len(w.snippetPending) == 0 {
		return false
	}

	folder, chunk := w.takeSnippetChunk()
	found := make(map[uint32]string, len(chunk))

	var remote []imapc.UID

	for _, msg := range chunk {
		if msg.BodyState == store.BodyStateFull || msg.BodyState == store.BodyStateText {
			if raw, ok, err := w.cache.RawMessage(w.ctx, msg.ID); err == nil && ok {
				if s := render.MessageText(raw, render.SnippetLength); s != "" {
					found[msg.UID] = s
				} else {
					w.markBlank(folder, msg.UID)
				}

				continue
			}
		}

		remote = append(remote, imapc.UID(msg.UID))
	}

	if len(remote) > 0 {
		if err := w.fetchRemoteSnippets(w.ctx, folder, remote, found, &w.snippetFailures); err != nil {
			w.log.Warn("worker: snippet fetch failed", "user_hash", w.hash, "error", err)
			w.snippetPending = nil
		}
	}

	w.saveSnippets(w.ctx, folder.ID, found)

	// Once for the whole queue, so the browser refetches its list once.
	if len(w.snippetPending) == 0 {
		w.publishSnippets()
	}

	return true
}

// fetchRemoteSnippets fetches the structures and text prefixes of uids on the
// foreground lane, adding what it reads to found. Each malformed response costs
// a reconnect, so failures bounds how many a chunk may spend.
func (w *worker) fetchRemoteSnippets(
	ctx context.Context, folder store.CachedFolder, uids []imapc.UID, found map[uint32]string, failures *int,
) error {
	err := w.withForeground(ctx, func(sess imapc.Session) error {
		sel, err := sess.Select(ctx, folder.Name, nil)
		if err != nil {
			return err
		}

		// Under a new UIDVALIDITY these UIDs name other messages.
		if sel.UIDValidity != 0 && folder.UIDValidity != 0 && sel.UIDValidity != folder.UIDValidity {
			return nil
		}

		msgs, err := sess.Fetch(ctx, imapc.UIDs(uids...), &imapc.FetchOptions{BodyStructure: true})
		if err != nil {
			return err
		}

		if err := w.fetchSnippets(ctx, sess, msgs, found, nil); err != nil {
			return err
		}

		for _, uid := range uids {
			if found[uint32(uid)] == "" {
				w.markBlank(folder, uint32(uid))
			}
		}

		return nil
	})

	switch {
	case errors.Is(err, imapc.ErrFolderNotFound), errors.Is(err, imapc.ErrServerRefused):
		return nil
	case errors.Is(err, imapc.ErrMalformedResponse):
		// One unparseable BODYSTRUCTURE spoils the whole response (velo-4og), so
		// halve until the message that causes it is alone.
		// With the budget spent, give up on this chunk; readable ones still
		// cost a single fetch each.
		if len(uids) == 1 || *failures <= 0 {
			for _, uid := range uids {
				w.markBlank(folder, uint32(uid))
			}

			return nil
		}

		*failures--

		half := len(uids) / 2
		if err := w.fetchRemoteSnippets(ctx, folder, uids[:half], found, failures); err != nil {
			return err
		}

		return w.fetchRemoteSnippets(ctx, folder, uids[half:], found, failures)
	default:
		return err
	}
}

func (w *worker) markBlank(folder store.CachedFolder, uid uint32) {
	if w.blankSnippets == nil {
		w.blankSnippets = make(map[blankKey]struct{})
	}

	w.blankSnippets[blankKey{folder.ID, folder.UIDValidity, uid}] = struct{}{}
}

// snippetWant is one message's remaining tries: its candidate parts and how much
// of the current one to read.
type snippetWant struct {
	parts []imapc.BodyPart
	limit int64
}

// snippetBatch is the messages one FETCH can serve.
type snippetBatch struct {
	part  string
	limit int64
}

// fetchSnippets reads text prefixes for msgs, which carry their body structures,
// from the selected folder of sess. Messages that share a part path and length
// share one FETCH.
//
// yield runs before each FETCH. It is nil on the foreground lane: a user job run
// from inside a held lane would wait for that lane for ever.
func (w *worker) fetchSnippets(
	ctx context.Context, sess imapc.Session, msgs []imapc.Message, found map[uint32]string, yield func(),
) error {
	wants := make(map[imapc.UID]*snippetWant, len(msgs))

	for _, msg := range msgs {
		if parts := snippetParts(msg.Body); len(parts) > 0 {
			wants[msg.UID] = &snippetWant{parts: parts, limit: snippetPrefixBytes}
		}
	}

	for len(wants) > 0 {
		batches := make(map[snippetBatch][]imapc.UID)

		var order []snippetBatch

		for _, msg := range msgs {
			want, ok := wants[msg.UID]
			if !ok {
				continue
			}

			b := snippetBatch{part: pathKey(want.parts[0].Path), limit: want.limit}
			if _, ok := batches[b]; !ok {
				order = append(order, b)
			}

			batches[b] = append(batches[b], msg.UID)
		}

		for _, b := range order {
			uids := batches[b]

			if yield != nil {
				yield()
			}

			got, err := sess.Fetch(ctx, imapc.UIDs(uids...), &imapc.FetchOptions{
				PrefixPart:  partPathSegments(wants[uids[0]].parts[0].Path),
				PrefixBytes: b.limit,
			})
			if err != nil {
				return err
			}

			prefixes := make(map[imapc.UID][]byte, len(got))
			for _, m := range got {
				prefixes[m.UID] = m.Prefix
			}

			for _, uid := range uids {
				w.readPrefix(uid, prefixes[uid], wants, found)
			}
		}
	}

	return nil
}

// readPrefix extracts one fetched prefix and settles what to try next, if
// anything.
func (w *worker) readPrefix(
	uid imapc.UID, data []byte, wants map[imapc.UID]*snippetWant, found map[uint32]string,
) {
	want := wants[uid]
	part := want.parts[0]
	truncated := int64(len(data)) >= want.limit

	text := render.PartText(data, render.TextPart{
		MediaType: part.MediaType,
		Charset:   param(part.Params, "charset"),
		Encoding:  part.Encoding,
		Flowed:    strings.EqualFold(param(part.Params, "format"), "flowed"),
		DelSp:     strings.EqualFold(param(part.Params, "delsp"), "yes"),
	}, truncated, render.SnippetLength)

	switch {
	case text != "":
		found[uint32(uid)] = text
		delete(wants, uid)
	case truncated && want.limit < snippetRetryBytes:
		want.limit = snippetRetryBytes
	case len(want.parts) > 1:
		want.parts, want.limit = want.parts[1:], snippetPrefixBytes
	default:
		delete(wants, uid)
	}
}

// snippetParts picks the first inline text part and, in case it says nothing,
// the first of the other text type.
func snippetParts(bs *imapc.BodyStructure) []imapc.BodyPart {
	if bs == nil {
		return nil
	}

	var out []imapc.BodyPart

	for _, p := range bs.Parts {
		text := strings.EqualFold(p.MediaType, "text/plain") || strings.EqualFold(p.MediaType, "text/html")
		if !text || strings.EqualFold(p.Disposition, "attachment") || p.Filename != "" {
			continue
		}

		if len(out) == 0 || !strings.EqualFold(out[0].MediaType, p.MediaType) {
			out = append(out, p)
		}

		if len(out) == 2 {
			break
		}
	}

	return out
}

func pathKey(path []int) string {
	segments := partPathSegments(path)
	out := make([]string, len(segments))

	for i, n := range segments {
		out[i] = strconv.Itoa(n)
	}

	return strings.Join(out, ".")
}

// param reads a MIME parameter whatever case the server spelled it in.
func param(params map[string]string, name string) string {
	for k, v := range params {
		if strings.EqualFold(k, name) {
			return v
		}
	}

	return ""
}

// firstSnippets fills the first Inbox window at first sign-in, on the sync
// connection with the folder still selected, and announces the inbox without
// waiting for the rest of the pass (SPEC §9.3).
func (w *worker) firstSnippets(
	ctx context.Context, sess imapc.Session, folder store.CachedFolder, msgs []imapc.Message,
) error {
	if len(msgs) == 0 {
		return nil
	}

	found := make(map[uint32]string, len(msgs))
	err := w.fetchSnippets(ctx, sess, msgs, found, w.yieldSync)

	if err == nil {
		for _, msg := range msgs {
			if msg.Body != nil && found[uint32(msg.UID)] == "" {
				w.markBlank(folder, uint32(msg.UID))
			}
		}
	}

	w.saveSnippets(ctx, folder.ID, found)
	w.changedSnippets().markFolder(folder.ID)
	w.publishSnippets()

	switch {
	case errors.Is(err, imapc.ErrServerRefused), errors.Is(err, imapc.ErrFolderNotFound):
		return nil
	case errors.Is(err, imapc.ErrMalformedResponse):
		return w.recoverSession(ctx, sess, folder)
	default:
		return err
	}
}

// fillSnippet takes a snippet from a whole message that was fetched anyway.
func (w *worker) fillSnippet(ctx context.Context, messageID int64, raw []byte) {
	msg, err := w.cache.Message(ctx, messageID)
	if err != nil || msg.Snippet != "" {
		return
	}

	if s := render.MessageText(raw, render.SnippetLength); s != "" {
		w.saveSnippets(ctx, msg.FolderID, map[uint32]string{msg.UID: s})
	}
}

// saveSnippets writes what was read and notes it for the next `changed` hint.
func (w *worker) saveSnippets(ctx context.Context, folderID int64, found map[uint32]string) {
	if len(found) == 0 {
		return
	}

	written, keys, err := w.cache.SetSnippets(ctx, folderID, found)
	if err != nil {
		w.log.Warn("worker: save snippets", "user_hash", w.hash, "error", err)

		return
	}

	if written == 0 {
		return
	}

	changes := w.changedSnippets()
	changes.markFolder(folderID)

	for _, key := range keys {
		changes.markThread(key)
	}
}

func (w *worker) changedSnippets() *passTracker {
	if w.snippetChanges == nil {
		w.snippetChanges = newPassTracker()
	}

	return w.snippetChanges
}

// publishSnippets announces the snippets saved since the last announcement.
func (w *worker) publishSnippets() {
	if w.snippetChanges == nil {
		return
	}

	w.publish(events.Event{Name: events.NameChanged, Data: w.snippetChanges.changedEvent()})
	w.snippetChanges = nil
}

// publishFetchedSnippets announces snippets taken from fetched bodies once no
// prefetch is waiting, so a page of prefetches makes the browser refetch once.
func (w *worker) publishFetchedSnippets() {
	if w.prefetch == nil || w.prefetch.len() == 0 {
		w.publishSnippets()
	}
}
