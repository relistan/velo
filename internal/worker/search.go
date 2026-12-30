package worker

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"time"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/search"
	"velo/internal/store"
	"velo/internal/thread"
)

// This file is search's server pass (SPEC §11.2): UID SEARCH per folder in
// scope, matched to cached headers, with no bodies downloaded. The matching row
// ids are held in memory for the api to combine with its local query.
//
// The pass writes nothing itself, so it runs on the caller's goroutine over a
// part connection, and an open never waits behind it. Hits the cache has never
// seen are the one write: their headers are ingested by the loop, a chunk at a
// time (JobSearchIngest), so user jobs queue between chunks.
//
// There is one pass per user: the same query joins the running pass and a
// different one supersedes it. Only a pass that searched its whole scope stores
// its set and publishes `search_more`; a failed, superseded or capped pass
// leaves the previous set alone.

const (
	// searchPassHitCap bounds the unseen hits one pass ingests.
	searchPassHitCap = 500
	// searchFetchChunk is how many unseen hits one ingest job takes.
	searchFetchChunk = 50
	// searchHeldSets is how many queries' server answers a worker keeps.
	searchHeldSets = 8
)

// searchState is the held server answers and the running pass. Passes run off
// the loop, so it has its own mutex.
type searchState struct {
	mu sync.Mutex
	// held is oldest first. A stored set is never modified.
	held    []heldSearch
	running *searchRun
}

type heldSearch struct {
	query string
	ids   []int64
}

type searchRun struct {
	query string
	// superseded is checked between commands, rather than cancelling a context,
	// so a command in flight finishes and its connection stays usable.
	superseded atomic.Bool
	// done is closed once result is set.
	done   chan struct{}
	result JobResult
}

// start returns the running pass for query, or registers a new one, superseding
// any pass for another query.
func (s *searchState) start(query string) (run *searchRun, joined bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running != nil {
		if s.running.query == query {
			return s.running, true
		}

		s.running.superseded.Store(true)
	}

	s.running = &searchRun{query: query, done: make(chan struct{})}

	return s.running, false
}

// finish releases run.
func (s *searchState) finish(run *searchRun) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if s.running == run {
		s.running = nil
	}
}

// store keeps run's answer. merged reports that it differs from the one held
// before (or none was held); ok is false for a superseded pass.
func (s *searchState) store(run *searchRun, ids []int64) (merged, ok bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if run.superseded.Load() {
		return false, false
	}

	slices.Sort(ids)
	ids = slices.Compact(ids)

	merged = true

	if i := s.index(run.query); i >= 0 {
		merged = !slices.Equal(s.held[i].ids, ids)
		s.held = slices.Delete(s.held, i, i+1)
	}

	s.held = append(s.held, heldSearch{query: run.query, ids: ids})
	if len(s.held) > searchHeldSets {
		s.held = slices.Delete(s.held, 0, 1)
	}

	return merged, true
}

// hits returns the held answer for query.
func (s *searchState) hits(query string) ([]int64, bool) {
	s.mu.Lock()
	defer s.mu.Unlock()

	if i := s.index(query); i >= 0 {
		return s.held[i].ids, true
	}

	return nil, false
}

func (s *searchState) index(query string) int {
	return slices.IndexFunc(s.held, func(h heldSearch) bool { return h.query == query })
}

// SearchHits returns the cache row ids the server matched for query, as typed.
// ok is false when no pass has answered it since the worker started.
func (m *Manager) SearchHits(userID int64, query string) ([]int64, bool) {
	w := m.liveWorker(userID)
	if w == nil {
		return nil, false
	}

	return w.search.hits(query)
}

// runSearch runs a search job on the caller's goroutine, like a part fetch: it
// counts as activity and is joined before the cache closes.
func (w *worker) runSearch(ctx context.Context, j *Job) (JobResult, error) {
	if !w.beginPart() {
		return JobResult{}, errWorkerStopped
	}

	defer w.endPart()

	run, joined := w.search.start(j.SearchQuery)
	if joined {
		select {
		case <-run.done:
		case <-ctx.Done():
			return JobResult{}, ctx.Err()
		}
	} else {
		w.runSearchPass(ctx, run)
	}

	if err := ctx.Err(); err != nil {
		return JobResult{}, err
	}

	if run.result.Err != nil && w.ctx.Err() != nil {
		return JobResult{}, ErrNoWorker
	}

	return run.result, nil
}

// runSearchPass runs the registered pass and releases whoever joined it.
func (w *worker) runSearchPass(ctx context.Context, run *searchRun) {
	defer close(run.done)
	defer w.search.finish(run)

	// The pass ends when the caller gives up or the worker is cancelled.
	pctx, cancel := context.WithCancel(ctx)
	defer cancel()

	stop := context.AfterFunc(w.ctx, cancel)
	defer stop()

	run.result = w.searchPass(pctx, run)
}

// searchPass asks the server which messages match and publishes `search_more`
// once every folder in scope has answered. A refused plan is not an error: the
// query has no sound server translation, so the cached rows are the answer.
func (w *worker) searchPass(ctx context.Context, run *searchRun) JobResult {
	q := search.Parse(run.query, search.Options{Now: w.cfg.Clock.Now(), Location: time.UTC})
	plan := q.IMAP()

	if !plan.ServerPass || !q.HasTextTerm() {
		return JobResult{}
	}

	criteria := toIMAPCriteria(plan.Criteria)

	folders, err := w.searchFolders(ctx, plan.Scope)
	if err != nil {
		return JobResult{Err: fmt.Errorf("worker: search folders: %w", err)}
	}

	unseen := capOrDefault(w.searchHits, searchPassHitCap)

	var hits []int64

	for _, folder := range folders {
		if run.superseded.Load() {
			return JobResult{}
		}

		found, err := w.searchUIDs(ctx, run, folder, criteria)
		if err != nil {
			return JobResult{Err: classifyFolderError(err)}
		}

		rows, err := w.cache.RowIDsByUIDs(ctx, folder.ID, found)
		if err != nil {
			return JobResult{Err: err}
		}

		var missing []uint32

		for _, uid := range found {
			if id, ok := rows[uid]; ok {
				hits = append(hits, id)
			} else {
				missing = append(missing, uid)
			}
		}

		capped := len(missing) > unseen
		if capped {
			missing = missing[:unseen]
		}

		unseen -= len(missing)

		for chunk := range slices.Chunk(missing, searchFetchChunk) {
			if run.superseded.Load() {
				return JobResult{}
			}

			ids, err := w.ingestOnLoop(ctx, folder.ID, chunk)
			if err != nil {
				return JobResult{Err: err}
			}

			hits = append(hits, ids...)
		}

		// A capped pass has not finished its scope, so it claims nothing; a later
		// one finds these hits cached and reaches further.
		if capped {
			return JobResult{}
		}
	}

	if merged, ok := w.search.store(run, hits); ok {
		w.publish(events.Event{
			Name: events.NameSearchMore,
			Data: events.SearchMore{Query: run.query, Merged: merged},
		})
	}

	return JobResult{}
}

// capOrDefault returns v, or def when v is unset, so a zero-valued worker (a
// test constructing one directly) still passes with the production caps.
func capOrDefault(v, def int) int {
	if v <= 0 {
		return def
	}

	return v
}

// searchUIDs runs the criteria in one folder on a part connection, held for
// this folder only. A folder the server refuses has no hits: no pass could ever
// search it, so it must not keep the scope unfinished.
func (w *worker) searchUIDs(
	ctx context.Context, run *searchRun, folder store.CachedFolder, criteria *imapc.SearchCriteria,
) ([]uint32, error) {
	var found []uint32

	err := w.withPartConn(ctx, func(sess imapc.Session) error {
		if _, err := sess.Select(ctx, folder.Name, nil); err != nil {
			return w.skipRefused(err)
		}

		if run.superseded.Load() {
			return nil
		}

		set, err := sess.Search(ctx, criteria)
		if err != nil {
			return w.skipRefused(err)
		}

		// A dynamic set ("*") cannot be enumerated, and UID SEARCH returns none.
		nums, _ := set.Nums()
		for _, uid := range nums {
			found = append(found, uint32(uid))
		}

		return nil
	})

	return found, err
}

// skipRefused swallows the server's refusal of one folder.
func (w *worker) skipRefused(err error) error {
	if errors.Is(err, imapc.ErrFolderNotFound) || errors.Is(err, imapc.ErrServerRefused) {
		w.log.Warn("worker: search folder skipped", "user_hash", w.hash)

		return nil
	}

	return err
}

// ingestOnLoop has the loop ingest one chunk of unseen hits. It waits on ctx as
// well as the reply, because a stopping loop joins this goroutine and will never
// answer.
func (w *worker) ingestOnLoop(ctx context.Context, folderID int64, uids []uint32) ([]int64, error) {
	j := newJob(JobSearchIngest)
	j.ID = folderID
	j.UIDs = uids

	// An abandoned pass queues nothing, even with room in the queue.
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	if err := w.enqueue(ctx, j); err != nil {
		return nil, err
	}

	select {
	case res := <-j.result:
		return res.RowIDs, res.Err
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

// ingestSearchHits caches the headers of uids, on the loop, and returns their
// row ids. A sync may have cached some since the pass looked.
func (w *worker) ingestSearchHits(ctx context.Context, folderID int64, uids []uint32) JobResult {
	folder, err := w.cache.Folder(ctx, folderID)
	if errors.Is(err, store.ErrNotFound) {
		return JobResult{}
	}

	if err != nil {
		return JobResult{Err: err}
	}

	rows, err := w.cache.RowIDsByUIDs(ctx, folderID, uids)
	if err != nil {
		return JobResult{Err: err}
	}

	var (
		ids     []int64
		missing []imapc.UID
	)

	for _, uid := range uids {
		if id, ok := rows[uid]; ok {
			ids = append(ids, id)
		} else {
			missing = append(missing, imapc.UID(uid))
		}
	}

	if len(missing) == 0 {
		return JobResult{RowIDs: ids}
	}

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		if _, err := sess.Select(ctx, folder.Name, nil); err != nil {
			return w.skipRefused(err)
		}

		msgs, err := sess.Fetch(ctx, imapc.UIDs(missing...), headerFetchOptions())
		if err != nil {
			return w.skipRefused(err)
		}

		idx := newStoreIndex(ctx, w.cache)
		now := w.cfg.Clock.Now()

		for _, msg := range msgs {
			h := headerFromMessage(msg)

			a := thread.Assign(h, idx, now)
			if err := idx.Err(); err != nil {
				return err
			}

			current := cachedMessageFrom(folder, msg, h, a)
			parts, hasAttachment := partsFromBody(msg.Body)
			current.HasAttachment = hasAttachment

			id, _, err := w.ingestAssignment(ctx, current, a, parts, now)
			if err != nil {
				return err
			}

			ids = append(ids, id)
		}

		return nil
	})
	if err != nil {
		return JobResult{Err: classifyFolderError(err)}
	}

	return JobResult{RowIDs: ids}
}

// searchFolders resolves the plan's scope to cached folders. The default scope
// is all mail minus junk and trash, matching the local default (SPEC §11.1);
// named roles and labels union, and anywhere is every folder.
func (w *worker) searchFolders(ctx context.Context, scope search.ScopeSpec) ([]store.CachedFolder, error) {
	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return nil, err
	}

	wantRoles := make(map[string]struct{}, len(scope.Roles))
	for _, r := range scope.Roles {
		wantRoles[r] = struct{}{}
	}

	wantLabels := make(map[string]struct{}, len(scope.Labels))
	for _, l := range scope.Labels {
		wantLabels[strings.ToLower(l)] = struct{}{}
	}

	selected := make([]store.CachedFolder, 0, len(folders))

	for _, f := range folders {
		switch {
		case scope.Anywhere:
			selected = append(selected, f)
		case len(wantRoles) > 0 || len(wantLabels) > 0:
			if f.Role != nil {
				if _, ok := wantRoles[*f.Role]; ok {
					selected = append(selected, f)

					continue
				}
			}

			if _, ok := wantLabels[strings.ToLower(f.Name)]; ok {
				selected = append(selected, f)
			}
		case scope.Default:
			if !roleIs(f.Role, store.RoleJunk) && !roleIs(f.Role, store.RoleTrash) {
				selected = append(selected, f)
			}
		}
	}

	return selected, nil
}

// toIMAPCriteria adapts 028's criteria onto imapc's without a shared type.
func toIMAPCriteria(c search.Criteria) *imapc.SearchCriteria {
	out := &imapc.SearchCriteria{
		Text:    append([]string(nil), c.Text...),
		Body:    append([]string(nil), c.Body...),
		Since:   c.Since,
		Before:  c.Before,
		Larger:  c.Larger,
		Smaller: c.Smaller,
	}

	for _, h := range c.Header {
		out.Header = append(out.Header, imapc.HeaderField{Key: h.Key, Value: h.Value})
	}

	for _, f := range c.Flags {
		out.Flags = append(out.Flags, imapc.Flag(f))
	}

	for _, f := range c.NotFlags {
		out.NotFlags = append(out.NotFlags, imapc.Flag(f))
	}

	for _, n := range c.Not {
		out.Not = append(out.Not, *toIMAPCriteria(n))
	}

	for _, or := range c.Or {
		out.Or = append(out.Or, [2]imapc.SearchCriteria{
			*toIMAPCriteria(or[0]), *toIMAPCriteria(or[1]),
		})
	}

	return out
}
