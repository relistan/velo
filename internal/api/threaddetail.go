package api

import (
	"context"
	"errors"
	"net/http"
	"strings"

	"velo/internal/auth"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the conversation detail read (018, SPEC §8.3, §10): GET
// /api/threads/{key}. It returns one conversation with server-side copy dedup,
// and submits a narrow mark-read-on-open job after building the response.

// detailPartJSON is one part listing on a detail message (018).
type detailPartJSON struct {
	Part        string `json:"part"`
	Filename    string `json:"filename"`
	ContentType string `json:"contentType"`
	Size        int64  `json:"size"`
	ContentID   string `json:"contentId"`
	Inline      bool   `json:"inline"`
}

// detailMessageJSON is one de-duplicated conversation member (018, plan §2.1).
type detailMessageJSON struct {
	ID            int64               `json:"id"`
	From          threadParticipant   `json:"from"`
	To            []threadParticipant `json:"to"`
	Cc            []threadParticipant `json:"cc"`
	ReplyTo       string              `json:"replyTo"`
	MessageID     string              `json:"messageId"`
	InReplyTo     string              `json:"inReplyTo"`
	References    []string            `json:"references"`
	Subject       string              `json:"subject"`
	Snippet       string              `json:"snippet"`
	Date          string              `json:"date"`
	Folders       []threadFolderJSON  `json:"folders"`
	Unread        bool                `json:"unread"`
	Starred       bool                `json:"starred"`
	HasAttachment bool                `json:"hasAttachment"`
	Parts         []detailPartJSON    `json:"parts"`
}

// threadDetailResponse is the GET /api/threads/{key} answer (018, plan §2.1).
type threadDetailResponse struct {
	Key           string              `json:"key"`
	Subject       string              `json:"subject"`
	Folders       []threadFolderJSON  `json:"folders"`
	Messages      []detailMessageJSON `json:"messages"`
	Unread        bool                `json:"unread"`
	Starred       bool                `json:"starred"`
	HasAttachment bool                `json:"hasAttachment"`
}

// isThreadDetailPath reports whether p is /api/threads/{key} (one segment).
func isThreadDetailPath(p string) bool {
	if !strings.HasPrefix(p, "/api/threads/") {
		return false
	}

	rest := strings.TrimPrefix(p, "/api/threads/")

	return rest != "" && !strings.Contains(rest, "/")
}

// serveThreadDetail answers GET /api/threads/{key}?view=&folder= (018). The
// optional view/folder mirror /api/threads; absent, it uses the whole
// conversation minus junk/trash (plan §2.2).
func (s *server) serveThreadDetail(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	sess, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	view, ok := s.parseDetailView(w, r)
	if !ok {
		return
	}

	key := strings.TrimPrefix(r.URL.Path, "/api/threads/")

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

	detail, err := c.ThreadByKey(r.Context(), key, view)
	if err != nil {
		// An unknown key is a stale bookmark (SPEC §10, §14.1): a merge
		// re-points the losing conversation, so the old key still resolves
		// through thread_refs. Answer 200 with the conversation it resolves to
		// and its *current* key in the body; 030 replaces the URL. An
		// unresolvable key stays 404.
		detail, ok = s.resolveStaleKey(w, r, c, key, view, err)
		if !ok {
			return
		}
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, detailToJSON(detail))

	// Collapsed messages show a snippet (SPEC §15.4).
	if ids := snippetlessMessages(detail.Messages); len(ids) > 0 {
		s.enqueue(user, sess.auth, worker.NewSnippetJob(ids))
	}

	// A hover prefetch (034, SPEC §15.1 P6) reads the conversation into the
	// client cache without marking it read; only a genuine open submits the
	// mark-read-on-open job.
	if r.URL.Query().Get("prefetch") == "1" {
		return
	}

	unread := unreadIDs(detail.Messages)
	if len(unread) > 0 {
		s.submitMarkRead(user, sess.auth, unread)
	}
}

// resolveStaleKey maps an unknown thread key onto its conversation's current
// key and reads that conversation, writing the matching error and reporting
// false when nothing resolves (029 plan §2.5). A 200 with the current key is the
// JSON-API answer: no 3xx, no new endpoint.
func (s *server) resolveStaleKey(
	w http.ResponseWriter, r *http.Request, c *store.Cache, key string, view store.View, cause error,
) (store.ThreadDetail, bool) {
	if !errors.Is(cause, store.ErrNotFound) {
		s.writeStoreError(w, r, cause)

		return store.ThreadDetail{}, false
	}

	current, ok, err := c.CanonicalThreadKey(r.Context(), key)
	if err != nil {
		s.writeInternal(w, r, err)

		return store.ThreadDetail{}, false
	}

	if !ok {
		s.writeStoreError(w, r, cause)

		return store.ThreadDetail{}, false
	}

	detail, err := c.ThreadByKey(r.Context(), current, view)
	if err != nil {
		s.writeStoreError(w, r, err)

		return store.ThreadDetail{}, false
	}

	return detail, true
}

// parseDetailView decodes the optional view/folder query. An absent view means
// the list default; a present but invalid view is a 400 (plan §2.2).
func (s *server) parseDetailView(w http.ResponseWriter, r *http.Request) (store.View, bool) {
	if r.URL.Query().Get("view") == "" {
		return store.View{}, true
	}

	return s.parseView(w, r)
}

// submitMarkRead sends the mark-read-on-open job without holding the response
// open. A submit or job failure is logged and never turns the read into an
// error (018, plan §2.3). It runs on a background context so a cancelled
// request still lets the worker apply the cache write it already began.
func (s *server) submitMarkRead(user store.User, authed auth.Authenticated, ids []int64) {
	j := worker.NewMarkReadJob(ids)
	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, authed))
	}

	go func() {
		if _, err := s.deps.Workers.Submit(context.Background(), user.ID, j, ensure); err != nil {
			s.apiLogger().Warn("api: mark read submit failed", "error", err)
		}
	}()
}

// snippetlessMessages returns the canonical ids of messages with no snippet.
func snippetlessMessages(msgs []store.DetailMessage) []int64 {
	var out []int64

	for _, m := range msgs {
		if m.Snippet == "" {
			out = append(out, m.ID)
		}
	}

	return out
}

// unreadIDs returns the canonical ids of the conversation's unread messages.
func unreadIDs(msgs []store.DetailMessage) []int64 {
	out := make([]int64, 0, len(msgs))

	for _, m := range msgs {
		if m.Unread {
			out = append(out, m.ID)
		}
	}

	return out
}

// detailToJSON maps a store detail onto the wire shape.
func detailToJSON(d store.ThreadDetail) threadDetailResponse {
	folders := make([]threadFolderJSON, 0, len(d.Folders))
	for _, f := range d.Folders {
		folders = append(folders, threadFolderJSON{ID: f.ID, Name: f.Name, Role: f.Role})
	}

	messages := make([]detailMessageJSON, 0, len(d.Messages))
	for _, m := range d.Messages {
		messages = append(messages, detailMessageToJSON(m))
	}

	return threadDetailResponse{
		Key:           d.Key,
		Subject:       d.Subject,
		Folders:       folders,
		Messages:      messages,
		Unread:        d.Unread,
		Starred:       d.Starred,
		HasAttachment: d.HasAttachment,
	}
}

// detailMessageToJSON maps one detail message onto the wire shape.
func detailMessageToJSON(m store.DetailMessage) detailMessageJSON {
	to := make([]threadParticipant, 0, len(m.To))
	for _, p := range m.To {
		to = append(to, threadParticipant{Name: p.Name, Addr: p.Addr})
	}

	cc := make([]threadParticipant, 0, len(m.Cc))
	for _, p := range m.Cc {
		cc = append(cc, threadParticipant{Name: p.Name, Addr: p.Addr})
	}

	folders := make([]threadFolderJSON, 0, len(m.Folders))
	for _, f := range m.Folders {
		folders = append(folders, threadFolderJSON{ID: f.ID, Name: f.Name, Role: f.Role})
	}

	parts := make([]detailPartJSON, 0, len(m.Parts))
	for _, p := range m.Parts {
		if !isAttachmentPart(p) {
			continue
		}

		parts = append(parts, detailPartJSON{
			Part: p.Part, Filename: p.Filename, ContentType: p.ContentType,
			Size: p.Size, ContentID: p.ContentID, Inline: p.Inline,
		})
	}

	return detailMessageJSON{
		ID:            m.ID,
		From:          threadParticipant{Name: m.From.Name, Addr: m.From.Addr},
		To:            to,
		Cc:            cc,
		ReplyTo:       m.ReplyTo,
		MessageID:     m.MessageID,
		InReplyTo:     m.InReplyTo,
		References:    m.References,
		Subject:       m.Subject,
		Snippet:       m.Snippet,
		Date:          formatTime(m.Date),
		Folders:       folders,
		Unread:        m.Unread,
		Starred:       m.Starred,
		HasAttachment: m.HasAttachment,
		Parts:         parts,
	}
}

// isAttachmentPart reports whether a stored part belongs in the detail API's
// attachment list. It re-checks here, as well as at ingest, so mail cached by
// older versions does not keep exposing body sections and multipart containers.
func isAttachmentPart(p store.Part) bool {
	// cid:-referenced inline parts belong to the HTML body, not to the
	// attachment list. Other inline parts (for example a real inline image
	// with no Content-ID) stay listable so the user can save them.
	if p.Inline && p.ContentID != "" {
		return false
	}

	contentType := strings.ToLower(strings.TrimSpace(p.ContentType))
	if semicolon := strings.IndexByte(contentType, ';'); semicolon >= 0 {
		contentType = strings.TrimSpace(contentType[:semicolon])
	}

	if strings.HasPrefix(contentType, "multipart/") {
		return false
	}

	if strings.TrimSpace(p.Filename) == "" && (contentType == "text/plain" || contentType == "text/html") {
		return false
	}

	return true
}
