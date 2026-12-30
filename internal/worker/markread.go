package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"

	"velo/internal/imapc"
	"velo/internal/store"
)

// markRead runs the narrow implicit mark-read-on-open mutation (018, plan §2.3):
// it resolves the conversation's unread message rows, groups them by folder,
// STOREs \Seen on the foreground lane, and updates the cache only after every
// STORE succeeds. An already-seen row is never touched. A refused STORE leaves
// the cache unread and returns the classified error (P1).
func (w *worker) markRead(ctx context.Context, ids []int64) JobResult {
	byFolder := make(map[int64][]store.CachedMessage)
	folders := make(map[int64]store.CachedFolder)

	for _, id := range ids {
		msg, err := w.cache.Message(ctx, id)
		if err != nil {
			if errors.Is(err, store.ErrNotFound) {
				continue
			}

			return JobResult{Err: fmt.Errorf("worker: read message for mark-read: %w", err)}
		}

		if messageSeen(msg.Flags) {
			continue
		}

		byFolder[msg.FolderID] = append(byFolder[msg.FolderID], msg)
	}

	if len(byFolder) == 0 {
		return JobResult{}
	}

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		for folderID, msgs := range byFolder {
			folder, ferr := w.cache.Folder(ctx, folderID)
			if ferr != nil {
				return ErrMessageGone
			}

			folders[folderID] = folder

			if _, selErr := sess.Select(ctx, folder.Name, nil); selErr != nil {
				if errors.Is(selErr, imapc.ErrFolderNotFound) || errors.Is(selErr, imapc.ErrServerRefused) {
					return ErrMessageGone
				}

				return selErr
			}

			uids := make([]imapc.UID, 0, len(msgs))
			for _, m := range msgs {
				uids = append(uids, imapc.UID(m.UID))
			}

			if serr := sess.Store(ctx, imapc.UIDs(uids...), imapc.FlagOpAdd, []imapc.Flag{imapc.FlagSeen}); serr != nil {
				return serr
			}
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMessageGone) {
			return JobResult{Err: ErrMessageGone}
		}

		return JobResult{Err: classifyFolderError(err)}
	}

	seen := make([]int64, 0, len(ids))
	folderIDs := make([]int64, 0, len(byFolder))

	for folderID, msgs := range byFolder {
		folderIDs = append(folderIDs, folderID)

		for _, m := range msgs {
			seen = append(seen, m.ID)
		}
	}

	if err := w.cache.MarkSeen(ctx, seen); err != nil {
		return JobResult{Err: fmt.Errorf("worker: mark seen in cache: %w", err)}
	}

	w.publishTouched(ctx, folderIDs, seen)
	// The folder unread counts come from STATUS, so only a sync can update them.
	w.requestSync()

	return JobResult{}
}

// messageSeen reports whether a message's flag list carries \Seen.
func messageSeen(flags []string) bool {
	for _, f := range flags {
		if strings.EqualFold(f, "\\Seen") {
			return true
		}
	}

	return false
}
