package api

import (
	"net/http"

	"velo/internal/store"
)

// This file serves recipient autocomplete (026, SPEC §12.5, §14.2): GET
// /api/contacts?q=. It is a straight read of the user's cache — received
// addresses were filtered at ingest and the ranking is bounded — so it never
// dials a mail server and needs no worker.

// contactJSON is one autocomplete result on the wire.
type contactJSON struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

// contactsResponse is the GET /api/contacts answer: up to ten ranked matches.
type contactsResponse struct {
	Contacts []contactJSON `json:"contacts"`
}

// serveContacts answers GET /api/contacts?q= (026). An empty query is an empty
// list; a user with no cache yet is the existing 503 syncing.
func (s *server) serveContacts(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	_, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	q := r.URL.Query().Get("q")
	if q == "" {
		writeJSON(w, s.apiLogger(), http.StatusOK, contactsResponse{Contacts: []contactJSON{}})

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

	contacts, err := c.Contacts(r.Context(), q, s.deps.Clock.Now(), store.ContactLimit)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	out := make([]contactJSON, 0, len(contacts))
	for _, ct := range contacts {
		out = append(out, contactJSON{Name: ct.Name, Addr: ct.Addr})
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, contactsResponse{Contacts: out})
}
