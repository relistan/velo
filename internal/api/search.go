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
// fire-and-forget submission of the worker's server pass that fills the cache
// for mail local search cannot see yet.
//
// The local answer never waits for the pass. It returns the cached rows at once
// and says `searching` while a pass runs, so the SPA can show "Searching older
// mail…" and merge the `search_more` event (030). A blank query is refused here,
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

// submitSearchPass prepares the worker's server pass for q without holding the
// response open (029 plan §2.2), and reports whether one will be submitted. A
// pass runs whenever the plan is sound and the query carries a text-ish term:
// backfill completeness is not locally provable, so a wrong "nothing to do"
// would break §11.2's completeness promise. The returned launch function submits
// the job; the caller invokes it after writing the HTTP answer so a fast pass
// cannot publish `search_more` before the SPA receives the `searching` answer.
// A submit failure is logged and the cached rows remain the safe stale result.
func (s *server) submitSearchPass(user store.User, sess authResult, q *search.Query) (bool, func()) {
	plan := q.IMAP()
	if !plan.ServerPass || !q.HasTextTerm() {
		return false, nil
	}

	j := worker.NewSearchJob(q.Input())

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	launch := func() {
		go func() {
			if _, err := s.deps.Workers.Submit(context.Background(), user.ID, j, ensure); err != nil {
				s.apiLogger().Warn("api: search pass submit failed", "error", err)
			}
		}()
	}

	return true, launch
}
