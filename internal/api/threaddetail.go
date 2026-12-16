package api

import (
	"context"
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
		s.writeStoreError(w, r, err)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, detailToJSON(detail))

	unread := unreadIDs(detail.Messages)
	if len(unread) > 0 {
		s.submitMarkRead(user, sess.auth, unread)
	}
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
