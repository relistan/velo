package worker

import (
	"context"
	"sort"

	"velo/internal/events"
	"velo/internal/store"
)

// This file is the worker's half of the §14.3 event stream (020, plan §2): after
// a sync pass the worker publishes one `counts` hint (folder totals and unread)
// and one `changed` hint (the folders and thread keys the pass touched), and
// coarse `sync` progress during a first sync. A pass that fails after it has
// already committed ingest or counter updates announces those too, so the retry
// cannot swallow them (velo-6i3). Publishing is best-effort: the hub drops on a
// full buffer and a nil Publisher is a no-op, so a slow browser can never block
// the worker (plan §3).

// passTracker accumulates the deterministic change set of one sync pass.
type passTracker struct {
	folders map[int64]struct{}
	threads map[string]struct{}
}

// newPassTracker returns an empty tracker.
func newPassTracker() *passTracker {
	return &passTracker{folders: make(map[int64]struct{}), threads: make(map[string]struct{})}
}

// markFolder records that a folder was affected by this pass.
func (t *passTracker) markFolder(id int64) {
	if id != 0 {
		t.folders[id] = struct{}{}
	}
}

// markThread records that a thread was affected by this pass.
func (t *passTracker) markThread(key string) {
	if key != "" {
		t.threads[key] = struct{}{}
	}
}

// changed reports whether the pass touched anything.
func (t *passTracker) changed() bool {
	return len(t.folders) > 0 || len(t.threads) > 0
}

// changedEvent renders the tracker as a sorted, deterministic events.Changed.
func (t *passTracker) changedEvent() events.Changed {
	folders := make([]int64, 0, len(t.folders))
	for id := range t.folders {
		folders = append(folders, id)
	}

	sort.Slice(folders, func(i, j int) bool { return folders[i] < folders[j] })

	threads := make([]string, 0, len(t.threads))
	for key := range t.threads {
		threads = append(threads, key)
	}

	sort.Strings(threads)

	return events.Changed{Folders: folders, Threads: threads}
}

// markCounterChanges adds a folder to the tracker when its total or unread
// counter moved, or when it is new, so a `changed` hint covers counter-only
// updates a pass made in syncFolders (nothing was ingested but the list is stale).
func (t *passTracker) markCounterChanges(before, after []store.CachedFolder) {
	prior := make(map[int64]store.CachedFolder, len(before))
	for _, f := range before {
		prior[f.ID] = f
	}

	for _, f := range after {
		old, ok := prior[f.ID]
		if !ok || old.Total != f.Total || old.Unread != f.Unread {
			t.markFolder(f.ID)
		}
	}
}

// publish sends one event for the worker's user, if a publisher is configured.
func (w *worker) publish(ev events.Event) {
	if w.cfg.Publisher == nil {
		return
	}

	w.cfg.Publisher.Publish(w.params.UserID, ev)
}

// publishCounts publishes the current folder totals/unread for the user. A
// cache read failure is logged and skipped: a missed counts hint only leaves a
// stale count until the next event (plan §2).
func (w *worker) publishCounts(ctx context.Context) {
	folders, err := w.cache.Folders(ctx)
	if err != nil {
		w.log.Warn("worker: publish counts", "user_hash", w.hash, "error", err)

		return
	}

	counts := events.Counts{Folders: make([]events.CountsFolder, 0, len(folders))}
	for _, f := range folders {
		counts.Folders = append(counts.Folders, events.CountsFolder{ID: f.ID, Total: f.Total, Unread: f.Unread})
	}

	w.publish(events.Event{Name: events.NameCounts, Data: counts})
}

// publishTrackerChanges announces the changes a pass tracked, but only when it
// touched something. Success always publishes counts separately; a failed pass
// uses this so a retry with no delta cannot hide changes already in the cache
// (velo-6i3).
func (w *worker) publishTrackerChanges(ctx context.Context, tracker *passTracker) {
	if !tracker.changed() {
		return
	}

	w.publishCounts(ctx)
	w.publish(events.Event{Name: events.NameChanged, Data: tracker.changedEvent()})
}

// publishSync emits coarse first-sync progress (phase "syncing" while running,
// "done" when finished) so the SPA can show a quiet status indicator. done and
// total are message counts; folder names the folder the pass is working on.
func (w *worker) publishSync(phase, folder string, done, total int) {
	w.publish(events.Event{Name: events.NameSync, Data: events.Sync{
		Phase: phase, Done: done, Total: total, Folder: folder,
	}})
}
