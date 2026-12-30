package worker

import (
	"context"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"io"
	"strings"
	"time"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
)

// This file is the optimistic-action executor (021, SPEC §8.4, §8.5, §18). It
// adapts the pure mailbox planner onto a live foreground session: it fills the
// plan's live-only inputs (capabilities, folder catalog, keyword permission and
// the authoritative Expunge set), applies the cache change optimistically, runs
// the IMAP operations in order, keeps the 30 s undo registry, and on any refusal
// reconciles the touched rows from the server *before* publishing action_failed
// (P1). It runs on the loop goroutine, so the undo registry never races a sync.

// undoWindow is how long a minted action id can be undone (SPEC §8.5).
const undoWindow = 30 * time.Second

// actionFailedMessage is the single opaque refusal text published to the SPA
// (P2: the mail server's own text is never forwarded).
const actionFailedMessage = "The mail server couldn't complete that change. Please try again."

// Action sentinels the API classifies to its closed error codes (021).
var (
	// ErrActionNotFound reports an undo for an unknown, expired or non-undoable
	// action id.
	ErrActionNotFound = errors.New("worker: action not found")
	// ErrInvalidAction reports a malformed action request.
	ErrInvalidAction = errors.New("worker: invalid action")
)

// undoEntry is one undoable action's inverse operations and the destination UIDs
// each forward move produced (so an inverse move can find the moved messages,
// SPEC §8.5).
type undoEntry struct {
	inverse     []mailbox.Op
	forwardDest map[int][]uint32
	expiresAt   time.Time
}

// executeAction plans req against the live session, applies the cache change,
// runs the ops and returns the minted action id (021). Undoable reports whether
// an undo entry was registered.
func (w *worker) executeAction(ctx context.Context, req *mailbox.Request, suppliedID string) JobResult {
	if req == nil {
		return JobResult{Err: ErrInvalidAction}
	}

	actionID := suppliedID
	if actionID == "" {
		actionID = w.mintActionID()
	}

	var result JobResult

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		return w.runAction(ctx, sess, actionID, req, &result)
	})
	if err != nil {
		// The operation failed after any cache reconciliation runAction did.
		// Publish after reconciling so the SPA refreshes server truth (P1); for
		// an async delete the HTTP response has already gone out, so this event
		// is the only failure signal (velo-e1m), so the log is the only place the
		// reason survives (velo-5dw).
		w.log.Warn("worker: action failed", "user_hash", w.hash, "action_id", actionID, "error", err)

		w.publish(events.Event{Name: events.NameActionFailed, Data: events.ActionFailed{
			ActionID: actionID,
			Message:  actionFailedMessage,
		}})

		if errors.Is(err, ErrInvalidAction) || errors.Is(err, mailbox.ErrCannotCreateArchive) ||
			errors.Is(err, mailbox.ErrNoDestination) {
			return JobResult{ActionID: actionID, Err: err}
		}

		return JobResult{ActionID: actionID, Err: ErrMailServer}
	}

	result.ActionID = actionID

	return result
}

// runAction is executeAction's foreground body. It fills the live planner
// inputs, plans, marks moves/expunges pending, applies the cache optimistically,
// executes the ops, and finalises or reconciles.
func (w *worker) runAction(
	ctx context.Context, sess imapc.Session, actionID string, req *mailbox.Request, result *JobResult,
) error {
	folders, byID, byName, err := w.plannerFolders(ctx)
	if err != nil {
		return err
	}

	req.Folders = folders
	req.Caps = capsOf(sess.Capabilities())

	// Keyword permission and the authoritative whole-folder set come from a live
	// SELECT, never the cache (plan §2).
	switch req.Action {
	case mailbox.ActionReportSpam, mailbox.ActionNotSpam:
		if err := w.fillKeywords(ctx, sess, req); err != nil {
			return err
		}
	case mailbox.ActionEmptyTrash, mailbox.ActionEmptyJunk:
		whole, ferr := w.wholeFolder(ctx, sess, req, folders)
		if ferr != nil {
			return ferr
		}

		req.WholeFolder = whole
	}

	plan, err := mailbox.Plan(*req)
	if err != nil {
		return err
	}

	// Optimistic cache change: mark moves/expunges pending (hidden from reads);
	// flag-only ops live in the flag columns and never set pending.
	pendingIDs := w.pendingRows(ctx, plan, req, byName)
	if err := w.cache.SetPending(ctx, pendingIDs, store.PendingMove); err != nil {
		return fmt.Errorf("worker: set pending: %w", err)
	}

	finalized := make(map[int64]bool)
	forwardDest := make(map[int][]uint32)

	stars := isStarOps(plan.Ops)
	if stars {
		if err := w.startStars(ctx, plan.Ops, byID); err != nil {
			return err
		}
	}

	if isReadOps(plan.Ops) {
		// Deferred so it follows the STOREs and any reconcile. The sync that
		// follows names no conversation: the cache already matches the server.
		defer w.publishFlagChange(context.WithoutCancel(ctx), plan.Ops, byID)
	}

	if err := w.execOps(ctx, sess, plan.Ops, byID, byName, finalized, forwardDest, false); err != nil {
		if stars {
			w.revertStars(ctx, plan.Ops, byID, finalized)
			defer w.publishFlagChange(context.WithoutCancel(ctx), plan.Ops, byID)
		}

		// Reconcile the rows we did not already finalise from the server, clear
		// every pending marker, then surface the failure (P1).
		w.reconcileAfterFailure(ctx, sess, req, finalized)
		_ = w.cache.ClearPending(ctx, pendingIDs)

		return err
	}

	if err := w.cache.ClearPending(ctx, pendingIDs); err != nil {
		return fmt.Errorf("worker: clear pending: %w", err)
	}

	if plan.Undoable && len(plan.Inverse) > 0 {
		w.undo[actionID] = &undoEntry{
			inverse:     plan.Inverse,
			forwardDest: forwardDest,
			expiresAt:   w.cfg.Clock.Now().Add(undoWindow),
		}
		result.Undoable = true
	}

	w.requestSync()

	return nil
}

// undoAction runs a registered action's inverse within its window (SPEC §8.5).
// The lookup consumes the entry: an id is single-use. An unknown, expired or
// non-undoable id is ErrActionNotFound.
func (w *worker) undoAction(ctx context.Context, actionID string) JobResult {
	entry, ok := w.undo[actionID]
	if !ok {
		return JobResult{Err: ErrActionNotFound}
	}

	delete(w.undo, actionID)

	if !w.cfg.Clock.Now().Before(entry.expiresAt) {
		return JobResult{Err: ErrActionNotFound}
	}

	var result JobResult

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		_, byID, byName, ferr := w.plannerFolders(ctx)
		if ferr != nil {
			return ferr
		}

		finalized := make(map[int64]bool)

		stars := isStarOps(entry.inverse)
		if stars {
			if werr := w.startStars(ctx, entry.inverse, byID); werr != nil {
				return werr
			}
		}

		uerr := w.execOps(ctx, sess, entry.inverse, byID, byName, finalized, entry.forwardDest, true)
		if uerr != nil && stars {
			w.revertStars(ctx, entry.inverse, byID, finalized)
			w.publishFlagChange(context.WithoutCancel(ctx), entry.inverse, byID)
		}

		if isReadOps(entry.inverse) {
			w.publishFlagChange(context.WithoutCancel(ctx), entry.inverse, byID)
		}

		return uerr
	})
	if err != nil {
		w.log.Warn("worker: undo failed", "user_hash", w.hash, "action_id", actionID, "error", err)

		w.publish(events.Event{Name: events.NameActionFailed, Data: events.ActionFailed{
			ActionID: actionID,
			Message:  actionFailedMessage,
		}})

		return JobResult{Err: ErrMailServer}
	}

	w.requestSync()

	return result
}

// isStarOps reports a star or unstar plan: nothing but \Flagged stores.
func isStarOps(ops []mailbox.Op) bool {
	return onlyStores(ops, imapc.FlagFlagged)
}

// isReadOps reports a mark-read or mark-unread plan: nothing but \Seen stores.
func isReadOps(ops []mailbox.Op) bool {
	return onlyStores(ops, imapc.FlagSeen)
}

func onlyStores(ops []mailbox.Op, flag imapc.Flag) bool {
	for _, op := range ops {
		if op.Kind != mailbox.OpStoreFlags || len(op.Flags) != 1 || op.Flags[0] != string(flag) {
			return false
		}
	}

	return len(ops) > 0
}

// startStars shows a star change in the cache and announces it ahead of the
// STORE. A partial write is taken back.
func (w *worker) startStars(ctx context.Context, ops []mailbox.Op, byID map[int64]store.CachedFolder) error {
	if err := w.writeStars(ctx, ops, byID, nil, false); err != nil {
		w.revertStars(ctx, ops, byID, nil)

		return err
	}

	w.publishFlagChange(ctx, ops, byID)

	return nil
}

// writeStars applies the ops to the cache ahead of the server, so Starred is
// right while the STORE is still in flight. revert flips each op; rows in skip
// are left alone.
func (w *worker) writeStars(
	ctx context.Context, ops []mailbox.Op, byID map[int64]store.CachedFolder, skip map[int64]bool, revert bool,
) error {
	for _, op := range ops {
		folder, ok := folderInMap(byID, op.Folder)
		if !ok {
			return ErrMailServer
		}

		rows, err := w.cache.RowIDsByUIDs(ctx, folder.ID, op.UIDs)
		if err != nil {
			return err
		}

		ids := make([]int64, 0, len(rows))
		for _, id := range rows {
			if !skip[id] {
				ids = append(ids, id)
			}
		}

		if err := w.cache.UpdateFlags(ctx, ids, (op.FlagOp == mailbox.FlagAdd) != revert, op.Flags); err != nil {
			return err
		}
	}

	return nil
}

// revertStars undoes writeStars for the stores the server never confirmed.
func (w *worker) revertStars(
	ctx context.Context, ops []mailbox.Op, byID map[int64]store.CachedFolder, confirmed map[int64]bool,
) {
	if err := w.writeStars(context.WithoutCancel(ctx), ops, byID, confirmed, true); err != nil {
		w.log.Warn("worker: revert star", "user_hash", w.hash, "error", err)
	}
}

// publishFlagChange announces the conversations and folders a flag change
// touched. The sync that follows cannot: the cache already matches the server.
func (w *worker) publishFlagChange(ctx context.Context, ops []mailbox.Op, byID map[int64]store.CachedFolder) {
	var folderIDs, ids []int64

	for _, op := range ops {
		folder, ok := folderInMap(byID, op.Folder)
		if !ok {
			continue
		}

		folderIDs = append(folderIDs, folder.ID)

		rows, err := w.cache.RowIDsByUIDs(ctx, folder.ID, op.UIDs)
		if err != nil {
			w.log.Warn("worker: publish flag change", "user_hash", w.hash, "error", err)

			continue
		}

		for _, id := range rows {
			ids = append(ids, id)
		}
	}

	w.publishTouched(ctx, folderIDs, ids)
}

// publishTouched publishes one changed hint for the folders and message rows.
func (w *worker) publishTouched(ctx context.Context, folderIDs, ids []int64) {
	tracker := newPassTracker()

	for _, id := range folderIDs {
		tracker.markFolder(id)
	}

	keys, err := w.cache.ThreadKeys(ctx, ids)
	if err != nil {
		w.log.Warn("worker: publish flag change", "user_hash", w.hash, "error", err)
	}

	for _, key := range keys {
		tracker.markThread(key)
	}

	w.publish(events.Event{Name: events.NameChanged, Data: tracker.changedEvent()})
}

// execOps runs the logical ops in order, applying each op's cache effect on
// success. undo selects the inverse-move UID source (CopyOf). It stops at the
// first error (the caller reconciles).
func (w *worker) execOps(
	ctx context.Context,
	sess imapc.Session,
	ops []mailbox.Op,
	byID map[int64]store.CachedFolder,
	byName map[string]store.CachedFolder,
	finalized map[int64]bool,
	forwardDest map[int][]uint32,
	undo bool,
) error {
	for i, op := range ops {
		switch op.Kind {
		case mailbox.OpCreateFolder:
			if err := w.ensureFolder(ctx, sess, op.Name, byName); err != nil {
				return err
			}
		case mailbox.OpStoreFlags:
			if err := w.execStoreFlags(ctx, sess, op, byID, finalized); err != nil {
				return err
			}
		case mailbox.OpMove:
			if err := w.execMove(ctx, sess, i, op, byID, byName, finalized, forwardDest, undo); err != nil {
				return err
			}
		case mailbox.OpExpunge:
			if err := w.execExpunge(ctx, sess, op, byID, finalized); err != nil {
				return err
			}
		}
	}

	return nil
}

// execStoreFlags STOREs flags and mirrors the change into the cache rows.
func (w *worker) execStoreFlags(
	ctx context.Context, sess imapc.Session, op mailbox.Op, byID map[int64]store.CachedFolder,
	finalized map[int64]bool,
) error {
	folder, ok := folderInMap(byID, op.Folder)
	if !ok {
		return ErrMailServer
	}

	if _, err := sess.Select(ctx, folder.Name, nil); err != nil {
		return err
	}

	if err := sess.Store(ctx, imapc.UIDs(toIMAPUIDs(op.UIDs)...), flagOpOf(op.FlagOp), toIMAPFlags(op.Flags)); err != nil {
		return err
	}

	rows, err := w.cache.RowIDsByUIDs(ctx, folder.ID, op.UIDs)
	if err != nil {
		return err
	}

	ids := make([]int64, 0, len(rows))
	for _, id := range rows {
		ids = append(ids, id)
	}

	if err := w.cache.UpdateFlags(ctx, ids, op.FlagOp == mailbox.FlagAdd, op.Flags); err != nil {
		return err
	}

	for _, id := range ids {
		finalized[id] = true
	}

	return nil
}

// execMove MOVEs the op's messages and repoints (or deletes) their cache rows.
func (w *worker) execMove(
	ctx context.Context,
	sess imapc.Session,
	opIndex int,
	op mailbox.Op,
	byID map[int64]store.CachedFolder,
	byName map[string]store.CachedFolder,
	finalized map[int64]bool,
	forwardDest map[int][]uint32,
	undo bool,
) error {
	src, ok := folderInMap(byID, op.Folder)
	if !ok {
		return ErrMailServer
	}

	dest, ok := byName[op.Dest]
	if !ok {
		return ErrMailServer
	}

	if _, err := sess.Select(ctx, src.Name, nil); err != nil {
		return err
	}

	// The UIDs actually moved: forward uses the source UIDs; an inverse move uses
	// the forward destination UIDs recorded in COPYUID (SPEC §8.5). Without
	// COPYUID, fall back to a Message-ID search in the destination.
	srcUIDs := messageUIDs(op.Messages)
	if undo && op.CopyOf >= 0 {
		if dest := forwardDest[op.CopyOf]; len(dest) > 0 {
			srcUIDs = dest
		} else {
			found, ferr := w.searchDestUIDs(ctx, sess, src.Name, op.Messages)
			if ferr != nil {
				return ferr
			}

			srcUIDs = found
		}
	}

	if len(srcUIDs) == 0 {
		return nil
	}

	mv, err := sess.Move(ctx, imapc.UIDs(toIMAPUIDs(srcUIDs)...), dest.Name)
	if err != nil {
		return err
	}

	destUIDs, _ := mv.DestUIDs.Nums()
	if len(destUIDs) > 0 && !undo {
		forwardDest[opIndex] = toUint32s(destUIDs)
	}

	// Translate cache rows for the moved source UIDs.
	rows, err := w.cache.RowIDsByUIDs(ctx, src.ID, srcUIDs)
	if err != nil {
		return err
	}

	ordered := make([]int64, 0, len(srcUIDs))
	rowIDs := make([]int64, 0, len(srcUIDs))
	for _, uid := range srcUIDs {
		if id, ok := rows[uid]; ok {
			ordered = append(ordered, id)
			rowIDs = append(rowIDs, id)
		}
	}

	moves := make([]store.ActionMove, 0, len(ordered))
	if len(destUIDs) == len(ordered) {
		for i, id := range ordered {
			moves = append(moves, store.ActionMove{ID: id, FolderID: dest.ID, UID: uint32(destUIDs[i])})
		}

		if err := w.cache.RelocateMessages(ctx, moves); err != nil {
			return err
		}
	} else {
		// No COPYUID mapping: drop the source rows; the next sync re-adds them in
		// the destination (the plan never invents destination UIDs).
		if err := w.cache.DeleteMessages(ctx, rowIDs); err != nil {
			return err
		}
	}

	for _, id := range rowIDs {
		finalized[id] = true
	}

	return nil
}

// execExpunge STOREs \Deleted then expunges exactly the op's UIDs and deletes the
// cache rows.
func (w *worker) execExpunge(
	ctx context.Context, sess imapc.Session, op mailbox.Op, byID map[int64]store.CachedFolder,
	finalized map[int64]bool,
) error {
	folder, ok := folderInMap(byID, op.Folder)
	if !ok {
		return ErrMailServer
	}

	if _, err := sess.Select(ctx, folder.Name, nil); err != nil {
		return err
	}

	uidSet := imapc.UIDs(toIMAPUIDs(op.UIDs)...)
	if err := sess.Store(ctx, uidSet, imapc.FlagOpAdd, []imapc.Flag{imapc.FlagDeleted}); err != nil {
		return err
	}

	if err := sess.Expunge(ctx, uidSet); err != nil {
		return err
	}

	rows, err := w.cache.RowIDsByUIDs(ctx, folder.ID, op.UIDs)
	if err != nil {
		return err
	}

	ids := make([]int64, 0, len(rows))
	for _, id := range rows {
		ids = append(ids, id)
	}

	if err := w.cache.DeleteMessages(ctx, ids); err != nil {
		return err
	}

	for _, id := range ids {
		finalized[id] = true
	}

	return nil
}

// reconcileAfterFailure re-reads every affected row that was not already
// finalised from the server: a row gone from its original folder is deleted, a
// present one has its flags restored from the server (P1). It runs best-effort;
// a reconciliation error leaves the pending clear to the caller.
func (w *worker) reconcileAfterFailure(
	ctx context.Context, sess imapc.Session, req *mailbox.Request, finalized map[int64]bool,
) {
	for _, m := range req.Selection.Messages {
		if m.ID == 0 || finalized[m.ID] {
			continue
		}

		if _, err := sess.Select(ctx, m.Folder, nil); err != nil {
			continue
		}

		flags, found, err := w.fetchFlags(ctx, sess, m.UID, m.MessageID)
		if err != nil {
			continue
		}

		if !found {
			_ = w.cache.DeleteMessages(ctx, []int64{m.ID})

			continue
		}

		_ = w.cache.SetRowFlags(ctx, m.ID, flags)
	}
}

// fetchFlags re-reads one message's flags from the selected folder, falling back
// to a Message-ID search when the UID is unknown.
func (w *worker) fetchFlags(
	ctx context.Context, sess imapc.Session, uid uint32, messageID string,
) ([]string, bool, error) {
	if uid != 0 {
		msgs, err := sess.Fetch(ctx, imapc.UIDs(imapc.UID(uid)), &imapc.FetchOptions{Flags: true})
		if err != nil {
			return nil, false, err
		}

		if len(msgs) > 0 {
			return flagsToStrings(msgs[0].Flags), true, nil
		}
	}

	if messageID == "" {
		return nil, false, nil
	}

	found, err := sess.Search(ctx, &imapc.SearchCriteria{Header: []imapc.HeaderField{
		{Key: "Message-ID", Value: messageID},
	}})
	if err != nil {
		return nil, false, err
	}

	uids, ok := found.Nums()
	if !ok || len(uids) == 0 {
		return nil, false, nil
	}

	msgs, err := sess.Fetch(ctx, imapc.UIDs(uids[0]), &imapc.FetchOptions{Flags: true})
	if err != nil {
		return nil, false, err
	}

	if len(msgs) == 0 {
		return nil, false, nil
	}

	return flagsToStrings(msgs[0].Flags), true, nil
}

// searchDestUIDs resolves inverse-move source UIDs by Message-ID when the
// forward move gave no COPYUID (SPEC §8.5).
func (w *worker) searchDestUIDs(
	ctx context.Context, sess imapc.Session, folder string, msgs []mailbox.MoveMessage,
) ([]uint32, error) {
	out := make([]uint32, 0, len(msgs))

	for _, m := range msgs {
		if m.MessageID == "" {
			continue
		}

		found, err := sess.Search(ctx, &imapc.SearchCriteria{Header: []imapc.HeaderField{
			{Key: "Message-ID", Value: m.MessageID},
		}})
		if err != nil {
			return nil, err
		}

		uids, ok := found.Nums()
		if !ok || len(uids) == 0 {
			continue
		}

		out = append(out, uint32(uids[0]))
	}

	return out, nil
}

// pendingRows resolves the cache row ids a plan relocates or removes, so the
// optimistic round-trip can hide them. Flag-only ops never contribute.
func (w *worker) pendingRows(
	ctx context.Context, plan mailbox.ActionPlan, req *mailbox.Request, byName map[string]store.CachedFolder,
) []int64 {
	seen := make(map[int64]struct{})

	add := func(folderName string, uids []uint32) {
		f, ok := byName[folderName]
		if !ok || len(uids) == 0 {
			return
		}

		rows, err := w.cache.RowIDsByUIDs(ctx, f.ID, uids)
		if err != nil {
			return
		}

		for _, id := range rows {
			seen[id] = struct{}{}
		}
	}

	for _, op := range plan.Ops {
		switch op.Kind {
		case mailbox.OpMove:
			add(op.Folder, messageUIDs(op.Messages))
		case mailbox.OpExpunge:
			add(op.Folder, op.UIDs)
		}
	}

	// An empty action's whole-folder set may be larger than the cache rows; every
	// cached row of the role folder is pending regardless.
	if req.Action == mailbox.ActionEmptyTrash || req.Action == mailbox.ActionEmptyJunk {
		role := store.RoleTrash
		if req.Action == mailbox.ActionEmptyJunk {
			role = store.RoleJunk
		}

		for _, f := range byName {
			if f.Role != nil && *f.Role == role {
				msgs, err := w.cache.Messages(ctx, f.ID)
				if err != nil {
					continue
				}

				for _, m := range msgs {
					seen[m.ID] = struct{}{}
				}
			}
		}
	}

	out := make([]int64, 0, len(seen))
	for id := range seen {
		out = append(out, id)
	}

	return out
}

// fillKeywords SELECTs each distinct source folder and records whether it allows
// keywords, so a spam/not-spam plan only stores $Junk/$NotJunk where the server
// accepts them (SPEC §8.4).
func (w *worker) fillKeywords(ctx context.Context, sess imapc.Session, req *mailbox.Request) error {
	checked := make(map[string]bool)

	for i := range req.Folders {
		name := req.Folders[i].Name
		if _, done := checked[name]; done {
			continue
		}

		checked[name] = true

		data, err := sess.Select(ctx, name, nil)
		if err != nil {
			continue
		}

		allowed := false

		for _, f := range data.PermanentFlags {
			if f == imapc.FlagWildcard {
				allowed = true
				break
			}
		}

		req.Folders[i].KeywordsAllowed = allowed
	}

	return nil
}

// wholeFolder derives the authoritative Expunge set for Empty Trash/Spam from a
// live UID SEARCH ALL, never the cache (plan §3).
func (w *worker) wholeFolder(
	ctx context.Context, sess imapc.Session, req *mailbox.Request, folders []mailbox.FolderInfo,
) ([]mailbox.Message, error) {
	role := store.RoleTrash
	if req.Action == mailbox.ActionEmptyJunk {
		role = store.RoleJunk
	}

	name := ""
	for _, f := range folders {
		if f.Role == role {
			name = f.Name
			break
		}
	}

	if name == "" {
		return nil, mailbox.ErrNoDestination
	}

	if _, err := sess.Select(ctx, name, nil); err != nil {
		return nil, err
	}

	found, err := sess.Search(ctx, &imapc.SearchCriteria{})
	if err != nil {
		return nil, err
	}

	uids, ok := found.Nums()
	if !ok {
		return nil, nil
	}

	out := make([]mailbox.Message, 0, len(uids))
	for _, uid := range uids {
		out = append(out, mailbox.Message{UID: uint32(uid), Folder: name, Role: role})
	}

	return out, nil
}

// ensureFolder creates a missing folder (Archive) and saves its cache row so a
// following move can address it.
func (w *worker) ensureFolder(
	ctx context.Context, sess imapc.Session, name string, byName map[string]store.CachedFolder,
) error {
	if _, ok := byName[name]; ok {
		return nil
	}

	var specialUse []imapc.Flag
	if err := sess.Create(ctx, name, specialUse); err != nil {
		return err
	}

	id, err := w.cache.SaveFolder(ctx, store.CachedFolder{Name: name, Delim: w.delimFor(name)})
	if err != nil {
		return err
	}

	byName[name] = store.CachedFolder{ID: id, Name: name}

	return nil
}

// plannerFolders reads the cache's folder catalog as planner inputs plus the
// lookup maps the executor needs.
func (w *worker) plannerFolders(
	ctx context.Context,
) ([]mailbox.FolderInfo, map[int64]store.CachedFolder, map[string]store.CachedFolder, error) {
	cached, err := w.cache.Folders(ctx)
	if err != nil {
		return nil, nil, nil, fmt.Errorf("worker: read folders: %w", err)
	}

	infos := make([]mailbox.FolderInfo, 0, len(cached))
	byID := make(map[int64]store.CachedFolder, len(cached))
	byName := make(map[string]store.CachedFolder, len(cached))

	for _, f := range cached {
		role := ""
		if f.Role != nil {
			role = *f.Role
		}

		infos = append(infos, mailbox.FolderInfo{Name: f.Name, Role: role})
		byID[f.ID] = f
		byName[f.Name] = f
	}

	return infos, byID, byName, nil
}

// mintActionID mints an opaque action id from the injected random source, with a
// per-worker fallback for tests that do not inject one (021, TESTING §4.5).
func (w *worker) mintActionID() string {
	buf := make([]byte, 16)

	if w.cfg.Rand != nil {
		if _, err := io.ReadFull(w.cfg.Rand, buf); err == nil {
			return hex.EncodeToString(buf)
		}
	}

	w.actionSeq++

	binary.BigEndian.PutUint64(buf[0:8], uint64(w.actionSeq))
	binary.BigEndian.PutUint64(buf[8:16], uint64(w.cfg.Clock.Now().UnixNano()))

	return hex.EncodeToString(buf)
}

// capsOf maps the live session capabilities onto the planner's slice.
func capsOf(c imapc.Capabilities) mailbox.Caps {
	return mailbox.Caps{
		Move:             c.Move,
		UIDPlus:          c.UIDPlus,
		Gmail:            hasRawCap(c.Raw, "X-GM-EXT-1"),
		CreateSpecialUse: hasRawCap(c.Raw, "SPECIAL-USE") || hasRawCap(c.Raw, "CREATE-SPECIAL-USE"),
	}
}

// hasRawCap reports whether the advertised token list carries token.
func hasRawCap(raw []string, token string) bool {
	for _, r := range raw {
		if strings.EqualFold(r, token) {
			return true
		}
	}

	return false
}

// folderByName looks a folder up in an id-keyed map by name.
func folderInMap(byID map[int64]store.CachedFolder, name string) (store.CachedFolder, bool) {
	for _, f := range byID {
		if f.Name == name {
			return f, true
		}
	}

	return store.CachedFolder{}, false
}

// messageUIDs extracts the source UIDs from a move op's messages.
func messageUIDs(msgs []mailbox.MoveMessage) []uint32 {
	out := make([]uint32, 0, len(msgs))
	for _, m := range msgs {
		if m.UID != 0 {
			out = append(out, m.UID)
		}
	}

	return out
}

// toIMAPUIDs converts a []uint32 to imapc.UIDs.
func toIMAPUIDs(uids []uint32) []imapc.UID {
	out := make([]imapc.UID, 0, len(uids))
	for _, u := range uids {
		out = append(out, imapc.UID(u))
	}

	return out
}

// toUint32s converts an imapc UID slice to []uint32.
func toUint32s(uids []imapc.UID) []uint32 {
	out := make([]uint32, 0, len(uids))
	for _, u := range uids {
		out = append(out, uint32(u))
	}

	return out
}

// toIMAPFlags converts planner flags to imapc flags.
func toIMAPFlags(flags []string) []imapc.Flag {
	out := make([]imapc.Flag, 0, len(flags))
	for _, f := range flags {
		out = append(out, imapc.Flag(f))
	}

	return out
}

// flagsToStrings converts imapc flags to planner strings.
func flagsToStrings(flags []imapc.Flag) []string {
	out := make([]string, 0, len(flags))
	for _, f := range flags {
		out = append(out, string(f))
	}

	return out
}

// flagOpOf maps a planner flag op to imapc's.
func flagOpOf(op mailbox.FlagOp) imapc.FlagOp {
	switch op {
	case mailbox.FlagAdd:
		return imapc.FlagOpAdd
	case mailbox.FlagDel:
		return imapc.FlagOpDel
	default:
		return imapc.FlagOpSet
	}
}
