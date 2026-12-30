package api

import (
	"net/http"
	"time"

	"velo/internal/store"
)

// serveCacheRoute dispatches GET (status) and DELETE (clear) on /api/cache
// (SPEC §9.5, §14.2).
func (s *server) serveCacheRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveCacheStatus(w, r)
	case http.MethodDelete:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.deleteCache))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead, http.MethodDelete)
	}
}

type cacheStatusResponse struct {
	CachedMessages  int               `json:"cachedMessages"`
	ServerMessages  int               `json:"serverMessages"`
	Unread          int               `json:"unread"`
	Conversations   int               `json:"conversations"`
	Contacts        int               `json:"contacts"`
	MailBytes       int64             `json:"mailBytes"`
	Bodies          int               `json:"bodies"`
	BodyBytes       int64             `json:"bodyBytes"`
	BodyLimitBytes  int64             `json:"bodyLimitBytes"`
	Attachments     int               `json:"attachments"`
	AttachmentBytes int64             `json:"attachmentBytes"`
	DiskBytes       int64             `json:"diskBytes"`
	Oldest          string            `json:"oldest,omitempty"`
	Newest          string            `json:"newest,omitempty"`
	Folders         []cacheFolderJSON `json:"folders"`
}

type cacheFolderJSON struct {
	ID       int64   `json:"id"`
	Name     string  `json:"name"`
	Role     *string `json:"role"`
	Cached   int     `json:"cached"`
	Total    int     `json:"total"`
	Complete bool    `json:"complete"`
}

// serveCacheStatus handles GET /api/cache: what Velo holds for this user against
// what the mail server last reported.
func (s *server) serveCacheStatus(w http.ResponseWriter, r *http.Request) {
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

	stats, err := c.Stats(r.Context())
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	out := cacheStatus(stats)
	out.BodyLimitBytes = s.deps.BodyDiskBytes

	writeJSON(w, s.apiLogger(), http.StatusOK, out)
}

// cacheStatus maps the store counters onto the wire, summing the folder counts.
func cacheStatus(stats store.CacheStats) cacheStatusResponse {
	out := cacheStatusResponse{
		Conversations:   stats.Conversations,
		Contacts:        stats.Contacts,
		MailBytes:       stats.MailBytes,
		Bodies:          stats.Bodies,
		BodyBytes:       stats.BodyBytes,
		Attachments:     stats.Attachments,
		AttachmentBytes: stats.AttachmentBytes,
		DiskBytes:       stats.DiskBytes,
		Folders:         make([]cacheFolderJSON, 0, len(stats.Folders)),
	}

	if !stats.Oldest.IsZero() {
		out.Oldest = stats.Oldest.Format(time.RFC3339)
	}

	if !stats.Newest.IsZero() {
		out.Newest = stats.Newest.Format(time.RFC3339)
	}

	for _, f := range stats.Folders {
		out.CachedMessages += f.Cached
		out.ServerMessages += f.Total
		out.Unread += f.Unread
		out.Folders = append(out.Folders, cacheFolderJSON{
			ID: f.ID, Name: f.Name, Role: f.Role, Cached: f.Cached, Total: f.Total, Complete: f.Complete,
		})
	}

	return out
}

// deleteCache handles DELETE /api/cache (031, SPEC §9.5): it stops the user's
// worker so no writer recreates the file mid-remove, deletes this user's cache.db
// and WAL sidecars, and leaves velo.db and uploads/ untouched. The next request's
// Ensure rebuilds the cache. A missing cache is a success (idempotent).
func (s *server) deleteCache(w http.ResponseWriter, r *http.Request) {
	_, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	// Stop joins the worker, so a delete cannot race a live writer (plan §4).
	if err := s.deps.Workers.Stop(r.Context(), user.ID); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	if err := s.deps.Accounts.Paths().RemoveUserCache(user.Key.Hash()); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	// The next authenticated request restarts the worker and rebuilds the cache
	// via Ensure; the SSE stream keeps running.
	s.deps.Workers.Touch(user.ID)

	w.WriteHeader(http.StatusNoContent)
}
