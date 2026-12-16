package api

import (
	"net/http"
)

// serveCacheRoute dispatches DELETE on /api/cache (031, SPEC §9.5).
func (s *server) serveCacheRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodDelete {
		s.writeMethodNotAllowed(w, r, http.MethodDelete)

		return
	}

	s.serveProtectedAPI(w, r, http.HandlerFunc(s.deleteCache))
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
