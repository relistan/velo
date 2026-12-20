package worker

import (
	"context"
	"errors"
	"sort"

	"velo/internal/imapc"
	"velo/internal/store"
)

// This file is §9.3 step 3 (022): resync the messages the cache already knows.
// A pass has, so far, fetched headers above the highest cached UID (step 4) and
// older windows below it (step 5); neither notices a message another client
// flagged, keyworded or expunged. resyncFolder closes that gap, on the same loop
// goroutine that owns every cache write, so a move and a resync never interleave
// (the "per-folder queue").
//
// The server-class split follows SPEC §6.4:
//
//   - CONDSTORE: one `UID FETCH 1:* (FLAGS) (CHANGEDSINCE <baseline>)`, where the
//     baseline is the folder's HIGHESTMODSEQ from *before* this pass's STATUS, so
//     the fetch is incremental, not cumulative.
//   - otherwise: re-fetch the flags of the newest resyncFlagWindow cached
//     messages and diff them locally.
//
// Expunges are found the same way on both, and always: a `SEARCH ALL` whose
// result is missing a cached UID proves that message gone. Cached rows are always
// a subset of the server's (we only cache what we fetched), so a partially
// backfilled folder produces no false positives.
//
// QRESYNC servers take the CONDSTORE path. The pinned go-imap library exposes
// SelectOptions{CondStore} and FetchOptions.ChangedSince but no high-level
// SELECT (QRESYNC …)/VANISHED, so a QRESYNC-aware client would buy no different
// result — only fewer round-trips. The final cache is identical (P1); raw QRESYNC
// is deferred to the interop work (036).

// resyncFlagWindow caps the plain-server flag re-fetch. SPEC §9.3 puts the
// resync bound at the newest 2,000 messages.
const resyncFlagWindow = 2000

// resyncFolder resyncs step 3 for one folder: flag/keyword changes on cached
// messages, then expunges, both by explicit row id. baseline is the folder's
// pre-pass HIGHESTMODSEQ (0 for a folder new to the cache or a plain server).
//
// A vanished/\Noselect folder (selectFolder) or a SEARCH/FETCH refusal is
// tolerated for that folder — one broken folder must not abort the whole pass —
// while any other error propagates so the loop retries with backoff.
func (w *worker) resyncFolder(ctx context.Context, sess imapc.Session, folder store.CachedFolder, baseline uint64) error {
	if _, ok, err := w.selectFolder(ctx, sess, folder); err != nil {
		return err
	} else if !ok {
		return nil
	}

	cached, err := w.cache.Messages(ctx, folder.ID)
	if err != nil {
		return err
	}

	if len(cached) == 0 {
		// Nothing to resync: a first pass or a folder new to the cache. Return
		// before the flag fetch so no pointless round-trip is issued.
		return nil
	}

	byUID := make(map[uint32]store.CachedMessage, len(cached))
	for _, m := range cached {
		byUID[m.UID] = m
	}

	if err := w.resyncFlags(ctx, sess, folder, cached, byUID, baseline); err != nil {
		return err
	}

	return w.resyncExpunges(ctx, sess, folder, byUID)
}

// resyncFlags applies a superset of flag changes to the cache. It returns nil on
// success and on a tolerated refusal, and a transport error untouched.
func (w *worker) resyncFlags(
	ctx context.Context, sess imapc.Session, folder store.CachedFolder,
	cached []store.CachedMessage, byUID map[uint32]store.CachedMessage, baseline uint64,
) error {
	caps := sess.Capabilities()

	var (
		uids imapc.UIDSet
		opts *imapc.FetchOptions
	)

	if caps.Condstore && baseline != 0 {
		// The incremental path: only messages whose MODSEQ moved since the
		// pre-pass snapshot come back.
		uids = imapc.RangeUIDs(1, 0)
		opts = &imapc.FetchOptions{Flags: true, ModSeq: true, ChangedSince: baseline}
	} else {
		// Plain path (and a CONDSTORE server's first pass, where the folder has no
		// meaningful baseline yet): re-fetch the newest window and diff locally.
		uids = imapc.UIDs(newestUIDs(cached, resyncFlagWindow)...)
		opts = &imapc.FetchOptions{Flags: true, ModSeq: caps.Condstore}
	}

	if uids.IsEmpty() {
		return nil
	}

	w.yieldSync()

	msgs, err := sess.Fetch(ctx, uids, opts)
	if err != nil {
		if isResyncSkip(err) {
			w.log.Warn("worker: resync fetch skipped", "user_hash", w.hash)

			return nil
		}

		return err
	}

	var updates []store.MessageFlags

	for _, msg := range msgs {
		row, ok := byUID[uint32(msg.UID)]
		if !ok {
			continue
		}

		if !flagsDiffer(row.Flags, row.Keywords, msg.Flags) {
			// Write only a genuine change, so a quiet poll does not churn the WAL.
			continue
		}

		system, keywords := splitFlags(msg.Flags)
		merged := append(append([]string(nil), system...), keywords...)

		updates = append(updates, store.MessageFlags{ID: row.ID, Flags: merged, ModSeq: msg.ModSeq})
	}

	if err := w.cache.ApplyMessageFlags(ctx, updates); err != nil {
		return err
	}

	if len(updates) > 0 && w.passChanges != nil {
		w.passChanges.markFolder(folder.ID)
	}

	return nil
}

// resyncExpunges drops cached rows whose UID the server no longer reports. The
// cache DropMessages path reconciles thread counts and address counters exactly
// as a folder drop does (P1).
func (w *worker) resyncExpunges(
	ctx context.Context, sess imapc.Session, folder store.CachedFolder, byUID map[uint32]store.CachedMessage,
) error {
	w.yieldSync()

	server, err := sess.Search(ctx, &imapc.SearchCriteria{})
	if err != nil {
		if isResyncSkip(err) {
			w.log.Warn("worker: resync search skipped", "user_hash", w.hash)

			return nil
		}

		return err
	}

	gone := missingUIDs(byUID, server)
	if len(gone) == 0 {
		return nil
	}

	ids := make([]int64, len(gone))
	for i, m := range gone {
		ids[i] = m.ID
	}

	if err := w.cache.DropMessages(ctx, ids); err != nil {
		return err
	}

	if w.passChanges != nil {
		w.passChanges.markFolder(folder.ID)
	}

	return nil
}

// isResyncSkip reports whether err is a per-folder refusal a resync tolerates.
func isResyncSkip(err error) bool {
	return errors.Is(err, imapc.ErrFolderNotFound) || errors.Is(err, imapc.ErrServerRefused)
}

// newestUIDs returns the ≤n highest UIDs among cached, ascending for
// determinism. n<=0 or an empty slice yields nil.
func newestUIDs(cached []store.CachedMessage, n int) []imapc.UID {
	if n <= 0 || len(cached) == 0 {
		return nil
	}

	uids := make([]imapc.UID, 0, len(cached))

	for _, m := range cached {
		if m.UID == 0 {
			continue
		}

		uids = append(uids, imapc.UID(m.UID))
	}

	if len(uids) == 0 {
		return nil
	}

	sort.Slice(uids, func(i, j int) bool { return uids[i] > uids[j] })

	if len(uids) > n {
		uids = uids[:n]
	}

	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })

	return uids
}

// flagsDiffer reports whether a fetched flag set differs from the cached
// system+keyword pair, compared as sets against splitFlags(fetched).
func flagsDiffer(cachedSystem, cachedKeywords []string, fetched []imapc.Flag) bool {
	system, keywords := splitFlags(fetched)

	return !sameFlagSet(cachedSystem, system) || !sameFlagSet(cachedKeywords, keywords)
}

// sameFlagSet compares two flag lists as multisets.
func sameFlagSet(a, b []string) bool {
	if len(a) != len(b) {
		return false
	}

	counts := make(map[string]int, len(a))

	for _, s := range a {
		counts[s]++
	}

	for _, s := range b {
		counts[s]--
		if counts[s] < 0 {
			return false
		}
	}

	for _, n := range counts {
		if n != 0 {
			return false
		}
	}

	return true
}

// missingUIDs returns the cached rows whose UID the server's search result does
// not contain, in ascending UID order for determinism.
func missingUIDs(cached map[uint32]store.CachedMessage, server imapc.UIDSet) []store.CachedMessage {
	var out []store.CachedMessage

	for uid, m := range cached {
		if server.Contains(imapc.UID(uid)) {
			continue
		}

		out = append(out, m)
	}

	sort.Slice(out, func(i, j int) bool { return out[i].UID < out[j].UID })

	return out
}
