package worker

import (
	"context"
	"errors"
	"fmt"
	"time"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
)

// Folder-mutation sentinels (013). The API classifies these to the endpoint's
// closed error codes; the underlying imapc/imap error is never forwarded (P2).
var (
	// ErrFolderNotEmpty reports a delete refused because the folder holds
	// messages and force was not requested.
	ErrFolderNotEmpty = errors.New("worker: folder not empty")
	// ErrFolderHasChildren reports a delete refused because the folder has
	// subfolders (§8.2: Velo never attempts a server-side subtree delete).
	ErrFolderHasChildren = errors.New("worker: folder has children")
	// ErrFolderExists reports a create/rename refused because the name is taken.
	ErrFolderExists = errors.New("worker: folder exists")
	// ErrFolderNotFound reports a rename/delete of a missing folder.
	ErrFolderNotFound = errors.New("worker: folder not found")
	// ErrMailServer reports any other mail-server refusal or transport failure.
	ErrMailServer = errors.New("worker: mail server error")
	// ErrNoWorker reports a folder mutation submitted with no worker to run it.
	ErrNoWorker = errors.New("worker: no worker for user")
	// ErrMessageNotFound reports an on-open body fetch for a message id that is
	// not in this user's cache (016).
	ErrMessageNotFound = errors.New("worker: message not found")
	// ErrMessageGone reports an on-open fetch whose message vanished from the
	// server between the cache lookup and the fetch (016).
	ErrMessageGone = errors.New("worker: message is no longer on the server")
	// ErrBodyTooLarge reports a raw message above the 2 MiB store cap (016,
	// SPEC §9.4) that also has no text part to reduce to.
	ErrBodyTooLarge = errors.New("worker: message is too large to cache")
	// ErrAttachmentTooLarge reports a part or whole-message fetch above the
	// configured attachment cap (017).
	ErrAttachmentTooLarge = errors.New("worker: attachment is too large")
)

// JobKind is the kind of folder mutation a job carries (013, plan §2.4).
type JobKind int

// The folder-mutation kinds.
const (
	// JobCreate makes a folder with Name.
	JobCreate JobKind = iota
	// JobRename renames folder ID to Name.
	JobRename
	// JobDelete removes folder ID; Force lets it hold messages.
	JobDelete
	// JobFetchBody fetches MessageID's raw message on the foreground lane and
	// stores it deflated (016, SPEC §9.4).
	JobFetchBody
	// JobFetchPart fetches one MIME part's bytes (or the whole message when Part
	// is empty) and returns them on the reply (017).
	JobFetchPart
	// JobMarkRead adds \Seen to the conversation's unread message rows (018).
	JobMarkRead
	// JobAction plans and executes a mailbox action on the foreground lane,
	// writes the cache optimistically and mints an action id (021, SPEC §8.4).
	JobAction
	// JobUndo runs a previously applied action's inverse within its 30 s window
	// (021, SPEC §8.5).
	JobUndo
	// JobDraftSave appends a compose state to Drafts and replaces the copy it
	// supersedes (024, SPEC §12.1).
	JobDraftSave
	// JobDraftDiscard deletes a save's own draft copy (024).
	JobDraftDiscard
	// JobDraftRead parses one of the user's drafts back into compose state
	// (024, SPEC §12.1).
	JobDraftRead
	// JobSend saves the final draft, builds the two messages and arms the outbox
	// with an Undo Send deadline (025, SPEC §12.3).
	JobSend
	// JobSendUndo cancels an armed send before its deadline (025).
	JobSendUndo
	// JobSearch runs a search's server pass (029, SPEC §11.2). Like a part fetch
	// it runs on the caller's goroutine, not the loop.
	JobSearch
	// JobSearchIngest caches the headers of a search pass's unseen hits.
	JobSearchIngest
	// JobPrefetch queues a bounded, cancelling set of message bodies to fetch for
	// the visible list page (up to its first 25 uncached messages) ahead of
	// background sync (velo-c25, velo-qin, velo-39k). It never marks anything
	// read.
	JobPrefetch
	// JobSnippets queues the messages of a list page or conversation that lack a
	// snippet (SPEC §9.4).
	JobSnippets
)

// Job is one state-changing folder command routed to a user's worker (013, plan
// §2.4). The worker runs it on the foreground lease, outside a sync pass, applies
// the cache change in place and replies on result. The result channel is
// buffered so the worker never blocks if the caller has gone away.
type Job struct {
	Kind JobKind
	// ID is the folder row id (rename/delete).
	ID int64
	// Name is the new folder name (create) or its new full name (rename/move).
	Name string
	// Parent is the resolved parent row id for a rename-move (nil means top
	// level). Setting it on the moved cache row is what makes a move's
	// parentId correct in the immediate PATCH reply, not only after a sync.
	Parent *int64
	// Force lets a delete proceed with messages present.
	Force bool
	// MessageID is the cache row id an on-open body fetch targets (016).
	MessageID int64
	// Part is the IMAP part path JobFetchPart targets ("1.2"); empty means the
	// whole raw message (017).
	Part string
	// MessageIDs is the conversation's unread cache row ids JobMarkRead targets
	// (018), or the rows JobPrefetch and JobSnippets want.
	MessageIDs []int64
	// Action is the partly-filled planner request JobAction executes: the API
	// resolves the selection, the worker fills Folders, Caps and WholeFolder from
	// its live session (021, plan §2).
	Action *mailbox.Request
	// ActionID is an optional id the API minted before dispatching an async
	// action, so the response and the worker's undo registry use the same id
	// (velo-e1m). Empty lets the worker mint one synchronously.
	ActionID string
	// UndoID is the action id JobUndo inverts (021).
	UndoID string
	// Draft carries a draft save (JobDraftSave) or the identity a discard
	// targets (JobDraftDiscard) (024).
	Draft *DraftSave
	// DraftClaim is the copy a discard deletes (JobDraftDiscard) (024).
	DraftClaim DraftIdentity
	// SendDelay is the Undo Send window a JobSend arms (025, SPEC §12.3).
	SendDelay time.Duration
	// SendID is the id JobSendUndo cancels (025).
	SendID string
	// SearchQuery is the query text as typed JobSearch re-parses and runs
	// (029, SPEC §11.2).
	SearchQuery string
	// UIDs are the hits JobSearchIngest caches, in folder ID.
	UIDs []uint32

	result chan JobResult
}

// JobResult is a completed job's reply: the affected folder (create/rename) and
// the classified error, if any.
type JobResult struct {
	Folder store.CachedFolder
	// Bytes is the part or whole-message payload JobFetchPart returned (017).
	Bytes []byte
	// ActionID is the id JobAction minted (021). Undoable reports whether the
	// action registered an undo entry; the SPA offers Undo only then.
	ActionID string
	Undoable bool
	// Draft is a draft save, discard or parse-back reply (024).
	Draft *DraftResult
	// Send is a JobSend/JobSendUndo reply (025); DraftIdentity on an undo is the
	// draft to reopen.
	Send          *SendResult
	DraftIdentity *DraftIdentity
	// RowIDs are the cache rows JobSearchIngest's hits have.
	RowIDs []int64
	Err    error
}

// newJob builds a job with its reply channel.
func newJob(kind JobKind) *Job {
	return &Job{Kind: kind, result: make(chan JobResult, 1)}
}

// NewJob builds a folder-mutation job for the manager's Submit (013). The reply
// channel is created here and is internal, so the api package builds jobs only
// through this constructor.
func NewJob(kind JobKind) *Job { return newJob(kind) }

// NewFetchBodyJob builds an on-open body-fetch job for messageID (016).
func NewFetchBodyJob(messageID int64) *Job {
	j := newJob(JobFetchBody)
	j.MessageID = messageID

	return j
}

// NewFetchPartJob builds a part-bytes job for messageID. An empty part means
// the whole raw message (017).
func NewFetchPartJob(messageID int64, part string) *Job {
	j := newJob(JobFetchPart)
	j.MessageID = messageID
	j.Part = part

	return j
}

// NewMarkReadJob builds a mark-read-on-open job for the conversation's unread
// message row ids (018, plan §2.3).
func NewMarkReadJob(ids []int64) *Job {
	j := newJob(JobMarkRead)
	j.MessageIDs = append([]int64(nil), ids...)

	return j
}

// NewActionJob builds an optimistic action job around a partly-filled planner
// request (021). The worker fills the remaining planner fields itself.
func NewActionJob(req *mailbox.Request) *Job {
	j := newJob(JobAction)
	j.Action = req

	return j
}

// NewActionJobWithID builds an optimistic action job whose id was minted by the
// API before an asynchronous response was sent (velo-e1m). The worker registers
// any undo entry under that same id.
func NewActionJobWithID(req *mailbox.Request, actionID string) *Job {
	j := NewActionJob(req)
	j.ActionID = actionID

	return j
}

// NewUndoJob builds an undo job for a previously minted action id (021).
func NewUndoJob(actionID string) *Job {
	j := newJob(JobUndo)
	j.UndoID = actionID

	return j
}

// NewDraftSaveJob builds a drafts-save job (024).
func NewDraftSaveJob(d *DraftSave) *Job {
	j := newJob(JobDraftSave)
	j.Draft = d

	return j
}

// NewDraftDiscardJob builds a drafts-discard job for one copy (024).
func NewDraftDiscardJob(claim DraftIdentity) *Job {
	j := newJob(JobDraftDiscard)
	j.DraftClaim = claim

	return j
}

// NewDraftReadJob builds a parse-back job for one draft cache row id (024) and,
// when the row has one, its Message-ID.
func NewDraftReadJob(rowID int64, draftMessageID string) *Job {
	j := newJob(JobDraftRead)
	j.MessageID = rowID
	j.DraftClaim.MessageID = draftMessageID

	return j
}

// NewSendJob builds a send job: a full save first, then arm the outbox with the
// user's Undo Send delay (025, SPEC §12.3).
func NewSendJob(d *DraftSave, delay time.Duration) *Job {
	j := newJob(JobSend)
	j.Draft = d
	j.SendDelay = delay

	return j
}

// NewSendUndoJob builds an undo-send job for one send id (025).
func NewSendUndoJob(sendID string) *Job {
	j := newJob(JobSendUndo)
	j.SendID = sendID

	return j
}

// NewSearchJob builds a search server-pass job for the query text as typed
// (029, SPEC §11.2). The worker re-parses it, so one package owns parsing.
func NewSearchJob(query string) *Job {
	j := newJob(JobSearch)
	j.SearchQuery = query

	return j
}

// NewPrefetchJob builds a prefetch request for the given message row ids
// (velo-c25, velo-qin, velo-39k). The worker replaces its pending prefetch set
// with the uncached ids, so a later page or folder cancels the previous view's
// outstanding work.
func NewPrefetchJob(ids []int64) *Job {
	j := newJob(JobPrefetch)
	j.MessageIDs = append([]int64(nil), ids...)

	return j
}

// NewSnippetJob builds a request for the snippets of the given message row ids.
func NewSnippetJob(ids []int64) *Job {
	j := newJob(JobSnippets)
	j.MessageIDs = append([]int64(nil), ids...)

	return j
}

// queueContext is the context a job's wait to be queued runs under. What the
// user wrote must not be lost because they closed the tab while it waited
// (intent: nothing they wrote is lost).
func queueContext(ctx context.Context, kind JobKind) context.Context {
	if kind == JobSend || kind == JobDraftSave {
		return context.WithoutCancel(ctx)
	}

	return ctx
}

// enqueue hands j to the loop and pokes its wake channel. ctx bounds only the
// wait for room in a full queue. An accepted job is always answered, run or
// failed, before the worker stops. An error means j was not queued and will
// never run: errWorkerStopped, or ctx's error (013, plan §3).
func (w *worker) enqueue(ctx context.Context, j *Job) error {
	w.sealMu.RLock()
	defer w.sealMu.RUnlock()

	// Checked first: a stopping worker's queue may still have room.
	select {
	case <-w.sealed:
		return errWorkerStopped
	default:
	}

	ctx = queueContext(ctx, j.Kind)

	// Room is taken even if ctx has already ended, so a caller that went away
	// loses its job only when the queue is full.
	select {
	case w.jobs <- j:
	default:
		select {
		case w.jobs <- j:
		case <-w.sealed:
			return errWorkerStopped
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	w.signal(w.jobNotify)

	return nil
}

// seal stops the queue taking jobs. Once it returns, w.jobs holds every job
// enqueue accepted and nothing more arrives. Only the loop calls it.
func (w *worker) seal() {
	select {
	case <-w.sealed:
		return
	default:
	}

	// Closed before the lock, to release senders waiting for room.
	close(w.sealed)

	w.sealMu.Lock()
	defer w.sealMu.Unlock()
}

// sealIdle seals the queue for an idle stop, refusing when a job is queued or
// being queued. Such a job runs as normal: run at shutdown instead, a send
// would leave with no Undo window.
func (w *worker) sealIdle() bool {
	if !w.sealMu.TryLock() {
		return false
	}
	defer w.sealMu.Unlock()

	if len(w.jobs) > 0 {
		return false
	}

	close(w.sealed)

	return true
}

// awaitDone waits for a worker that refused a job to finish, so the retry finds
// its replacement and not the same worker again.
func (w *worker) awaitDone(ctx context.Context) error {
	select {
	case <-w.done:
		return nil
	default:
	}

	select {
	case <-w.done:
		return nil
	case <-ctx.Done():
		return ctx.Err()
	}
}

// finishJobs answers every job left in a sealed queue: it runs them while ctx
// lasts and fails the rest. The next start trims any body they cached.
func (w *worker) finishJobs(ctx context.Context) {
	for {
		select {
		case j := <-w.jobs:
			if ctx.Err() != nil {
				w.failJob(j)
			} else {
				j.result <- w.executeJob(ctx, j)
			}
		default:
			return
		}
	}
}

// failJob answers a job the worker accepted but cannot run. An action, undo or
// discard may already have been answered as accepted, so it is also reported on
// the event stream (velo-e1m).
func (w *worker) failJob(j *Job) {
	w.log.Warn("worker: job not run", "user_hash", w.hash, "kind", j.Kind)

	var failed events.ActionFailed

	switch j.Kind {
	case JobAction:
		failed = events.ActionFailed{ActionID: j.ActionID, Message: actionFailedMessage}
	case JobUndo:
		failed = events.ActionFailed{ActionID: j.UndoID, Message: actionFailedMessage}
	case JobDraftDiscard:
		failed = events.ActionFailed{Message: draftDiscardFailedMessage}
	}

	if failed.Message != "" {
		w.publish(events.Event{Name: events.NameActionFailed, Data: failed})
	}

	j.result <- JobResult{ActionID: failed.ActionID, Err: ErrMailServer}
}

// cancelledContext is an already-ended context, for finishJobs when nothing can
// run.
func cancelledContext() context.Context {
	ctx, cancel := context.WithCancel(context.Background())
	cancel()

	return ctx
}

// executeJob runs a job's IMAP command and optional cache effect, returning the
// classified reply. It never panics: every outcome fills the result channel
// exactly once (runJob does the reply).
func (w *worker) executeJob(ctx context.Context, j *Job) JobResult {
	switch j.Kind {
	case JobCreate:
		return w.createFolder(ctx, j)
	case JobRename:
		return w.renameFolder(ctx, j)
	case JobDelete:
		return w.deleteFolder(ctx, j)
	case JobFetchBody:
		return w.fetchBody(ctx, j.MessageID)
	case JobFetchPart:
		w.promotePrefetch(j.MessageID)

		return w.fetchPart(ctx, j.MessageID, j.Part)
	case JobMarkRead:
		return w.markRead(ctx, j.MessageIDs)
	case JobAction:
		return w.executeAction(ctx, j.Action, j.ActionID)
	case JobUndo:
		return w.undoAction(ctx, j.UndoID)
	case JobDraftSave:
		return w.saveDraft(ctx, j.Draft)
	case JobDraftDiscard:
		return w.discardDraft(ctx, j.DraftClaim)
	case JobDraftRead:
		return w.readDraft(ctx, j.MessageID, j.DraftClaim.MessageID)
	case JobSend:
		return w.sendDraft(ctx, j.Draft, j.SendDelay)
	case JobSendUndo:
		return w.undoSend(j.SendID)
	case JobSearchIngest:
		return w.ingestSearchHits(ctx, j.ID, j.UIDs)
	case JobPrefetch:
		w.queuePrefetch(j.MessageIDs)

		return JobResult{}
	case JobSnippets:
		w.queueSnippets(j.MessageIDs)

		return JobResult{}
	default:
		return JobResult{Err: fmt.Errorf("worker: unknown job kind %d", j.Kind)}
	}
}

// withForeground acquires the foreground lane, runs fn on its session and
// releases (poisoning on a transport failure so the next acquire redials). §7's
// foreground lane never waits behind background work (SPEC §6.5).
func (w *worker) withForeground(ctx context.Context, fn func(imapc.Session) error) error {
	return w.withForegroundOn(ctx, w.pool, fn)
}

// withForegroundOn is withForeground over an explicit pool, for callers off the
// loop goroutine, which must not read w.pool.
func (w *worker) withForegroundOn(ctx context.Context, pool *imapc.Pool, fn func(imapc.Session) error) error {
	lease, err := pool.Acquire(ctx, imapc.RoleForeground)
	if err != nil {
		return err
	}

	defer lease.Release()

	if err := fn(lease.Session()); err != nil {
		lease.Poison()

		return err
	}

	return nil
}

// createFolder issues CREATE, then STATUS + SaveFolder for the empty row (013,
// plan §2.5). The requested post-mutation sync reconciles roles/counts.
func (w *worker) createFolder(ctx context.Context, j *Job) JobResult {
	var counters counterData

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		if cerr := sess.Create(ctx, j.Name, nil); cerr != nil {
			return cerr
		}

		counters = w.folderStatus(ctx, sess, j.Name)

		return nil
	})
	if err != nil {
		return JobResult{Err: classifyFolderError(err)}
	}

	cf := store.CachedFolder{
		Name:          j.Name,
		Delim:         w.delimFor(j.Name),
		UIDValidity:   counters.uidValidity,
		UIDNext:       counters.uidNext,
		HighestModSeq: counters.highestModSeq,
		Total:         counters.total,
		Unread:        counters.unread,
	}

	if parent, _ := mailbox.SplitParent(cf.Name, firstRune(cf.Delim)); parent != "" {
		if pid, ok := w.folderIDByName(ctx, parent); ok {
			cf.ParentID = &pid
		}
	}

	id, err := w.cache.SaveFolder(ctx, cf)
	if err != nil {
		return JobResult{Err: fmt.Errorf("worker: save created folder: %w", err)}
	}

	stored, err := w.cache.Folder(ctx, id)
	if err != nil {
		stored = cf
		stored.ID = id
	}

	w.requestSync()

	return JobResult{Folder: stored}
}

// renameFolder issues RENAME and rewrites the cache in place (013, plan §2.5),
// leaving messages, threads and counters untouched.
func (w *worker) renameFolder(ctx context.Context, j *Job) JobResult {
	f, err := w.cache.Folder(ctx, j.ID)
	if err != nil {
		return JobResult{Err: ErrFolderNotFound}
	}

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		return sess.Rename(ctx, f.Name, j.Name)
	})
	if err != nil {
		return JobResult{Err: classifyFolderError(err)}
	}

	if err := w.cache.RenameFolder(ctx, j.ID, f.Name, j.Name, f.Delim, j.Parent); err != nil {
		return JobResult{Err: fmt.Errorf("worker: rename folder in cache: %w", err)}
	}

	stored, err := w.cache.Folder(ctx, j.ID)
	if err != nil {
		return JobResult{Err: fmt.Errorf("worker: read renamed folder: %w", err)}
	}

	w.requestSync()

	return JobResult{Folder: stored}
}

// deleteFolder refuses a non-empty folder (unless force) or a folder with
// children, then issues DELETE and removes the cache rows (013, §8.2). The store
// cascade reconciles address counters (012).
func (w *worker) deleteFolder(ctx context.Context, j *Job) JobResult {
	f, err := w.cache.Folder(ctx, j.ID)
	if err != nil {
		return JobResult{Err: ErrFolderNotFound}
	}

	children, err := w.cache.CountChildFolders(ctx, j.ID)
	if err != nil {
		return JobResult{Err: fmt.Errorf("worker: count child folders: %w", err)}
	}

	if children > 0 {
		return JobResult{Err: ErrFolderHasChildren}
	}

	if !j.Force {
		messages, merr := w.cache.CountFolderMessages(ctx, j.ID)
		if merr != nil {
			return JobResult{Err: fmt.Errorf("worker: count folder messages: %w", merr)}
		}

		if messages > 0 {
			return JobResult{Err: ErrFolderNotEmpty}
		}
	}

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		return sess.Delete(ctx, f.Name)
	})
	if err != nil {
		return JobResult{Err: classifyFolderError(err)}
	}

	if err := w.cache.DeleteFolder(ctx, j.ID); err != nil {
		return JobResult{Err: fmt.Errorf("worker: delete folder in cache: %w", err)}
	}

	w.requestSync()

	return JobResult{}
}

// folderIDByName returns a cached folder's row id by name.
func (w *worker) folderIDByName(ctx context.Context, name string) (int64, bool) {
	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return 0, false
	}

	for _, f := range folders {
		if f.Name == name {
			return f.ID, true
		}
	}

	return 0, false
}

// delimFor returns the delimiter an existing cached folder uses for its name's
// hierarchy, or '/' (the common default) when none can be inferred. A created
// folder's delimiter matches the server's for its siblings.
func (w *worker) delimFor(_ string) string {
	folders, err := w.cache.Folders(context.Background())
	if err != nil {
		return "/"
	}

	for _, f := range folders {
		if f.Delim != "" {
			return f.Delim
		}
	}

	return "/"
}

// firstRune returns s's first rune, or 0 for an empty string.
func firstRune(s string) rune {
	for _, r := range s {
		return r
	}

	return 0
}

// classifyFolderError maps an imapc/cache error to a folder-mutation sentinel.
func classifyFolderError(err error) error {
	switch {
	case errors.Is(err, imapc.ErrFolderExists):
		return ErrFolderExists
	case errors.Is(err, imapc.ErrFolderNotFound):
		return ErrFolderNotFound
	case errors.Is(err, imapc.ErrAuthFailed):
		return imapc.ErrAuthFailed
	default:
		return ErrMailServer
	}
}
