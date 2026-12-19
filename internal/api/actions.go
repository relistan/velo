package api

import (
	"context"
	"encoding/hex"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/worker"

	"github.com/jonboulle/clockwork"
)

// This file is the action endpoints (021, SPEC §8.4, §8.5, §14.2):
// POST /api/actions and POST /api/actions/{id}/undo. The handler resolves the
// selection from the cache (thread keys / message ids to rows visible in the
// current view, P4) and hands a partly-filled mailbox.Request to the worker,
// which plans against its live session and executes on the foreground lane.
// Non-delete actions wait for the round-trip so a fast Undo cannot 404 (plan
// §2); delete-family actions queue the intent and answer at once (velo-e1m).

// defaultActionTimeout bounds the HTTP wait for an action's IMAP round-trip. It
// bounds only the handler's wait, not the foreground lane (plan §2, §18).
const defaultActionTimeout = 30 * time.Second

// actionRequest is the POST /api/actions body.
type actionRequest struct {
	Op       string   `json:"op"`
	Threads  []string `json:"threads"`
	Messages []int64  `json:"messages"`
	View     string   `json:"view"`
	Folder   int64    `json:"folder"`
	Target   string   `json:"target"`
}

// actionResponse is the POST /api/actions answer: the minted action id and
// whether the SPA should offer Undo (021). For an async delete Undo is offered
// when the worker will register an entry for a plain delete (velo-e1m).
type actionResponse struct {
	ActionID string `json:"action_id"`
	Undoable bool   `json:"undoable"`
}

// actionTimeout returns the configured HTTP wait bound, or the default.
func (s *server) actionTimeout() time.Duration {
	if s.deps.ActionTimeout > 0 {
		return s.deps.ActionTimeout
	}

	return defaultActionTimeout
}

// postAction handles POST /api/actions (021, SPEC §8.4).
func (s *server) postAction(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	var body actionRequest
	if err := decodeJSONBody(r, &body); err != nil {
		s.writeInvalidRequest(w, "The action request couldn't be read.")

		return
	}

	action, ok := parseActionKind(body.Op)
	if !ok {
		s.writeInvalidRequest(w, "That action is not valid.")

		return
	}

	view, ok := s.actionView(w, body)
	if !ok {
		return
	}

	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	if !ok {
		s.writeSyncing(w, r)

		return
	}

	defer func() { _ = c.Close() }()

	// The empty actions act on a whole role folder, not a selection; their set is
	// derived live by the worker (plan §3).
	var selection mailbox.Selection
	if action == mailbox.ActionEmptyTrash || action == mailbox.ActionEmptyJunk {
		selection = mailbox.Selection{}
	} else {
		selection, ok = s.resolveSelection(w, r, c, view, body)
		if !ok {
			return
		}
	}

	req := &mailbox.Request{
		Action:    action,
		Target:    body.Target,
		Selection: selection,
		View:      s.toMailboxView(r, c, view),
	}

	// A move needs its destination named.
	if action == mailbox.ActionMove && strings.TrimSpace(body.Target) == "" {
		s.writeInvalidRequest(w, "Choose a folder to move to.")

		return
	}

	// Deletes are asynchronous (velo-e1m): the response returns once the intent
	// is accepted and the worker performs the IMAP move/expunge in the
	// background, the same way mark-read and search passes already do. The
	// action id is minted here so the response and the worker's undo registry
	// share it; Undo works once the worker has registered the action.
	if isAsyncDelete(action) {
		actionID, err := s.mintActionID()
		if err != nil {
			s.writeInternal(w, r, err)

			return
		}

		j := worker.NewActionJobWithID(req, actionID)
		if !s.enqueueAction(w, r, sess, user, j) {
			return
		}

		writeJSON(w, s.apiLogger(), http.StatusOK, actionResponse{
			ActionID: actionID,
			Undoable: action == mailbox.ActionDelete,
		})

		return
	}

	j := worker.NewActionJob(req)

	res, err := s.submitAction(w, r, sess, user, j)
	if err != nil {
		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, actionResponse{ActionID: res.ActionID, Undoable: res.Undoable})
}

// isAsyncDelete reports whether action performs delete-family IMAP work that
// should run after the HTTP response (velo-e1m).
func isAsyncDelete(action mailbox.ActionKind) bool {
	switch action {
	case mailbox.ActionDelete, mailbox.ActionDeleteForever,
		mailbox.ActionEmptyTrash, mailbox.ActionEmptyJunk:
		return true
	default:
		return false
	}
}

// mintActionID returns an opaque action id from the injected random source.
func (s *server) mintActionID() (string, error) {
	if s.deps.Rand == nil {
		return "", errors.New("api: random source unavailable")
	}

	buf := make([]byte, 16)
	if _, err := io.ReadFull(s.deps.Rand, buf); err != nil {
		return "", err
	}

	return hex.EncodeToString(buf), nil
}

// enqueueAction queues j on the worker without waiting for its IMAP work, so an
// async delete can answer once the intent is accepted (velo-e1m). It maps a
// submit failure onto the wire and reports whether the handler should continue.
// Once queued, any later Undo job is ordered behind the delete, so a fast Undo
// still finds its registry entry. A job that fails publishes action_failed and
// the SPA refetches server truth.
func (s *server) enqueueAction(
	w http.ResponseWriter, r *http.Request, sess authResult, user store.User, j *worker.Job,
) bool {
	ctx, cancel := clockwork.WithTimeout(r.Context(), s.deps.Clock, s.actionTimeout())
	defer cancel()

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	if err := s.deps.Workers.Enqueue(ctx, user.ID, j, ensure); err != nil {
		if errors.Is(err, context.Canceled) {
			return false
		}

		if errors.Is(err, context.DeadlineExceeded) {
			writeFailure(w, s.apiLogger(), Failure{
				Status: http.StatusBadGateway, Code: "mail_server_error",
				Message: actionErrorText,
			})

			return false
		}

		if errors.Is(err, worker.ErrNoWorker) {
			s.writeSyncing(w, r)

			return false
		}

		s.writeInternal(w, r, err)

		return false
	}

	return true
}

// postUndo handles POST /api/actions/{id}/undo (021, SPEC §8.5).
func (s *server) postUndo(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	id := actionIDPath(r.URL.Path)
	if id == "" {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That action does not exist.",
		})

		return
	}

	_, err := s.submitAction(w, r, sess, user, worker.NewUndoJob(id))
	if err != nil {
		return
	}

	w.WriteHeader(http.StatusOK)
}

// submitAction dispatches an action job with the bounded HTTP wait and maps the
// outcome onto the wire. A timeout is an unknown outcome, answered 502 (never the
// "client gone" shortcut), so the SPA refetches truth (plan §2).
func (s *server) submitAction(
	w http.ResponseWriter, r *http.Request, sess authResult, user store.User, j *worker.Job,
) (worker.JobResult, error) {
	ctx, cancel := clockwork.WithTimeout(r.Context(), s.deps.Clock, s.actionTimeout())
	defer cancel()

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	res, err := s.deps.Workers.Submit(ctx, user.ID, j, ensure)
	if err != nil {
		if errors.Is(err, context.DeadlineExceeded) {
			// The worker may still succeed; the SPA reconciles from the server.
			writeFailure(w, s.apiLogger(), Failure{
				Status: http.StatusBadGateway, Code: "mail_server_error",
				Message: actionErrorText,
			})

			return worker.JobResult{}, err
		}

		if errors.Is(err, context.Canceled) {
			// The client went away; there is nobody to answer.
			return worker.JobResult{}, err
		}

		if errors.Is(err, worker.ErrNoWorker) {
			s.writeSyncing(w, r)

			return worker.JobResult{}, err
		}

		s.writeInternal(w, r, err)

		return worker.JobResult{}, err
	}

	if res.Err != nil {
		s.writeActionError(w, r, res.Err)

		return worker.JobResult{}, res.Err
	}

	return res, nil
}

// actionErrorText is the single opaque mail-server refusal message (P2).
const actionErrorText = "The mail server couldn't complete that change. Please try again."

// writeActionError maps a worker action sentinel onto the closed §14.1 codes
// (plan §2).
func (s *server) writeActionError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, worker.ErrActionNotFound):
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That action can't be undone.",
		})
	case errors.Is(err, worker.ErrInvalidAction),
		errors.Is(err, mailbox.ErrCannotCreateArchive),
		errors.Is(err, mailbox.ErrNoDestination):
		s.writeInvalidRequest(w, "That action isn't possible on this mailbox.")
	default:
		s.apiLogger().Error("api: action failed", userLogAttrs(r, "path", logPath(r.URL.Path), "error", err)...)
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusBadGateway, Code: "mail_server_error", Message: actionErrorText,
		})
	}
}

// resolveSelection loads the rows a request names, from the user's cache and the
// current view (P4). An empty resolution is a 404 (a key/id naming no visible
// row).
func (s *server) resolveSelection(
	w http.ResponseWriter, r *http.Request, c *store.Cache, view store.View, body actionRequest,
) (mailbox.Selection, bool) {
	var msgs []mailbox.Message

	for _, key := range body.Threads {
		rows, err := c.ThreadMessages(r.Context(), key, view)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				writeFailure(w, s.apiLogger(), Failure{
					Status: http.StatusNotFound, Code: "not_found", Message: "That conversation does not exist.",
				})

				return mailbox.Selection{}, false
			}

			s.writeStoreError(w, r, err)

			return mailbox.Selection{}, false
		}

		msgs = append(msgs, actionMessagesToPlanner(rows)...)
	}

	if len(body.Messages) > 0 {
		rows, err := c.MessagesByID(r.Context(), body.Messages)
		if err != nil {
			s.writeStoreError(w, r, err)

			return mailbox.Selection{}, false
		}

		msgs = append(msgs, actionMessagesToPlanner(rows)...)
	}

	if len(msgs) == 0 {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That message does not exist.",
		})

		return mailbox.Selection{}, false
	}

	// A message-id selection acts on exactly those messages; a thread selection
	// acts on the whole conversation.
	return mailbox.Selection{Messages: msgs, Single: len(body.Messages) > 0 && len(body.Threads) == 0}, true
}

// actionView parses the request's view, writing a 400 on a bad value. A folder
// view needs the folder id.
func (s *server) actionView(w http.ResponseWriter, body actionRequest) (store.View, bool) {
	v := store.View{Kind: store.ViewKind(body.View)}

	switch v.Kind {
	case store.ViewInbox, store.ViewStarred, store.ViewSent, store.ViewDrafts,
		store.ViewSpam, store.ViewTrash, store.ViewAll:
		return v, true
	case store.ViewSearch:
		// Search acts like Starred/All (029 plan §2.6): the planner's ViewSearch
		// behaves per-message from each message's own folder. The store never
		// sees a search predicate here — the selection is resolved by key/id with
		// the default display (internal/store's detailDisplay).
		return v, true
	case store.ViewFolder:
		if body.Folder == 0 {
			s.writeInvalidRequest(w, "That folder is not valid.")

			return store.View{}, false
		}

		v.FolderID = body.Folder

		return v, true
	default:
		s.writeInvalidRequest(w, "That view is not valid.")

		return store.View{}, false
	}
}

// toMailboxView maps the store view onto the planner's view vocabulary. A
// folder view carries the resolved folder name so the planner can scope Move-to
// to that folder; a role view carries the matching role so the planner can scope
// Move-to to the role's folder (SPEC §8.4). Starred and All stay unscoped: they
// act per-message from each message's own folder.
func (s *server) toMailboxView(r *http.Request, c *store.Cache, v store.View) mailbox.View {
	view := mailbox.View{Kind: mailbox.ViewKind(v.Kind)}

	switch v.Kind {
	case store.ViewFolder:
		if f, err := c.Folder(r.Context(), v.FolderID); err == nil {
			view.Folder = f.Name
		}
	case store.ViewInbox:
		view.Role = mailbox.RoleInbox
	case store.ViewSent:
		view.Role = mailbox.RoleSent
	case store.ViewDrafts:
		view.Role = mailbox.RoleDrafts
	case store.ViewSpam:
		view.Role = mailbox.RoleJunk
	case store.ViewTrash:
		view.Role = mailbox.RoleTrash
	}

	return view
}

// parseActionKind maps an op string onto the planner's action vocabulary.
func parseActionKind(op string) (mailbox.ActionKind, bool) {
	switch mailbox.ActionKind(op) {
	case mailbox.ActionArchive, mailbox.ActionDelete, mailbox.ActionDeleteForever,
		mailbox.ActionEmptyTrash, mailbox.ActionEmptyJunk, mailbox.ActionReportSpam,
		mailbox.ActionNotSpam, mailbox.ActionStar, mailbox.ActionUnstar,
		mailbox.ActionMarkRead, mailbox.ActionMarkUnread, mailbox.ActionMove:
		return mailbox.ActionKind(op), true
	default:
		return "", false
	}
}

// actionMessagesToPlanner converts store action rows to planner messages,
// merging system flags and keywords into one flag set.
func actionMessagesToPlanner(rows []store.ActionMessage) []mailbox.Message {
	out := make([]mailbox.Message, 0, len(rows))

	for _, m := range rows {
		out = append(out, mailbox.Message{
			ID:        m.ID,
			UID:       m.UID,
			Folder:    m.Folder,
			Role:      m.Role,
			Flags:     m.Flags,
			MessageID: m.MessageID,
		})
	}

	return out
}

// actionIDPath extracts {id} from /api/actions/{id}/undo.
func actionIDPath(p string) string {
	rest := strings.TrimPrefix(p, "/api/actions/")
	rest = strings.TrimSuffix(rest, "/undo")
	rest = strings.TrimSuffix(rest, "/")

	if rest == "" || strings.Contains(rest, "/") {
		return ""
	}

	// The id is opaque; a purely numeric one is still a valid opaque id.
	if _, err := strconv.Atoi(rest); err == nil && rest == "0" {
		return ""
	}

	return rest
}

// isActionUndoPath reports whether p is /api/actions/{id}/undo.
func isActionUndoPath(p string) bool {
	if !strings.HasPrefix(p, "/api/actions/") || !strings.HasSuffix(p, "/undo") {
		return false
	}

	return actionIDPath(p) != ""
}
