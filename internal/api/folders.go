package api

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strconv"
	"strings"

	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the folder-mutation endpoints of the cache-reading API (013,
// SPEC §8.2): POST /api/folders, PATCH /api/folders/{id} and
// DELETE /api/folders/{id}. Each command reaches the worker over its job channel
// (§7: state-changing commands go through the worker); the handler never writes
// the cache.

// createFolderRequest is the POST /api/folders body.
type createFolderRequest struct {
	Name   string `json:"name"`
	Parent string `json:"parent"`
}

// renameFolderRequest is the PATCH /api/folders/{id} body: a new name and an
// optional parent to move under ("rename-move").
type renameFolderRequest struct {
	Name   string `json:"name"`
	Parent string `json:"parent"`
}

// folderMutationResponse is the create/rename reply: the affected folder.
type folderMutationResponse struct {
	Folder folderJSON `json:"folder"`
}

// createFolder handles POST /api/folders (013, SPEC §8.2).
func (s *server) createFolder(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	var body createFolderRequest
	if err := decodeJSONBody(r, &body); err != nil {
		s.writeInvalidRequest(w, "The folder request couldn't be read.")

		return
	}

	name, _, ok := s.resolveFolderName(w, r, user, body.Name, body.Parent)
	if !ok {
		return
	}

	j := newJobFor(worker.JobCreate)
	j.Name = name

	res, ok := s.submit(w, r, sess, user, j)
	if !ok {
		return
	}

	writeJSON(w, s.apiLogger(), http.StatusCreated, folderMutationResponse{Folder: cachedToJSON(res.Folder)})
}

// renameFolder handles PATCH /api/folders/{id} (013, SPEC §8.2): a rename or a
// rename-move, executed on the server and rewritten in the cache in place.
func (s *server) renameFolder(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	id, ok := s.folderIDPath(w, r)
	if !ok {
		return
	}

	var body renameFolderRequest
	if err := decodeJSONBody(r, &body); err != nil {
		s.writeInvalidRequest(w, "The folder request couldn't be read.")

		return
	}

	name, parentID, ok := s.resolveFolderName(w, r, user, body.Name, body.Parent)
	if !ok {
		return
	}

	j := newJobFor(worker.JobRename)
	j.ID = id
	j.Name = name
	j.Parent = parentID

	res, ok := s.submit(w, r, sess, user, j)
	if !ok {
		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, folderMutationResponse{Folder: cachedToJSON(res.Folder)})
}

// deleteFolder handles DELETE /api/folders/{id} (013, SPEC §8.2). A non-empty
// folder is refused 409 folder_not_empty unless ?force=1; a folder with children
// is always refused 409 folder_has_children.
func (s *server) deleteFolder(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	id, ok := s.folderIDPath(w, r)
	if !ok {
		return
	}

	j := newJobFor(worker.JobDelete)
	j.ID = id
	j.Force = r.URL.Query().Get("force") == "1"

	_, ok = s.submit(w, r, sess, user, j)
	if !ok {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// sessionOrFail loads the authenticated session and user from the request
// context, writing a 401 if they are absent.
func (s *server) sessionOrFail(w http.ResponseWriter, r *http.Request) (authResult, store.User, bool) {
	sess, ok := sessionFrom(r.Context())
	if !ok {
		s.writeSignedOut(w, r)

		return authResult{}, store.User{}, false
	}

	return sess, sess.user, true
}

// submit sends j to the worker, starting it on demand, and maps the outcome onto
// the wire. It returns the result and whether the handler should continue.
func (s *server) submit(
	w http.ResponseWriter, r *http.Request, sess authResult, user store.User, j *worker.Job,
) (worker.JobResult, bool) {
	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	res, err := s.deps.Workers.Submit(r.Context(), user.ID, j, ensure)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			// The client went away; there is nobody to answer. A queued command
			// still runs; one still waiting on a full queue never does (plan §3).
			return worker.JobResult{}, false
		}

		if errors.Is(err, worker.ErrNoWorker) {
			s.writeSyncing(w, r)

			return worker.JobResult{}, false
		}

		s.writeInternal(w, r, err)

		return worker.JobResult{}, false
	}

	if res.Err != nil {
		s.writeFolderError(w, r, res.Err)

		return worker.JobResult{}, false
	}

	return res, true
}

// writeFolderError maps a worker folder-mutation sentinel onto the closed §14.1
// error codes (plan §2.8).
func (s *server) writeFolderError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, worker.ErrFolderNotEmpty):
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusConflict, Code: "folder_not_empty",
			Message: "That folder still has messages. Delete them first, or confirm deleting the folder with its mail.",
		})
	case errors.Is(err, worker.ErrFolderHasChildren):
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusConflict, Code: "folder_has_children",
			Message: "That folder has subfolders. Delete or move them first.",
		})
	case errors.Is(err, worker.ErrFolderExists):
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusConflict, Code: "folder_exists",
			Message: "A folder with that name already exists.",
		})
	case errors.Is(err, worker.ErrFolderNotFound):
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That folder does not exist.",
		})
	default:
		s.apiLogger().Error("api: folder mutation failed", userLogAttrs(r, "path", logPath(r.URL.Path), "error", err)...)
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusBadGateway, Code: "mail_server_error",
			Message: "The mail server couldn't complete that change. Please try again.",
		})
	}
}

// resolveFolderName builds a full folder name from a base name and an optional
// parent folder id, using the cache's delimiter. It returns the resolved parent
// row id too (nil for top level), so a rename-move can set parent_id on the moved
// row in the same transaction. A name with no parent is a top-level name: a
// rename with no parent therefore moves the folder to the top level under that
// base name (the SPA always sends the parent for an in-place rename). It writes a
// 400 on a bad parent or a blank name and reports false.
func (s *server) resolveFolderName(
	w http.ResponseWriter, r *http.Request, user store.User, name, parent string,
) (string, *int64, bool) {
	name = strings.TrimSpace(name)
	if name == "" {
		s.writeInvalidRequest(w, "Please give the folder a name.")

		return "", nil, false
	}

	parent = strings.TrimSpace(parent)
	if parent == "" {
		return name, nil, true
	}

	c, ok, err := s.openReadCache(r.Context(), user)
	if err != nil {
		s.writeInternal(w, r, err)

		return "", nil, false
	}

	if !ok {
		s.writeSyncing(w, r)

		return "", nil, false
	}

	defer func() { _ = c.Close() }()

	parentID, perr := strconv.ParseInt(parent, 10, 64)
	if perr != nil || parentID == 0 {
		s.writeInvalidRequest(w, "That parent folder is not valid.")

		return "", nil, false
	}

	pf, perr := c.Folder(r.Context(), parentID)
	if perr != nil {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That parent folder does not exist.",
		})

		return "", nil, false
	}

	delim := pf.Delim
	if delim == "" {
		delim = "/"
	}

	return pf.Name + delim + name, &parentID, true
}

// folderIDPath parses the {id} segment of /api/folders/{id}. An unparseable or
// missing id is a 404 (a folder lookup inside the user's own cache), never a 400
// (plan §2.6).
func (s *server) folderIDPath(w http.ResponseWriter, r *http.Request) (int64, bool) {
	raw := strings.TrimPrefix(r.URL.Path, "/api/folders/")
	raw = strings.TrimSuffix(raw, "/")

	if raw == "" || strings.Contains(raw, "/") {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That folder does not exist.",
		})

		return 0, false
	}

	id, err := strconv.ParseInt(raw, 10, 64)
	if err != nil || id == 0 {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That folder does not exist.",
		})

		return 0, false
	}

	return id, true
}

// decodeJSONBody decodes a bounded JSON request body.
func decodeJSONBody(r *http.Request, dst any) error {
	return json.NewDecoder(r.Body).Decode(dst)
}

// writeInvalidRequest writes the 400 invalid_request envelope.
func (s *server) writeInvalidRequest(w http.ResponseWriter, message string) {
	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusBadRequest, Code: "invalid_request", Message: message,
	})
}

// cachedToJSON maps a store folder onto the wire shape.
func cachedToJSON(f store.CachedFolder) folderJSON {
	return folderJSON{
		ID: f.ID, Name: f.Name, ParentID: f.ParentID, Role: f.Role, Total: f.Total, Unread: f.Unread,
	}
}

// newJobFor builds a worker job of the given kind with its reply channel
// exported for the manager. It lives here so the api package depends only on the
// worker's exported constructor.
func newJobFor(kind worker.JobKind) *worker.Job {
	return worker.NewJob(kind)
}
