package worker

import (
	"time"

	"velo/internal/store"
)

// syncLogThrottle caps per-folder progress logging: at most one line per folder
// per interval (velo-r7h). Never one line per message.
const syncLogThrottle = 10 * time.Second

// syncLog tracks the worker's sync logging on the loop goroutine: when the
// current pass started and when each folder last logged progress.
type syncLog struct {
	started  time.Time
	lastSeen map[string]time.Time
}

// logSyncStart logs the start of a pass with the folder count. The per-folder
// throttle map persists across passes, so a poll loop does not repeat every
// folder's progress line every pass.
func (w *worker) logSyncStart(folders int) {
	if w.syncLog.lastSeen == nil {
		w.syncLog.lastSeen = make(map[string]time.Time)
	}

	w.syncLog.started = w.cfg.Clock.Now()
	w.log.Info("worker: sync started", "user_hash", w.hash, "folders", folders)
}

// logSyncFolder logs per-folder progress, throttled to one line per folder per
// syncLogThrottle on the injected clock. It logs the folder's cached counts, so
// it never carries message content or addresses.
func (w *worker) logSyncFolder(folder store.CachedFolder, cached int) {
	now := w.cfg.Clock.Now()

	if w.syncLog.lastSeen == nil {
		w.syncLog.lastSeen = make(map[string]time.Time)
	}

	if last, ok := w.syncLog.lastSeen[folder.Name]; ok && now.Sub(last) < syncLogThrottle {
		return
	}

	w.syncLog.lastSeen[folder.Name] = now

	w.log.Info("worker: sync folder progress", "user_hash", w.hash, "folder", folder.Name,
		"cached", cached)
}

// logSyncDone logs the end of a pass with the folder/message counts and the
// duration since logSyncStart.
func (w *worker) logSyncDone(folders, messages int) {
	duration := w.cfg.Clock.Now().Sub(w.syncLog.started)
	w.log.Info("worker: sync completed", "user_hash", w.hash, "folders", folders,
		"messages", messages, "duration_ms", duration.Milliseconds())
}

// logSyncFolderFailed logs a folder-level sync failure with the folder and
// error, never the message content.
func (w *worker) logSyncFolderFailed(folder string, err error) {
	w.log.Warn("worker: sync folder failed", "user_hash", w.hash, "folder", folder, "error", err)
}
