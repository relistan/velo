package worker

import (
	"context"
	"errors"
	"sort"
	"strconv"
	"strings"
	"time"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/store"
	"velo/internal/thread"
)

// Ingest window sizes (SPEC §9.3 steps 4–5, plan 2.5). The first Inbox window is
// small so the inbox appears within seconds at first sign-in; every other window
// (and every later backfill window) is the full 200.
const (
	inboxFirstWindow = 50
	defaultWindow    = 200
)

// syncRecoveryBudget bounds one background reconnect (dial, login and
// capability check). The dialer has no deadline of its own, so without this a
// dead server could pin the worker loop and keep queued user work waiting. The
// go-imap commands themselves are bounded by the library's socket timeouts.
const syncRecoveryBudget = 30 * time.Second

// syncPass runs one full §9.3 pass on the background lease: reconcile folders
// (step 1, plus the UIDVALIDITY drop of step 2), resync the already-known
// messages of each folder (step 3, 022), ingest new headers folder by folder in
// inbox-first order (step 4), then backfill the rest (step 5). Threads are
// assigned per message against the store-backed index and committed before the
// next message, so index freshness within a batch matches 010's in-memory Apply
// (plan 2.7).
//
// It drains no queued jobs itself; syncOnce passes a checkpoint (016 §2.7) so an
// on-open body fetch is not stuck behind a long backfill pass.
func (w *worker) syncPass(ctx context.Context, sess imapc.Session) error {
	return w.syncPassWith(ctx, sess, nil)
}

// syncPassWith is syncPass with a checkpoint hook run between fetch/backfill
// windows and between per-folder ingest steps. It is what lets the loop drain an
// on-open body fetch (which runs on the foreground lane) while the background
// sync is mid-pass, without the fetch waiting for the whole pass to finish
// (SPEC §6.5, 016 §2.7). A nil checkpoint is a no-op.
func (w *worker) syncPassWith(ctx context.Context, sess imapc.Session, checkpoint func()) (err error) {
	// Every sync command boundary yields through this hook, so pending user jobs
	// and prefetches preempt the background pass without a second connection
	// (velo-39k). The loop goroutine owns the worker, so the field needs no lock.
	w.syncCheckpoint = checkpoint
	defer func() { w.syncCheckpoint = nil }()

	// Snapshot the pre-pass folder counters so a pass that only moves totals (no
	// new headers) still emits a `changed` hint (020, plan §2).
	before, _ := w.cache.Folders(ctx)

	// Step 3's CONDSTORE baseline is each folder's HIGHESTMODSEQ from *before*
	// this pass overwrites it with the fresh STATUS value: CHANGEDSINCE against
	// the post-STATUS modseq would skip every change (022, plan §2).
	baseline := make(map[int64]uint64, len(before))
	for _, f := range before {
		baseline[f.ID] = f.HighestModSeq
	}

	tracker := newPassTracker()
	w.passChanges = tracker
	// Clear the tracker on every exit path, and on a failed pass publish the
	// changes it already committed so the retry — which sees no delta — cannot
	// swallow them (velo-6i3).
	defer func() {
		w.passChanges = nil

		if err == nil {
			return
		}

		// syncFolders can commit counter updates before failing; reconcile
		// against the pre-pass snapshot so those are announced too.
		flushCtx := context.WithoutCancel(ctx)

		if folders, ferr := w.cache.Folders(flushCtx); ferr == nil {
			tracker.markCounterChanges(before, folders)
		}

		w.publishTrackerChanges(flushCtx, tracker)
	}()

	if err := w.syncFolders(ctx, sess); err != nil {
		return err
	}

	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return err
	}

	tracker.markCounterChanges(before, folders)

	ordered := orderFolders(folders)
	idx := newStoreIndex(ctx, w.cache)
	now := w.cfg.Clock.Now()

	w.logSyncStart(len(ordered))

	ingested := 0
	condstore := sess.Capabilities().Condstore

	first := !w.synced
	if first {
		total := 0
		for _, f := range ordered {
			total += f.Total
		}

		w.syncTotal = total
		w.syncDone = 0
		w.publishSync("syncing", folderNameOf(ordered, 0), 0, total)
	}

	// Steps 3–4 per folder, inbox-first: resync the already-known messages
	// (flags/keywords and expunges), then ingest new headers. Both run on the
	// loop goroutine, so a resync write and a staged ingest never interleave (the
	// per-folder queue, 022 plan §2).
	for i, f := range ordered {
		if err := ctx.Err(); err != nil {
			return err
		}

		// A folder whose STATUS is what its last completed pass saw has nothing to
		// resync or ingest, so it costs this pass one STATUS and no SELECT (quiet.go).
		// Backfill below is its own step and never skipped.
		if !w.folderQuiet(f, now, condstore) {
			if err := w.resyncFolder(ctx, sess, f, baseline[f.ID]); err != nil {
				w.logSyncFolderFailed(f.Name, err)

				return err
			}

			if err := w.ingestNew(ctx, sess, f, idx, now, checkpoint); err != nil {
				w.logSyncFolderFailed(f.Name, err)

				return err
			}

			w.markFolderDone(f, now, condstore)
		}

		if cached, cerr := w.cache.CountFolderMessages(ctx, f.ID); cerr == nil {
			ingested += cached
			w.logSyncFolder(f, cached)

			if first {
				w.syncDone += cached
				next := f.Name
				if i+1 < len(ordered) {
					next = ordered[i+1].Name
				}

				w.publishSync("syncing", next, w.syncDone, w.syncTotal)
			}
		}
	}

	// Step 5: backfill, newest-first, until each folder is complete or cancelled.
	for _, f := range ordered {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := w.ingestBackfill(ctx, sess, f, idx, now, checkpoint); err != nil {
			w.logSyncFolderFailed(f.Name, err)

			return err
		}
	}

	w.synced = true

	w.logSyncDone(len(ordered), ingested)

	// Publish once on success, never per message (plan §2).
	if first {
		w.publishSync("done", "", w.syncTotal, w.syncTotal)
	}

	w.publishCounts(ctx)

	if tracker.changed() {
		w.publish(events.Event{Name: events.NameChanged, Data: tracker.changedEvent()})
	}

	return nil
}

// orderFolders sorts folders by the §9.3 first-sign-in priority: Inbox first,
// then other role folders, then the rest, each tier by name for determinism.
func orderFolders(folders []store.CachedFolder) []store.CachedFolder {
	out := append([]store.CachedFolder(nil), folders...)

	rank := func(f store.CachedFolder) int {
		switch {
		case roleIs(f.Role, store.RoleInbox):
			return 0
		case f.Role != nil:
			return 1
		default:
			return 2
		}
	}

	sort.SliceStable(out, func(i, j int) bool {
		ri, rj := rank(out[i]), rank(out[j])
		if ri != rj {
			return ri < rj
		}

		return out[i].Name < out[j].Name
	})

	return out
}

// folderNameOf returns the name of the folder at index i, or "" when empty.
func folderNameOf(folders []store.CachedFolder, i int) string {
	if i < 0 || i >= len(folders) {
		return ""
	}

	return folders[i].Name
}

// ingestNew fetches the headers above a folder's highest cached UID. On a
// folder's first encounter it fetches a single top window (50 for Inbox, 200
// otherwise) and leaves the rest to backfill; later passes fetch every window of
// genuinely new mail. checkpoint runs between fetch windows (016 §2.7).
func (w *worker) ingestNew(ctx context.Context, sess imapc.Session, folder store.CachedFolder, idx *storeIndex, now time.Time, checkpoint func()) error {
	sel, ok, err := w.selectFolder(ctx, sess, folder)
	if err != nil {
		return err
	}

	if !ok {
		return nil
	}

	hi, _, count, err := w.cache.MessageUIDBounds(ctx, folder.ID)
	if err != nil {
		return err
	}

	maxUID := uidTop(sel)

	first := count == 0

	window := w.window
	if first && roleIs(folder.Role, store.RoleInbox) {
		window = w.inboxWindow
	}

	fetchedLow := uint32(0)

	top := maxUID
	for top > hi {
		if first && fetchedLow != 0 {
			// Only one window on the first encounter; the rest is backfill.
			break
		}

		start := windowStart(top, hi, window)
		if start == 0 {
			break
		}

		msgs, err := w.fetchAndIngest(ctx, sess, folder, idx, start, top, now)
		if err != nil {
			return err
		}

		// Snippets for the first Inbox window come before anything else.
		if first && roleIs(folder.Role, store.RoleInbox) {
			if err := w.firstSnippets(ctx, sess, folder, msgs); err != nil {
				return err
			}
		}

		runCheckpoint(checkpoint)

		fetchedLow = start
		top = start - 1
	}

	if first {
		// Record the cursor at the top cached window's low bound (or 1 when the
		// whole mailbox fit), so backfill resumes immediately below it.
		cursor := uint32(1)
		if count == 0 && fetchedLow > 1 {
			cursor = fetchedLow
		}

		if err := w.cache.SetOldestSyncedUID(ctx, folder.ID, cursor); err != nil {
			return err
		}
	}

	return nil
}

// ingestBackfill consumes windows below a folder's backfill cursor until it is
// complete (oldest_synced_uid == 1) or ctx is cancelled. A pass loops the
// windows rather than advancing one per pass, so a first sign-in completes in a
// single pass rather than dribbling out across the poll (022's triggers).
// checkpoint runs between windows so an on-open body fetch is not queued behind
// a long backfill pass (016 §2.7).
func (w *worker) ingestBackfill(ctx context.Context, sess imapc.Session, folder store.CachedFolder, idx *storeIndex, now time.Time, checkpoint func()) error {
	// A complete folder needs no SELECT at all. The cursor is read fresh because
	// ingestNew may have set it earlier in this pass.
	if cursor, err := w.cache.OldestSyncedUID(ctx, folder.ID); err == nil && cursor == 1 {
		return nil
	}

	sel, ok, err := w.selectFolder(ctx, sess, folder)
	if err != nil {
		return err
	}

	if !ok {
		return nil
	}

	hi, _, count, err := w.cache.MessageUIDBounds(ctx, folder.ID)
	if err != nil {
		return err
	}

	resume := w.resumeBelow(ctx, folder, hi, count, uidTop(sel))
	if resume <= 1 {
		// Already complete (or nothing to fetch): no write, no fetch.
		return nil
	}

	for resume > 1 {
		if err := ctx.Err(); err != nil {
			return err
		}

		top := resume - 1
		start := windowStart(top, 0, w.backfillWindow())
		if start == 0 {
			start = 1
		}

		if _, err := w.fetchAndIngest(ctx, sess, folder, idx, start, top, now); err != nil {
			return err
		}

		resume = start

		if err := w.cache.SetOldestSyncedUID(ctx, folder.ID, resume); err != nil {
			return err
		}

		runCheckpoint(checkpoint)
	}

	if resume <= 1 {
		if err := w.cache.SetOldestSyncedUID(ctx, folder.ID, 1); err != nil {
			return err
		}
	}

	return nil
}

// resumeBelow returns the UID below which backfill continues. A folder already
// complete (cursor == 1) or empty has nothing to do. A cursor of 0 with cached
// messages resumes below the cached region; a fresh folder resumes from the top
// (maxUID+1, so the loop starts at maxUID).
func (w *worker) resumeBelow(ctx context.Context, folder store.CachedFolder, hi uint32, count int, maxUID uint32) uint32 {
	cursor := folder.OldestSyncedUID

	// Read the cursor fresh from the cache: syncFolders preserves it, but a
	// first encounter sets it during ingestNew earlier in this pass.
	if current, err := w.cache.OldestSyncedUID(ctx, folder.ID); err == nil {
		cursor = current
	}

	if cursor != 0 {
		return cursor
	}

	if count == 0 || hi == 0 {
		// Nothing cached yet (an empty mailbox or a write that produced no
		// rows): there is nothing below to backfill.
		return 1
	}

	return hi + 1
}

// backfillWindow is the backfill fetch window (the §9.3 200, overridable in
// tests).
func (w *worker) backfillWindow() int {
	if w.window > 0 {
		return w.window
	}

	return defaultWindow
}

// selectFolder SELECTs a folder for fetching and reconciles its UIDVALIDITY
// against the cache. A folder that vanished between LIST and SELECT (or a
// \Noselect folder) is tolerated and skipped; a transport error aborts the pass
// (plan §3). When a validity change slipped past the folder phase, the folder's
// messages are dropped here and re-ingested from scratch.
func (w *worker) selectFolder(ctx context.Context, sess imapc.Session, folder store.CachedFolder) (imapc.SelectData, bool, error) {
	if _, skip := w.unselectable[folder.Name]; skip {
		return imapc.SelectData{}, false, nil
	}

	w.yieldSync()

	sel, err := sess.Select(ctx, folder.Name, nil)
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) || errors.Is(err, imapc.ErrServerRefused) {
			if errors.Is(err, imapc.ErrFolderNotFound) {
				w.markUnselectable(folder.Name)
			}

			w.log.Warn("worker: folder select skipped", "user_hash", w.hash, "folder", folder.Name, "error", err)

			return imapc.SelectData{}, false, nil
		}

		return imapc.SelectData{}, false, err
	}

	// Safety net for a validity that changed after this pass's STATUS: compare
	// against the cache's current row (syncFolders already dropped and recorded
	// a change from the snapshot, so this does not drop twice).
	cached, err := w.cache.FolderUIDValidity(ctx, folder.ID)
	if err != nil {
		return imapc.SelectData{}, false, err
	}

	if cached != 0 && sel.UIDValidity != 0 && cached != sel.UIDValidity {
		if err := w.cache.DropFolderMessages(ctx, folder.ID); err != nil {
			return imapc.SelectData{}, false, err
		}

		if err := w.cache.SaveFolderUIDValidity(ctx, folder.ID, sel.UIDValidity); err != nil {
			return imapc.SelectData{}, false, err
		}
	}

	return sel, true, nil
}

// redialer is a session that can replace itself after a malformed server
// response tears the connection down (velo-4og). syncOnce's redialSession
// implements it; a test can supply one to prove the recovery path.
type redialer interface {
	redial(ctx context.Context) error
}

// fetchAndIngest fetches one inclusive UID window, sorts it newest-first and
// ingests each message. It checks ctx between windows at the caller.
//
// A BODYSTRUCTURE the server sends in a shape go-imap cannot parse (a NIL where
// the grammar requires a list) kills the connection inside the library. That
// must not fail the whole sync: the window falls back to a header-only fetch
// plus one BODYSTRUCTURE per message, and any structure that still cannot be
// parsed is logged once and ingested with a minimal (nil) structure (velo-4og).
func (w *worker) fetchAndIngest(ctx context.Context, sess imapc.Session, folder store.CachedFolder, idx *storeIndex, start, stop uint32, now time.Time) ([]imapc.Message, error) {
	w.yieldSync()

	msgs, err := sess.Fetch(ctx, imapc.RangeUIDs(imapc.UID(start), imapc.UID(stop)), headerFetchOptions())
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) {
			return nil, nil
		}

		if errors.Is(err, imapc.ErrMalformedResponse) {
			return w.fetchAndIngestResilient(ctx, sess, folder, idx, start, stop, now)
		}

		return nil, err
	}

	return msgs, w.ingestWindow(ctx, folder, idx, msgs, now)
}

// ingestWindow sorts a fetched window newest-first and ingests each message.
func (w *worker) ingestWindow(ctx context.Context, folder store.CachedFolder, idx *storeIndex, msgs []imapc.Message, now time.Time) error {
	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].UID > msgs[j].UID })

	for _, msg := range msgs {
		if err := ctx.Err(); err != nil {
			return err
		}

		if err := w.ingestOne(ctx, folder, idx, msg, now); err != nil {
			return err
		}
	}

	return nil
}

// fetchAndIngestResilient is the fallback for a window whose bulk
// BODYSTRUCTURE decode failed: redial, re-select, then fetch headers without a
// structure and each message's structure individually. A message whose
// structure still cannot be parsed is logged (UID, folder, error; never content)
// and ingested with a nil structure so the pass continues and the cursor moves
// past it. After the first per-message failure the rest of the window is
// ingested without structures: every unparseable decode tears the connection
// down, so retrying each message would turn a broken batch into a reconnect
// storm (velo-0vp review). Those skipped rows land with no parts and
// HasAttachment false even when healthy, and sync never backfills them; the
// body path refetches the structure when the message is opened, so only the
// list attachment flag (and anything derived from parts) is stale until then.
// The skip is per window: the next window probes structures again.
func (w *worker) fetchAndIngestResilient(ctx context.Context, sess imapc.Session, folder store.CachedFolder, idx *storeIndex, start, stop uint32, now time.Time) ([]imapc.Message, error) {
	if err := w.recoverSession(ctx, sess, folder); err != nil {
		return nil, err
	}

	opts := headerFetchOptions()
	opts.BodyStructure = false

	w.yieldSync()

	msgs, err := sess.Fetch(ctx, imapc.RangeUIDs(imapc.UID(start), imapc.UID(stop)), opts)
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) {
			return nil, nil
		}

		return nil, err
	}

	sort.SliceStable(msgs, func(i, j int) bool { return msgs[i].UID > msgs[j].UID })

	skipStructures := false

	for i, msg := range msgs {
		if err := ctx.Err(); err != nil {
			return nil, err
		}

		w.yieldSync()

		var body *imapc.BodyStructure

		if !skipStructures {
			var berr error

			body, berr = w.fetchOneStructure(ctx, sess, folder, msg.UID)
			if berr != nil {
				if !errors.Is(berr, imapc.ErrMalformedResponse) {
					if errors.Is(berr, imapc.ErrFolderNotFound) {
						return nil, nil
					}

					return nil, berr
				}

				w.log.Warn("worker: body structure unparseable", "user_hash", w.hash,
					"folder", folder.Name, "uid", uint32(msg.UID), "error", berr)

				// The malformed decode tore the connection down. Recover once,
				// then ingest the rest without structures so a batch of broken
				// messages cannot cause a reconnect per message.
				if rerr := w.recoverSession(ctx, sess, folder); rerr != nil {
					return nil, rerr
				}

				skipStructures = true
			}
		}

		msg.Body = body
		msgs[i].Body = body

		if err := w.ingestOne(ctx, folder, idx, msg, now); err != nil {
			return nil, err
		}
	}

	return msgs, nil
}

// fetchOneStructure fetches one message's BODYSTRUCTURE.
func (w *worker) fetchOneStructure(ctx context.Context, sess imapc.Session, folder store.CachedFolder, uid imapc.UID) (*imapc.BodyStructure, error) {
	w.yieldSync()

	msgs, err := sess.Fetch(ctx, imapc.UIDs(uid), &imapc.FetchOptions{BodyStructure: true})
	if err != nil {
		return nil, err
	}

	if len(msgs) != 1 {
		return nil, nil
	}

	return msgs[0].Body, nil
}

// recoverSession swaps a dead connection for a fresh one and re-selects folder.
// A session without redial support (a test fake) cannot recover, so the caller's
// malformed error is surfaced by redial itself returning nil only when the
// session can be replaced.
func (w *worker) recoverSession(ctx context.Context, sess imapc.Session, folder store.CachedFolder) error {
	r, ok := sess.(redialer)
	if !ok {
		return imapc.ErrMalformedResponse
	}

	// Yield before reconnecting so user work queued when the server tore the
	// connection down runs first (velo-0vp).
	w.yieldSync()

	redialCtx, cancelRedial := boundedContext(ctx, w.cfg.Clock, syncRecoveryBudget)
	err := budgetError(redialCtx, "reconnect", syncRecoveryBudget, r.redial(redialCtx))

	cancelRedial()

	if err != nil {
		return err
	}

	_, selected, err := w.selectFolder(ctx, sess, folder)
	if err != nil {
		return err
	}

	if !selected {
		return imapc.ErrFolderNotFound
	}

	return nil
}

// ingestOne threads one header against the index and commits it.
func (w *worker) ingestOne(ctx context.Context, folder store.CachedFolder, idx *storeIndex, msg imapc.Message, now time.Time) error {
	h := headerFromMessage(msg)

	a := thread.Assign(h, idx, now)
	if err := idx.Err(); err != nil {
		return err
	}

	current := cachedMessageFrom(folder, msg, h, a)
	parts, hasAttachment := partsFromBody(msg.Body)
	current.HasAttachment = hasAttachment

	if _, _, err := w.ingestAssignment(ctx, current, a, parts, now); err != nil {
		return err
	}

	// Record the affected folder and thread for the pass's one `changed` hint
	// (020, plan §2). The tracker exists only while a pass is running.
	if w.passChanges != nil {
		w.passChanges.markFolder(folder.ID)
		w.passChanges.markThread(a.Thread.Key)
	}

	return nil
}

// headerFetchOptions is the §9.3 step-4 header fetch: flags, keywords,
// internal date, size, envelope, body structure and the References header.
func headerFetchOptions() *imapc.FetchOptions {
	return &imapc.FetchOptions{
		Flags:         true,
		Envelope:      true,
		InternalDate:  true,
		Size:          true,
		BodyStructure: true,
		References:    true,
	}
}

// headerFromMessage builds the threading header from a fetched message.
func headerFromMessage(msg imapc.Message) thread.Header {
	h := thread.Header{}

	date := time.Time{}
	if msg.Envelope != nil {
		h.Subject = msg.Envelope.Subject
		h.MessageID = msg.Envelope.MessageID
		h.InReplyTo = append([]string(nil), msg.Envelope.InReplyTo...)
		date = msg.Envelope.Date
		h.From = firstAddr(msg.Envelope.From)

		for _, a := range msg.Envelope.To {
			if addr := a.Addr(); addr != "" {
				h.To = append(h.To, strings.ToLower(addr))
			}
		}

		for _, a := range msg.Envelope.Cc {
			if addr := a.Addr(); addr != "" {
				h.Cc = append(h.Cc, strings.ToLower(addr))
			}
		}
	}

	h.References = append([]string(nil), msg.References...)

	if date.IsZero() {
		date = msg.InternalDate
	}

	h.Date = date

	return h
}

// cachedMessageFrom builds the cache row for one header. ThreadID is set by the
// ingest primitive.
func cachedMessageFrom(folder store.CachedFolder, msg imapc.Message, h thread.Header, a thread.Assignment) store.CachedMessage {
	m := store.CachedMessage{
		FolderID:     folder.ID,
		UID:          uint32(msg.UID),
		ModSeq:       msg.ModSeq,
		MessageID:    thread.MessageID(h),
		InReplyTo:    strings.Join(h.InReplyTo, " "),
		Refs:         strings.Join(a.Refs, " "),
		InternalDate: msg.InternalDate,
		Date:         h.Date,
		Subject:      subjectOf(msg),
		Size:         msg.Size,
		BodyState:    "none",
	}

	if msg.Envelope != nil {
		if len(msg.Envelope.From) > 0 {
			m.FromName = msg.Envelope.From[0].Name
			m.FromAddr = strings.ToLower(msg.Envelope.From[0].Addr())
		}

		if len(msg.Envelope.ReplyTo) > 0 {
			m.ReplyTo = strings.ToLower(msg.Envelope.ReplyTo[0].Addr())
		}

		for _, a := range msg.Envelope.To {
			if addr := a.Addr(); addr != "" {
				m.To = append(m.To, store.Address{Name: a.Name, Addr: strings.ToLower(addr)})
			}
		}

		for _, a := range msg.Envelope.Cc {
			if addr := a.Addr(); addr != "" {
				m.Cc = append(m.Cc, store.Address{Name: a.Name, Addr: strings.ToLower(addr)})
			}
		}
	}

	m.Flags, m.Keywords = splitFlags(msg.Flags)

	return m
}

// subjectOf returns the envelope subject (empty when there is none).
func subjectOf(msg imapc.Message) string {
	if msg.Envelope == nil {
		return ""
	}

	return msg.Envelope.Subject
}

// firstAddr returns the first non-empty address, lowercased.
func firstAddr(addrs []imapc.Address) string {
	for _, a := range addrs {
		if addr := a.Addr(); addr != "" {
			return strings.ToLower(addr)
		}
	}

	return ""
}

// splitFlags separates system flags (backslash-prefixed) from keywords, both
// with a canonical spelling so the cache is stable across servers.
func splitFlags(flags []imapc.Flag) (system, keywords []string) {
	for _, f := range flags {
		s := string(f)
		if strings.HasPrefix(s, "\\") {
			system = append(system, canonicalSystemFlag(s))
		} else {
			keywords = append(keywords, s)
		}
	}

	return system, keywords
}

// canonicalSystemFlag spells a system flag the way RFC 9051 names it, so a
// server (or the fake) that lowercases it does not leak into the cache.
func canonicalSystemFlag(flag string) string {
	switch strings.ToLower(flag) {
	case "\\seen":
		return string(imapc.FlagSeen)
	case "\\answered":
		return string(imapc.FlagAnswered)
	case "\\flagged":
		return string(imapc.FlagFlagged)
	case "\\deleted":
		return string(imapc.FlagDeleted)
	case "\\draft":
		return string(imapc.FlagDraft)
	default:
		return flag
	}
}

// partsFromBody derives a message's part listing and has_attachment from its
// body structure (SPEC §9.2). The listing is the attachment set the reader can
// offer: a part with a filename or an attachment/inline disposition, excluding
// the body sections and multipart containers. Inline parts keep their
// Content-ID so cid: references can still be resolved.
func partsFromBody(bs *imapc.BodyStructure) ([]store.Part, bool) {
	if bs == nil {
		return nil, false
	}

	var (
		parts     []store.Part
		hasAttach bool
	)

	for _, p := range bs.Parts {
		if strings.HasPrefix(p.MediaType, "multipart/") {
			continue
		}

		partID := partPath(p.Path)

		disposition := strings.ToLower(strings.TrimSpace(p.Disposition))
		filename := strings.TrimSpace(p.Filename)
		attachment := disposition == "attachment" || filename != ""
		bodyText := !attachment && (p.MediaType == "text/plain" || p.MediaType == "text/html")
		inline := !bodyText && (disposition == "inline" || (p.ContentID != "" && !attachment))

		if !attachment && !inline {
			continue
		}

		if attachment && !inline {
			hasAttach = true
		}

		parts = append(parts, store.Part{
			Part:        partID,
			Filename:    filename,
			ContentType: p.MediaType,
			Size:        int64(p.Size),
			ContentID:   p.ContentID,
			Inline:      inline,
		})
	}

	return parts, hasAttach
}

// partPath renders an IMAP part path ("1", "1.2") or "1" for the root of a
// single-part message.
func partPath(path []int) string {
	if len(path) == 0 {
		return "1"
	}

	parts := make([]string, len(path))
	for i, n := range path {
		parts[i] = strconv.Itoa(n)
	}

	return strings.Join(parts, ".")
}

// uidTop returns the highest existing UID from SELECT data (UIDNext-1, or 0 for
// an empty mailbox).
func uidTop(sel imapc.SelectData) uint32 {
	if sel.UIDNext <= 1 {
		return 0
	}

	return uint32(sel.UIDNext) - 1
}

// windowStart returns the first UID of a downward window ending at top. floor is
// the exclusive lower bound (0 means down to 1). It returns 0 when the window is
// empty.
func windowStart(top, floor uint32, size int) uint32 {
	if top <= floor || size <= 0 {
		return 0
	}

	// Compute against signed arithmetic so a window wider than the mailbox does
	// not underflow.
	low := int64(top) - int64(size) + 1
	if low < int64(floor)+1 {
		low = int64(floor) + 1
	}

	if low < 1 {
		low = 1
	}

	if low > int64(top) {
		return 0
	}

	return uint32(low)
}

// runCheckpoint runs the sync-pass checkpoint, if one is set.
func runCheckpoint(checkpoint func()) {
	if checkpoint != nil {
		checkpoint()
	}
}

// markUnselectable records a folder the server will not open, so the rest of
// this pass skips it instead of asking again.
func (w *worker) markUnselectable(name string) {
	if w.unselectable == nil {
		w.unselectable = make(map[string]struct{})
	}

	w.unselectable[name] = struct{}{}
}
