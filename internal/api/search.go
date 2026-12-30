package api

import (
	"context"
	"net/http"
	"time"

	"velo/internal/search"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the search edge (029, SPEC §11.2): view=search on GET
// /api/threads, the cached predicate compiled from 028's tree, and the
// fire-and-forget submission of the worker's server pass, which asks the mail
// server for what the cache cannot answer.
//
// The local answer never waits for the pass. With no server answer held yet it
// returns the cached rows and says `searching`, so the SPA can show "Searching
// older mail…" and refetch on `search_more` (030). With one held, the rows
// include it and the pass refreshes quietly. A blank query is refused here,
// before the cache is opened, so a stray view=search costs nothing.

// searchOptions resolves the injected clock and calendar zone a query's relative
// dates and absolute days parse against. There is no ambient time: the API's
// clock is the only source (TESTING §3.1).
func (s *server) searchOptions() search.Options {
	return search.Options{Now: s.deps.Clock.Now(), Location: time.UTC}
}

// searchView parses q and fills view with the compiled predicate, writing the
// 400 invalid_request envelope for an absent or blank q (029 plan §2.6).
func (s *server) searchView(w http.ResponseWriter, r *http.Request, view *store.View) (*search.Query, bool) {
	raw := r.URL.Query().Get("q")
	if raw == "" {
		s.writeInvalidRequest(w, "Enter something to search for.")

		return nil, false
	}

	q := search.Parse(raw, s.searchOptions())

	clause := q.SQL()
	view.Search = &store.SearchPredicate{SQL: clause.SQL, Args: clause.Args}
	view.LiftJunkTrash = q.LiftsJunkTrash()

	return q, true
}

// applyLabelLift lifts the display exclusion when a positive `label:` (or
// `in:<folder-name>`) scope names a cached folder whose role is junk or trash
// (029 review B2). `label:` means the same as the folder views (SPEC §11.1), so
// a search narrowed to the Junk folder must show its rows, not answer a nonzero
// total with an empty page. The role lookup needs the cache, so it happens here
// and not in the pure parser.
func (s *server) applyLabelLift(ctx context.Context, c *store.Cache, view *store.View, q *search.Query) error {
	if view.LiftJunkTrash {
		return nil
	}

	reach, err := c.LabelsReachJunkTrash(ctx, q.ScopeLabels())
	if err != nil {
		return err
	}

	if reach {
		view.LiftJunkTrash = true
	}

	return nil
}

// useServer reports whether q needs the server pass, and whether a server
// answer is already held, in which case view's predicate is widened to include
// it. A query of header terms needs no server once every header is cached.
func (s *server) useServer(
	ctx context.Context, c *store.Cache, userID int64, view *store.View, q *search.Query,
) (needed, held bool, err error) {
	if !q.IMAP().ServerPass || !q.HasTextTerm() {
		return false, false, nil
	}

	if q.CacheCanAnswer() {
		complete, err := c.BackfillComplete(ctx)
		if err != nil || complete {
			return false, false, err
		}
	}

	hits, held := s.deps.Workers.SearchHits(userID, q.Input())
	if held {
		clause := q.SQLWithHits(hits)
		view.Search = &store.SearchPredicate{SQL: clause.SQL, Args: clause.Args}
	}

	return true, held, nil
}

// submitSearchPass prepares the worker's server pass for q without holding the
// response open (029 plan §2.2). The returned launch function submits the job;
// the caller invokes it after writing the HTTP answer so a fast pass cannot
// publish `search_more` before the SPA receives the `searching` answer. A submit
// failure is logged and the cached rows remain the safe stale result.
func (s *server) submitSearchPass(user store.User, sess authResult, q *search.Query) func() {
	j := worker.NewSearchJob(q.Input())

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	return func() {
		go func() {
			if _, err := s.deps.Workers.Submit(context.Background(), user.ID, j, ensure); err != nil {
				s.apiLogger().Warn("api: search pass submit failed", "error", err)
			}
		}()
	}
}
