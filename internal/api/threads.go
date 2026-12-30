package api

import (
	"context"
	"errors"
	"net/http"
	"strconv"
	"time"

	"velo/internal/auth"
	"velo/internal/search"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the read endpoints of the cache-reading API (013, SPEC §8.3,
// §14.2): GET /api/folders and GET /api/threads. It reads the user's cache
// read-only; the worker stays its sole writer.

// folderJSON is one folder in the GET /api/folders answer (plan §2.8).
type folderJSON struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	ParentID *int64  `json:"parentId"`
	Role     *string `json:"role"`
	Total    int     `json:"total"`
	Unread   int     `json:"unread"`
}

// foldersResponse is the GET /api/folders answer: every cached folder plus the
// tree delimiter.
type foldersResponse struct {
	Folders []folderJSON `json:"folders"`
	Delim   string       `json:"delim"`
}

// serveFolders answers GET /api/folders (013, SPEC §14.2).
func (s *server) serveFolders(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	_, user, ok := s.withSession(w, r)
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

	folders, err := c.Folders(r.Context())
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, foldersResponse{
		Folders: folderList(folders),
		Delim:   delimOf(folders),
	})
}

// folderList maps cached folders onto the wire shape, ordered by id (the store's
// own order) so the tree is deterministic.
func folderList(folders []store.CachedFolder) []folderJSON {
	out := make([]folderJSON, 0, len(folders))

	for _, f := range folders {
		out = append(out, folderJSON{
			ID:       f.ID,
			Name:     f.Name,
			ParentID: f.ParentID,
			Role:     f.Role,
			Total:    f.Total,
			Unread:   f.Unread,
		})
	}

	if out == nil {
		out = []folderJSON{}
	}

	return out
}

// delimOf returns the server's hierarchy delimiter, taken from the first folder
// that carries one (all folders share it on a given server).
func delimOf(folders []store.CachedFolder) string {
	for _, f := range folders {
		if f.Delim != "" {
			return f.Delim
		}
	}

	return ""
}

// threadParticipant is one conversation participant on the wire.
type threadParticipant struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

// threadFolderJSON is one folder chip on a conversation row.
type threadFolderJSON struct {
	ID   int64   `json:"id"`
	Name string  `json:"name"`
	Role *string `json:"role"`
}

// threadJSON is one conversation row (plan §2.8).
type threadJSON struct {
	Key           string              `json:"key"`
	Subject       string              `json:"subject"`
	Participants  []threadParticipant `json:"participants"`
	MessageCount  int                 `json:"messageCount"`
	Snippet       string              `json:"snippet"`
	Date          string              `json:"date"`
	Folders       []threadFolderJSON  `json:"folders"`
	Unread        bool                `json:"unread"`
	Starred       bool                `json:"starred"`
	HasAttachment bool                `json:"hasAttachment"`
}

// messageJSON is one conversation-off message row (plan §2.8). MessageID is set
// only on a draft's row: a draft's cache row id and UID change with every save,
// while its Message-ID is the identity the SPA already holds from the save, so
// it can match a row to the draft it just saved or discarded (velo-r6u).
// omitempty keeps every other row byte-identical.
type messageJSON struct {
	ID            int64             `json:"id"`
	ThreadKey     string            `json:"threadKey"`
	MessageID     string            `json:"messageId,omitempty"`
	From          threadParticipant `json:"from"`
	Subject       string            `json:"subject"`
	Snippet       string            `json:"snippet"`
	Date          string            `json:"date"`
	Folder        threadFolderJSON  `json:"folder"`
	Unread        bool              `json:"unread"`
	Starred       bool              `json:"starred"`
	HasAttachment bool              `json:"hasAttachment"`
}

// threadsResponse is the GET /api/threads answer: total plus one page of items.
// Searching is present only while a server pass for `q` is running (029 plan
// §2.2); omitempty keeps every list golden byte-identical.
type threadsResponse struct {
	Total     int    `json:"total"`
	Items     []any  `json:"items"`
	Searching bool   `json:"searching,omitempty"`
	Query     string `json:"query,omitempty"`
}

// serveThreads answers GET /api/threads?view=&page=&size= (013, SPEC §8.3).
func (s *server) serveThreads(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	sess, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	view, ok := s.parseView(w, r)
	if !ok {
		return
	}

	page := parsePage(r.URL.Query().Get("page"))
	size := parseSize(r.URL.Query().Get("size"))

	// view=search compiles the query before touching the cache, so a blank q is
	// refused without a cache read (029 plan §2.6).
	var searchQuery *search.Query

	if view.Kind == store.ViewSearch {
		searchQuery, ok = s.searchView(w, r, &view)
		if !ok {
			return
		}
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

	// A `label:` naming a junk/trash folder reaches it just as `in:junk` does,
	// so the display exclusion lifts here where the folder roles are known
	// (029 review B2).
	var serverSearch, serverHeld bool

	if searchQuery != nil {
		if err := s.applyLabelLift(r.Context(), c, &view, searchQuery); err != nil {
			s.writeInternal(w, r, err)

			return
		}

		serverSearch, serverHeld, err = s.useServer(r.Context(), c, user.ID, &view, searchQuery)
		if err != nil {
			s.writeInternal(w, r, err)

			return
		}
	}

	settings, err := s.deps.Accounts.Settings(r.Context(), user.ID)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	// A valid size (25/50/100) wins; an absent or unrecognized size falls back to
	// the user's Settings.PageSize (plan §2.8).
	if size == 0 {
		size = settings.PageSize
	}

	// Drafts are not conversations: each draft is an editable message the SPA
	// reopens in compose, and the parse-back key is the cache row id. They stay
	// message rows even when conversation view is on, so a row carries that id
	// (SPEC §12.1).
	if settings.ConversationView && view.Kind != store.ViewDrafts {
		page, err := c.ListThreads(r.Context(), view, page, size)
		if err != nil {
			s.writeStoreError(w, r, err)

			return
		}

		items := make([]any, 0, len(page.Items))

		for _, t := range page.Items {
			items = append(items, threadToJSON(t))
		}

		resp := threadsResponse{Total: page.Total, Items: items}
		var launchSearch func()
		if searchQuery != nil {
			resp.Query = searchQuery.Input()
		}

		if serverSearch {
			resp.Searching = !serverHeld
			launchSearch = s.submitSearchPass(user, sess, searchQuery)
		}

		s.schedulePrefetch(user, sess, snippetlessThreads(page.Items), prefetchIDs(threadRefs(page.Items)))
		s.answerThreads(w, resp, launchSearch)

		return
	}

	pageMsgs, err := c.ListMessages(r.Context(), view, page, size)
	if err != nil {
		s.writeStoreError(w, r, err)

		return
	}

	items := make([]any, 0, len(pageMsgs.Items))
	refs := make([]store.MessageRef, 0, len(pageMsgs.Items))

	var snippetless []int64

	for _, m := range pageMsgs.Items {
		if m.Snippet == "" {
			snippetless = append(snippetless, m.ID)
		}

		items = append(items, messageToJSON(m))
		refs = append(refs, store.MessageRef{ID: m.ID, BodyState: m.BodyState})
	}

	resp := threadsResponse{Total: pageMsgs.Total, Items: items}
	var launchSearch func()
	if searchQuery != nil {
		resp.Query = searchQuery.Input()
	}

	if serverSearch {
		resp.Searching = !serverHeld
		launchSearch = s.submitSearchPass(user, sess, searchQuery)
	}

	s.schedulePrefetch(user, sess, snippetless, prefetchIDs(refs))
	s.answerThreads(w, resp, launchSearch)
}

// answerThreads writes the list answer and then starts any server search pass.
// Flushing the JSON before submitting the job matters: a fast pass can publish
// `search_more` immediately, and the SPA must see the `searching` answer first
// or the notice is cleared before it is ever raised (029, 030).
func (s *server) answerThreads(w http.ResponseWriter, resp threadsResponse, launchSearch func()) {
	writeJSON(w, s.apiLogger(), http.StatusOK, resp)
	if launchSearch != nil {
		_ = http.NewResponseController(w).Flush()
		launchSearch()
	}
}

// prefetchPageLimit is one first page worth of messages the API asks the
// worker to prefetch on every view open (velo-39k).
const prefetchPageLimit = 25

// prefetchIDs picks up to a first page (25) of uncached message bodies from
// the page's messages in display order. Cached full/text bodies are skipped;
// the worker rechecks the cache when it runs the prefetch.
func prefetchIDs(refs []store.MessageRef) []int64 {
	ids := make([]int64, 0, prefetchPageLimit)

	for _, ref := range refs {
		if len(ids) >= prefetchPageLimit {
			break
		}

		if ref.ID == 0 || bodyCached(ref.BodyState) {
			continue
		}

		ids = append(ids, ref.ID)
	}

	return ids
}

// snippetlessThreads picks, from each row without a snippet, the newest message,
// whose snippet the row shows.
func snippetlessThreads(threads []store.ThreadRow) []int64 {
	var ids []int64

	for _, t := range threads {
		if t.Snippet == "" && len(t.Messages) > 0 {
			ids = append(ids, t.Messages[0].ID)
		}
	}

	return ids
}

// threadRefs orders refs across conversation rows: the newest message of every
// visible row first, then each row's remaining messages, so one long thread
// cannot consume the whole first-page prefetch budget (velo-39k). Cached bodies
// are filtered later by prefetchIDs.
func threadRefs(threads []store.ThreadRow) []store.MessageRef {
	refs := make([]store.MessageRef, 0, len(threads))
	rest := make([]store.MessageRef, 0, len(threads))
	seen := make(map[int64]struct{}, len(threads))

	for _, t := range threads {
		if len(t.Messages) == 0 {
			continue
		}

		for i, ref := range t.Messages {
			if ref.ID == 0 {
				continue
			}

			if _, ok := seen[ref.ID]; ok {
				continue
			}

			seen[ref.ID] = struct{}{}

			if i == 0 {
				refs = append(refs, ref)
			} else {
				rest = append(rest, ref)
			}
		}
	}

	return append(refs, rest...)
}

// bodyCached reports whether a message body is already stored (full raw or
// reduced text), so prefetch can skip it.
func bodyCached(state string) bool {
	return state == store.BodyStateFull || state == store.BodyStateText
}

// schedulePrefetch asks the worker for the page's missing snippets and then to
// prefetch the given visible message bodies ahead of background sync (SPEC §9.4,
// velo-c25, velo-qin, velo-39k). It never blocks the list response: the request
// is enqueued off the request path on a background context, so a navigation
// cancels the worker's previous pending set the moment the next list load
// arrives. It never marks anything read.
func (s *server) schedulePrefetch(user store.User, sess authResult, snippetless, ids []int64) {
	jobs := []*worker.Job{worker.NewPrefetchJob(ids)}
	if len(snippetless) > 0 {
		jobs = []*worker.Job{worker.NewSnippetJob(snippetless), jobs[0]}
	}

	s.enqueue(user, sess.auth, jobs...)
}

// enqueue hands jobs to the user's worker in order, off the request path and
// without waiting for them to run.
func (s *server) enqueue(user store.User, authed auth.Authenticated, jobs ...*worker.Job) {
	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, authed))
	}

	go func() {
		for _, j := range jobs {
			if err := s.deps.Workers.Enqueue(context.Background(), user.ID, j, ensure); err != nil {
				s.apiLogger().Warn("api: worker enqueue failed", "error", err)
			}
		}
	}()
}

// parseView decodes the view query, writing a 400 invalid_request on a bad
// value. folder=<id> is required with view=folder (plan §2.7).
func (s *server) parseView(w http.ResponseWriter, r *http.Request) (store.View, bool) {
	q := r.URL.Query()
	raw := q.Get("view")

	v := store.View{Kind: store.ViewKind(raw)}

	switch store.ViewKind(raw) {
	case store.ViewInbox, store.ViewStarred, store.ViewSent, store.ViewDrafts,
		store.ViewSpam, store.ViewTrash, store.ViewAll:
		return v, true
	case store.ViewFolder:
		id, err := strconv.ParseInt(q.Get("folder"), 10, 64)
		if err != nil || id == 0 {
			writeFailure(w, s.apiLogger(), Failure{
				Status: http.StatusBadRequest, Code: "invalid_request",
				Message: "That folder is not valid.",
			})

			return store.View{}, false
		}

		v.FolderID = id

		return v, true
	case store.ViewSearch:
		// The predicate itself is filled by searchView, which needs the request
		// clock; parseView only vouches for the kind.
		return v, true
	default:
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusBadRequest, Code: "invalid_request",
			Message: "That view is not valid.",
		})

		return store.View{}, false
	}
}

// parsePage reads a page number, defaulting to 1 (plan §2.8).
func parsePage(raw string) int {
	if raw == "" {
		return 1
	}

	n, err := strconv.Atoi(raw)
	if err != nil || n < 1 {
		return 1
	}

	return n
}

// parseSize reads a page size, defaulting to 0 (the caller fills the setting).
func parseSize(raw string) int {
	switch raw {
	case "25":
		return 25
	case "50":
		return 50
	case "100":
		return 100
	default:
		return 0
	}
}

// threadToJSON maps a store row onto the wire shape.
func threadToJSON(t store.ThreadRow) threadJSON {
	participants := make([]threadParticipant, 0, len(t.Participants))
	for _, p := range t.Participants {
		participants = append(participants, threadParticipant{Name: p.Name, Addr: p.Addr})
	}

	folders := make([]threadFolderJSON, 0, len(t.Folders))
	for _, f := range t.Folders {
		folders = append(folders, threadFolderJSON{ID: f.ID, Name: f.Name, Role: f.Role})
	}

	return threadJSON{
		Key:           t.Key,
		Subject:       t.Subject,
		Participants:  participants,
		MessageCount:  t.MessageCount,
		Snippet:       t.Snippet,
		Date:          formatTime(t.Date),
		Folders:       folders,
		Unread:        t.Unread,
		Starred:       t.Starred,
		HasAttachment: t.HasAttachment,
	}
}

// messageToJSON maps a store row onto the wire shape.
func messageToJSON(m store.MessageRow) messageJSON {
	var messageID string
	if m.Folder.Role != nil && *m.Folder.Role == store.RoleDrafts {
		messageID = m.MessageID
	}

	return messageJSON{
		ID:            m.ID,
		ThreadKey:     m.ThreadKey,
		MessageID:     messageID,
		From:          threadParticipant{Name: m.From.Name, Addr: m.From.Addr},
		Subject:       m.Subject,
		Snippet:       m.Snippet,
		Date:          formatTime(m.Date),
		Folder:        threadFolderJSON{ID: m.Folder.ID, Name: m.Folder.Name, Role: m.Folder.Role},
		Unread:        m.Unread,
		Starred:       m.Starred,
		HasAttachment: m.HasAttachment,
	}
}

// withSession authenticates the request, returning the resolved session (or
// writing the 401) and the user row. It is the shared prologue for authenticated
// handlers.
func (s *server) withSession(w http.ResponseWriter, r *http.Request) (authResult, store.User, bool) {
	r2, ok := s.authenticate(w, r)
	if !ok {
		return authResult{}, store.User{}, false
	}

	sess, ok := sessionFrom(r2.Context())
	if !ok {
		s.writeSignedOut(w, r2)

		return authResult{}, store.User{}, false
	}

	return sess, sess.user, true
}

// writeSyncing writes the 503 syncing refusal (013, plan §2.2).
func (s *server) writeSyncing(w http.ResponseWriter, r *http.Request) {
	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusServiceUnavailable, Code: "syncing",
		Message: "Vélo is still getting your mail ready. Please try again in a moment.",
	})
}

// writeInternal logs and writes the 500 internal envelope.
func (s *server) writeInternal(w http.ResponseWriter, r *http.Request, err error) {
	s.apiLogger().Error("api: request failed", userLogAttrs(r, "path", logPath(r.URL.Path), "error", err)...)
	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusInternalServerError, Code: "internal",
		Message: "Something went wrong on Vélo's side.",
	})
}

// writeStoreError maps a store read error: a missing folder in a folder view is
// a 404 not_found, anything else a 500.
func (s *server) writeStoreError(w http.ResponseWriter, r *http.Request, err error) {
	if errors.Is(err, store.ErrNotFound) {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusNotFound, Code: "not_found", Message: "That folder does not exist.",
		})

		return
	}

	s.writeInternal(w, r, err)
}

// formatTime renders a timestamp as RFC3339 UTC, the wire convention (plan
// §2.8). A zero time renders as the zero instant, never a marshal error.
func formatTime(t time.Time) string {
	return t.UTC().Format(time.RFC3339)
}
