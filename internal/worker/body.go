package worker

import (
	"context"
	"errors"
	"fmt"

	"velo/internal/imapc"
	"velo/internal/store"
)

// maxRawMessageBytes is the raw-message store cap (SPEC §9.4; 016 plan §2.5). A
// larger message is reported too-large rather than stored; 017 owns the
// text-part-only path for those.
const maxRawMessageBytes = 2 << 20 // 2 MiB

// fetchBody runs an on-open body fetch job (016, SPEC §9.4): it resolves the
// message's folder and UID from the cache, selects on the **foreground** lane,
// fetches the full raw message with BODY.PEEK, and stores it deflated with body
// state full. The reply carries no bytes; the API re-reads the cache.
//
// A vanished message or folder, a refused SELECT and a transport failure are
// classified into the closed sentinel set the API maps to an HTML error
// document. The store write is finished even if the caller's request was
// cancelled: runJob writes the reply, and nothing here reads the request
// context's deadline beyond the IMAP call itself.
func (w *worker) fetchBody(ctx context.Context, messageID int64) JobResult {
	msg, err := w.cache.Message(ctx, messageID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return JobResult{Err: ErrMessageNotFound}
		}

		return JobResult{Err: fmt.Errorf("worker: read message for body: %w", err)}
	}

	folder, err := w.cache.Folder(ctx, msg.FolderID)
	if err != nil {
		return JobResult{Err: ErrMessageGone}
	}

	var raw []byte

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		if _, selErr := sess.Select(ctx, folder.Name, nil); selErr != nil {
			if errors.Is(selErr, imapc.ErrFolderNotFound) || errors.Is(selErr, imapc.ErrServerRefused) {
				return ErrMessageGone
			}

			return selErr
		}

		msgs, ferr := sess.Fetch(ctx, imapc.UIDs(imapc.UID(msg.UID)), &imapc.FetchOptions{Body: true})
		if ferr != nil {
			if errors.Is(ferr, imapc.ErrFolderNotFound) {
				return ErrMessageGone
			}

			return ferr
		}

		if len(msgs) != 1 || len(msgs[0].BodyBytes) == 0 {
			return ErrMessageGone
		}

		raw = msgs[0].BodyBytes

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMessageGone) {
			return JobResult{Err: ErrMessageGone}
		}

		return JobResult{Err: classifyFolderError(err)}
	}

	if len(raw) > maxRawMessageBytes {
		return JobResult{Err: ErrBodyTooLarge}
	}

	if err := w.cache.PutRawMessage(ctx, messageID, raw); err != nil {
		return JobResult{Err: fmt.Errorf("worker: store raw message: %w", err)}
	}

	return JobResult{}
}
