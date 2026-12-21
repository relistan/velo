package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"time"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/search"
	"velo/internal/store"
	"velo/internal/thread"
)

// This file is search's server pass (029, SPEC §11.2): the local FTS/SQL query
// answers from what the cache holds, and this pass reaches the mail the cache
// has never seen. It is off the request path (the api returns the cached page
// and says `searching`), runs on the foreground lane, and publishes
// `search_more` with the query as typed so the SPA can refetch.
//
// # What a pass does
//
// One folder at a time on the foreground lane: SELECT, UID SEARCH with the
// criteria 028 translated, then for the hits the local query cannot already
// match, fetch the header and the text so it can, ingest an unseen header
// through the one atomic ingest primitive (threading, refs, counters) and store
// the text with the snippet (decision 3). Only then does the hit become a local
// row; the next local search returns it, threaded and de-duplicated, and the
// SPA's `search_more` refetch shows it. The pass is the source of §11.2's
// completeness promise, so a hit is never left with text the local query cannot
// see.
//
// "Cannot already match" covers the ways a cached row can still be unsearchable
// (029 review B3/B6). Sync caches headers only, so the common hit is a row the
// cache already knows (no bodies text) whose body holds the only match: it is
// *not* "unknown", yet the local query cannot see it, so it must get its text
// stored without re-ingesting the row. Opening a message is the other way — it
// caches the raw bytes but leaves the extracted text unset — so the same rule
// (no searchable text, whatever body_state says) makes it a target too. And a
// hit whose text does not fit the pass's remaining text budget is left
// untouched, so a later pass (with a fresh budget) still finds it; only a text
// larger than a whole pass budget is stored anyway, because it can never fit.
//
// # Failure policy
//
// A folder the server refuses to SELECT is skipped, so one odd folder does not
// cost the user the rest of the pass. A transport failure ends the pass with the
// classified error, which drops the SPA's notice (a pass that cannot finish must
// not claim it will). The cache writes are the ingest primitive and the store's
// text write, so a half-written row is impossible (P1/P4).
//
// # Completeness
//
// `search_more` is the `searching` notice's drop signal (SPEC §11.2/§14.3): the
// SPA stops saying "Searching older mail…" and treats the results as complete for
// the query's scope. A pass that stopped at a cap (searchPassHitCap, or a text
// budget spent) has *not* finished the scope, so it must not claim completeness
// (029 review B9): it publishes nothing, leaving the notice up rather than
// declaring a truncated page final. A pass with nothing left to do still
// finished its scope, so it publishes too, but with `merged` false — the third
// face of the same defect: 030 refetches on `search_more`, the refetch submits
// another pass, and a no-op pass that asked for another refetch would re-arm
// forever. Only a pass that actually merged hits says `merged` true and gets a
// refetch, which makes the SPA's refetch converge, while a no-op pass just ends
// the notice (a repeated query would otherwise keep it up to the SPA deadline).
//
// A folder the server refuses to read is the exception, and is not a truncation:
// no pass can ever search it, so treating it as "more to come" would leave the
// notice up for good. It is skipped, logged and the pass still finishes.
//
// The notice's *lifetime* is 030's to own: a complete pass publishes
// `search_more`, a failed pass drops the notice with its classified error, and a
// pass a cap truncated stays silent, leaving 030 a client-side timeout as the
// last resort (the non-blocking contract the review recorded next to B9). This
// item only fixes what a pass may *claim*, not how the SPA ends the notice.

// Per-pass caps. They bound the foreground lane's occupation and the disk a pass
// can spend on text, so a broad query against a huge mailbox cannot starve
// interactive work or fill the cache (029 plan §2, open question settled here).
const (
	// searchPassHitCap bounds the hits ingested per pass; a query matching more
	// stops there, and the next pass (or the query's own scope) narrows it.
	searchPassHitCap = 500
	// searchPassTextBytes bounds the text a whole pass stores, so a broad query
	// cannot fill the cache in one run. A single hit larger than the whole budget
	// is still stored whole (see ingestSearchHits): a per-message cap that cut
	// the matched term out would hide the hit for good.
	searchPassTextBytes = 8 << 20
	// searchFetchChunk is how many unknown UIDs one FETCH asks for, so a server
	// returning thousands of hits is read in bounded batches.
	searchFetchChunk = 50
	// maxSnippetRunes bounds the stored snippet.
	maxSnippetRunes = 200
)

// runSearchPass turns one query into the per-folder server pass and publishes
// `search_more` when it finishes (029). A refused plan is not an error: it means
// the query has no sound server translation, so the cached rows are the answer.
// Re-parsing here keeps parsing in one package (plan §2.1).
func (w *worker) runSearchPass(ctx context.Context, query string) JobResult {
	q := search.Parse(query, search.Options{Now: w.cfg.Clock.Now(), Location: time.UTC})
	plan := q.IMAP()

	if !plan.ServerPass || !q.HasTextTerm() {
		return JobResult{}
	}

	criteria := toIMAPCriteria(plan.Criteria)

	folders, err := w.searchFolders(ctx, plan.Scope)
	if err != nil {
		return JobResult{Err: fmt.Errorf("worker: search folders: %w", err)}
	}

	budget := searchPassBudget{
		hits:      capOrDefault(w.searchHits, searchPassHitCap),
		textBytes: capOrDefault(w.searchTextBytes, searchPassTextBytes),
	}
	budget.textTotal = budget.textBytes

	for _, folder := range folders {
		if budget.exhausted() {
			// A cap was spent before this folder was scanned, so the scope is not
			// finished (B9).
			budget.incomplete = true

			break
		}

		if err := ctx.Err(); err != nil {
			return JobResult{Err: err}
		}

		if err := w.searchFolder(ctx, folder, criteria, &budget); err != nil {
			return JobResult{Err: classifyFolderError(err)}
		}
	}

	// Only a pass that finished its scope may claim completeness (B9). A spent
	// cap, or a hit whose text could not be decoded, means more of the scope is
	// unseen, so publishing `search_more` here would tell the SPA a truncated page
	// is final — and, once 030 refetches on it, re-arm a pass that truncates again
	// (a refetch loop). A pass that finished with nothing to merge does claim it,
	// but says so with Merged false: the SPA drops its notice without refetching,
	// so the refetch that submits another pass cannot re-arm a loop, and a
	// repeated query whose text is already cached does not leave "Searching older
	// mail…" up until the SPA's deadline.
	if budget.incomplete {
		return JobResult{}
	}

	w.publish(events.Event{
		Name: events.NameSearchMore,
		Data: events.SearchMore{Query: q.Input(), Merged: budget.didWork},
	})

	return JobResult{}
}

// searchPassBudget tracks a pass's remaining hits and text bytes, and the total
// text budget it started from (so a single hit bigger than the whole budget can
// be told apart from one a later pass could still fit). incomplete records that
// some of the scope was left unseen or unmergeable — a cap stopped the pass, or a
// hit's text could not be decoded so it stays a target — because a pass that
// cannot see the whole scope must not claim completeness. didWork records that at
// least one target was handled. `search_more` is published only when the pass
// finished its scope (029 review B9), and carries didWork as `merged`.
type searchPassBudget struct {
	hits       int
	textBytes  int
	textTotal  int
	incomplete bool
	didWork    bool
}

// capOrDefault returns v, or def when v is unset, so a zero-valued worker (a
// test constructing one directly) still passes with the production caps.
func capOrDefault(v, def int) int {
	if v <= 0 {
		return def
	}

	return v
}

// exhausted reports whether either cap is spent.
func (b *searchPassBudget) exhausted() bool { return b.hits <= 0 || b.textBytes <= 0 }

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

// searchFolder runs the criteria in one folder: SELECT, UID SEARCH, then fetch
// and ingest the unknown hits in bounded chunks. A folder the server refuses is
// skipped (nil), a transport failure is returned.
func (w *worker) searchFolder(
	ctx context.Context, folder store.CachedFolder, criteria *imapc.SearchCriteria, budget *searchPassBudget,
) error {
	return w.withForeground(ctx, func(sess imapc.Session) error {
		if _, err := sess.Select(ctx, folder.Name, nil); err != nil {
			if errors.Is(err, imapc.ErrFolderNotFound) || errors.Is(err, imapc.ErrServerRefused) {
				w.log.Warn("worker: search folder skipped", "user_hash", w.hash)

				return nil
			}

			return err
		}

		found, err := sess.Search(ctx, criteria)
		if err != nil {
			if errors.Is(err, imapc.ErrFolderNotFound) || errors.Is(err, imapc.ErrServerRefused) {
				w.log.Warn("worker: search refused", "user_hash", w.hash)

				return nil
			}

			return err
		}

		cached, err := w.cache.CachedUIDSet(ctx, folder.ID)
		if err != nil {
			return err
		}

		// Hits cached but still without searchable text: sync stores headers
		// only, and an open stores raw bytes with no extracted text, so these are
		// the common cases and need their text stored, not a re-ingest (B3/B6).
		missing, err := w.cache.CachedMissingText(ctx, folder.ID)
		if err != nil {
			return err
		}

		targets := searchTargets(found, cached, missing)
		if len(targets) == 0 {
			return nil
		}

		idx := newStoreIndex(ctx, w.cache)
		now := w.cfg.Clock.Now()

		for start := 0; start < len(targets); start += searchFetchChunk {
			if budget.exhausted() {
				// A cap was spent with targets still unprocessed, so the scope is not
				// finished; the remaining hits wait for a later pass (B9).
				budget.incomplete = true

				break
			}

			end := min(start+searchFetchChunk, len(targets))

			if err := w.ingestSearchHits(ctx, sess, folder, idx, targets[start:end], now, budget); err != nil {
				return err
			}
		}

		return nil
	})
}

// searchTarget is one hit the pass must make searchable. rowID is non-zero when
// the row is already cached and only its text is missing; such a hit is never
// re-ingested or re-threaded (B3).
type searchTarget struct {
	uid   imapc.UID
	rowID int64
}

// searchTargets returns the hits that need work, in search order: the UIDs the
// cache has never seen (rowID 0, to be ingested) plus the UIDs cached without
// searchable text (rowID set, text only). Every other hit already matches
// locally.
func searchTargets(found imapc.UIDSet, cached map[uint32]struct{}, missing map[uint32]int64) []searchTarget {
	nums, ok := found.Nums()
	if !ok {
		// A dynamic set ("*") cannot be enumerated; nothing sound to ingest.
		return nil
	}

	out := make([]searchTarget, 0, len(nums))

	for _, uid := range nums {
		if rowID, unsearched := missing[uint32(uid)]; unsearched {
			out = append(out, searchTarget{uid: uid, rowID: rowID})

			continue
		}

		if _, have := cached[uint32(uid)]; !have {
			out = append(out, searchTarget{uid: uid})
		}
	}

	return out
}

// ingestSearchHits fetches one chunk of targets with their headers and full
// bodies, then makes each searchable: an unseen hit is ingested as a cached
// header plus stored text, a cached hit without text (a sync header, or a row an
// open cached raw bytes for) only gets its text. The body is fetched in the same
// call so the local query matches the hit afterwards (decision 3).
//
// The whole extracted text is stored, never a truncation: cutting a hit's text
// could drop the term IMAP matched past the cut, and a stored-but-truncated text
// looks searched, so the hit would be hidden for good (029 review B7). The disk
// cap (body_disk_mb/EvictBodies) bounds total size instead. A text that does not
// fit the pass's remaining budget is left untouched — an unseen hit stays
// unknown, a cached one stays unsearched — so the next pass (with a fresh
// budget) still finds it; the one exception is a text bigger than a whole fresh
// pass budget, which no later pass could ever fit, so it is stored whole and
// ends the pass (B4). A hit that yields no text part at all is marked checked
// (an empty bodies text) so the next pass does not re-fetch it: its IMAP match
// came from its header terms, which are already indexed.
func (w *worker) ingestSearchHits(
	ctx context.Context, sess imapc.Session, folder store.CachedFolder, idx *storeIndex,
	targets []searchTarget, now time.Time, budget *searchPassBudget,
) error {
	uids := make([]imapc.UID, len(targets))
	byUID := make(map[uint32]searchTarget, len(targets))

	for i, t := range targets {
		uids[i] = t.uid
		byUID[uint32(t.uid)] = t
	}

	opts := headerFetchOptions()
	opts.Body = true

	msgs, err := sess.Fetch(ctx, imapc.UIDs(uids...), opts)
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) {
			return nil
		}

		return err
	}

	for _, msg := range msgs {
		if budget.hits <= 0 {
			// The hit cap stopped the pass with this hit (and anything after it)
			// unhandled, so the pass did not finish the scope (B9).
			budget.incomplete = true

			return nil
		}

		target, ok := byUID[uint32(msg.UID)]
		if !ok {
			continue
		}

		extracted := searchableText(msg.BodyBytes)
		text, extraction := extracted.Text, extracted.Extraction

		// The snippet comes from the part a reader would see, so indexing the union
		// of every text part does not change what a row previews (029 review B10).
		snippet := snippetOf(extracted.Preview)
		if snippet == "" {
			snippet = snippetOf(text)
		}

		// Decide whether the pass can store this hit's whole text before writing
		// anything, so a hit is never ingested headers-only or with a text the
		// local query cannot match (B4/B7). Oversizes the whole pass budget cannot
		// wait for a later pass that would still not fit it, so it is stored whole
		// and the pass stops after it.
		oversize := len(text) > budget.textTotal
		if len(text) > budget.textBytes && !oversize {
			budget.textBytes = 0
			// The text budget could not fit this hit's whole text, so it is left
			// for a later pass; the pass stopped short of finishing the scope (B9).
			budget.incomplete = true

			return nil
		}

		if oversize {
			budget.textBytes = 0
			// This hit's text is bigger than a whole fresh pass budget, so no later
			// pass could fit it either; it is stored whole and handled like any
			// other hit. The budget is now spent, which ends the pass after it.
		} else {
			budget.textBytes -= len(text)
		}

		id := target.rowID
		if target.rowID == 0 {
			h := headerFromMessage(msg)

			a := thread.Assign(h, idx, now)
			if err := idx.Err(); err != nil {
				return err
			}

			current := cachedMessageFrom(folder, msg, h, a)
			parts, hasAttachment := partsFromBody(msg.Body)
			current.HasAttachment = hasAttachment
			current.Snippet = snippet

			var ierr error

			id, _, ierr = w.ingestAssignment(ctx, current, a, parts, now)
			if ierr != nil {
				return ierr
			}
		}

		// Every processed hit spends a hit, with or without text: the cap bounds
		// the rows a pass writes and the work it does, and IMAP TEXT matches the
		// headers too, so a subject match on an attachment-only message (no text
		// part) must count or a run of them would be unbounded (029 review B1).
		budget.hits--
		budget.didWork = true

		if text == "" {
			// No text to index. A hit that genuinely carries no text part (an
			// attachment-only message, or a text part with no text) is marked checked
			// so the pass does not re-fetch it every run, without claiming a body or
			// downgrading one (B4); its IMAP match came from its headers, already
			// indexed. A hit whose text part exists but could not be decoded stays
			// unsearched, so a later pass retries it — stamping it checked would hide a
			// message the local query cannot see for good (029 review B8).
			if extraction == textAbsent {
				if err := w.cache.MarkSearchChecked(ctx, id); err != nil {
					return err
				}
			} else {
				// The text could not be decoded, so the hit stays a target and its
				// match is not yet visible locally: the pass did not finish its
				// scope for this hit and must not claim completeness (B9).
				budget.incomplete = true
			}

			continue
		}

		if err := w.cache.PutSearchText(ctx, id, text, snippet); err != nil {
			return err
		}
	}

	return nil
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
