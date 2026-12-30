package worker

import (
	"context"
	"errors"
	"fmt"
	"strconv"
	"strings"

	"velo/internal/imapc"
	"velo/internal/store"
)

// maxRawMessageBytes is the raw-message store cap (SPEC §9.4; 016 plan §2.5). A
// larger message is reported too-large rather than stored; 017 owns the
// text-part-only path for those.
const maxRawMessageBytes = 2 << 20 // 2 MiB

// fetchBody runs an on-open body fetch job (016, SPEC §9.4; 017 §2.4): it
// resolves the message's folder and UID from the cache, selects on the
// **foreground** lane, fetches the full raw message with BODY.PEEK, and stores
// it deflated with body state full. A message at or above the 2 MiB cap instead
// fetches only its text parts, stores a reduced body with body state text, and
// lets attachments stream from the part endpoint (SPEC §9.4, plan §2.4).
//
// A vanished message or folder, a refused SELECT and a transport failure are
// classified into the closed sentinel set the API maps to an HTML error
// document. The store write is finished even if the caller's request was
// cancelled: runJob writes the reply, and nothing here reads the request
// context's deadline beyond the IMAP call itself. The reply carries the message,
// so the reader never depends on the body cap leaving it in the cache.
func (w *worker) fetchBody(ctx context.Context, messageID int64) JobResult {
	res := w.fetchBodyBytes(ctx, messageID)
	if res.Err == nil {
		w.fillSnippet(ctx, messageID, res.Bytes)
	}

	return res
}

// fetchBodyBytes is fetchBody without the snippet the message yields.
func (w *worker) fetchBodyBytes(ctx context.Context, messageID int64) JobResult {
	// Opening a message whose body is still queued promotes it ahead of older
	// prefetch work (velo-39k).
	w.promotePrefetch(messageID)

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

	// A known over-cap size skips the full fetch entirely, so a huge message
	// never buffers whole (plan §2.4, §3).
	if msg.Size > maxRawMessageBytes {
		raw, rerr := w.fetchTextOnly(ctx, folder, msg)
		if rerr != nil {
			return JobResult{Err: rerr}
		}

		// A body older than body_days is answered and not kept, so it cannot
		// push newer ones out of the cap.
		if w.tooOld(msg.InternalDate) {
			return JobResult{Bytes: raw}
		}

		if serr := w.cache.PutTextBody(ctx, messageID, raw); serr != nil {
			return JobResult{Err: fmt.Errorf("worker: store text body: %w", serr)}
		}

		return JobResult{Bytes: raw}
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
		// The size was unknown; fall back to the text-part-only path rather
		// than refusing to open an over-cap message.
		reduced, rerr := w.fetchTextOnly(ctx, folder, msg)
		if rerr != nil {
			return JobResult{Err: rerr}
		}

		// A body older than body_days is answered and not kept, so it cannot
		// push newer ones out of the cap.
		if w.tooOld(msg.InternalDate) {
			return JobResult{Bytes: reduced}
		}

		if serr := w.cache.PutTextBody(ctx, messageID, reduced); serr != nil {
			return JobResult{Err: fmt.Errorf("worker: store text body: %w", serr)}
		}

		return JobResult{Bytes: reduced}
	}

	if w.tooOld(msg.InternalDate) {
		return JobResult{Bytes: raw}
	}

	if err := w.cache.PutRawMessage(ctx, messageID, raw); err != nil {
		return JobResult{Err: fmt.Errorf("worker: store raw message: %w", err)}
	}

	return JobResult{Bytes: raw}
}

// fetchTextOnly fetches a message's header and non-attachment text parts and
// assembles a reduced RFC 5322 message small enough for render.Render (017,
// plan §2.4). A message with no text part is ErrBodyTooLarge: the genuine
// cannot-render case.
func (w *worker) fetchTextOnly(ctx context.Context, folder store.CachedFolder, msg store.CachedMessage) ([]byte, error) {
	var (
		header []byte
		parts  [][]byte
	)

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		if _, selErr := sess.Select(ctx, folder.Name, nil); selErr != nil {
			if errors.Is(selErr, imapc.ErrFolderNotFound) || errors.Is(selErr, imapc.ErrServerRefused) {
				return ErrMessageGone
			}

			return selErr
		}

		msgs, ferr := sess.Fetch(ctx, imapc.UIDs(imapc.UID(msg.UID)),
			&imapc.FetchOptions{Header: true, BodyStructure: true})
		if ferr != nil {
			if errors.Is(ferr, imapc.ErrFolderNotFound) {
				return ErrMessageGone
			}

			return ferr
		}

		if len(msgs) != 1 || len(msgs[0].HeaderBytes) == 0 {
			return ErrMessageGone
		}

		header = msgs[0].HeaderBytes
		paths := textPartPaths(msgs[0].Body)

		if len(paths) == 0 {
			return ErrBodyTooLarge
		}

		for _, path := range paths {
			pmsgs, perr := sess.Fetch(ctx, imapc.UIDs(imapc.UID(msg.UID)),
				&imapc.FetchOptions{Part: path})
			if perr != nil {
				return perr
			}

			if len(pmsgs) != 1 || len(pmsgs[0].PartMIME) == 0 {
				continue
			}

			parts = append(parts, pmsgs[0].PartMIME)
		}

		if len(parts) == 0 {
			return ErrBodyTooLarge
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMessageGone) || errors.Is(err, ErrBodyTooLarge) {
			return nil, err
		}

		return nil, classifyFolderError(err)
	}

	reduced := buildReducedMessage(header, parts)
	if len(reduced) > maxRawMessageBytes {
		return nil, ErrBodyTooLarge
	}

	return reduced, nil
}

// textPartPaths returns the IMAP paths of a message's non-attachment text
// parts, preferring the HTML alternative when both exist (render picks the same
// way). A single-part message maps to path "1".
func textPartPaths(bs *imapc.BodyStructure) [][]int {
	if bs == nil {
		return nil
	}

	var (
		plain [][]int
		html  [][]int
	)

	for _, p := range bs.Parts {
		if p.Disposition == "attachment" || p.Filename != "" {
			continue
		}

		switch p.MediaType {
		case "text/html":
			html = append(html, partPathSegments(p.Path))
		case "text/plain":
			plain = append(plain, partPathSegments(p.Path))
		}
	}

	switch {
	case len(html) > 0:
		return html
	case len(plain) > 0:
		return plain
	default:
		return nil
	}
}

// partPathSegments maps a body-structure path to the IMAP part path. The root
// of a single-part message is part 1.
func partPathSegments(path []int) []int {
	if len(path) == 0 {
		return []int{1}
	}

	return append([]int(nil), path...)
}

// buildReducedMessage assembles a reduced message from the original header
// block and the chosen text part entities. It replaces the top-level
// Content-Type with a fresh multipart/mixed boundary so render's MIME walk
// finds the text parts and never any attachment.
func buildReducedMessage(header []byte, parts [][]byte) []byte {
	lines := splitHeaderLines(header)

	var b strings.Builder

	for _, line := range lines {
		lower := strings.ToLower(line)
		if strings.HasPrefix(lower, "content-type:") || strings.HasPrefix(lower, "content-transfer-encoding:") ||
			strings.HasPrefix(lower, "mime-version:") {
			continue
		}

		b.WriteString(line)
		b.WriteString("\r\n")
	}

	const boundary = "velo-reduced-body"

	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=" + boundary + "\r\n")
	b.WriteString("\r\n")

	for _, part := range parts {
		b.WriteString("--" + boundary + "\r\n")
		b.Write(part)
		b.WriteString("\r\n")
	}

	b.WriteString("--" + boundary + "--\r\n")

	return []byte(b.String())
}

// splitHeaderLines splits a header block into its logical (unfolded) lines,
// preserving continuation lines with their leading whitespace so a folded
// header is not corrupted.
func splitHeaderLines(header []byte) []string {
	trimmed := strings.ReplaceAll(string(header), "\r\n", "\n")
	trimmed = strings.TrimSuffix(trimmed, "\n\n")

	raw := strings.Split(trimmed, "\n")
	out := make([]string, 0, len(raw))

	for _, line := range raw {
		if line == "" {
			break
		}

		out = append(out, line)
	}

	return out
}

// defaultAttachmentMaxBytes is the fallback part-download cap when cmd/velo does
// not inject limits.attachment_mb (017). It matches the config default (25 MiB).
const defaultAttachmentMaxBytes = 25 << 20

// attachmentCap returns the configured download cap.
func (w *worker) attachmentCap() int64 {
	if w.cfg.AttachmentMaxBytes > 0 {
		return w.cfg.AttachmentMaxBytes
	}

	return defaultAttachmentMaxBytes
}

// fetchPart runs a part-bytes job (017): it resolves the message's folder and
// UID from the cache, selects on a part-fetch connection and fetches one MIME
// part (or the whole raw message when part is empty), returning the decoded
// bytes on the reply. Over-cap and vanished-message cases map to the closed
// sentinels. It touches no loop-only state, so it may run on any goroutine.
func (w *worker) fetchPart(ctx context.Context, messageID int64, part string) JobResult {
	msg, err := w.cache.Message(ctx, messageID)
	if err != nil {
		if errors.Is(err, store.ErrNotFound) {
			return JobResult{Err: ErrMessageNotFound}
		}

		return JobResult{Err: fmt.Errorf("worker: read message for part: %w", err)}
	}

	folder, err := w.cache.Folder(ctx, msg.FolderID)
	if err != nil {
		return JobResult{Err: ErrMessageGone}
	}

	var (
		bytes []byte
		path  []int
	)

	if part != "" {
		p, perr := parsePartPath(part)
		if perr != nil {
			return JobResult{Err: ErrMessageNotFound}
		}

		path = p
	}

	err = w.withPartConn(ctx, func(sess imapc.Session) error {
		if _, selErr := sess.Select(ctx, folder.Name, nil); selErr != nil {
			if errors.Is(selErr, imapc.ErrFolderNotFound) || errors.Is(selErr, imapc.ErrServerRefused) {
				return ErrMessageGone
			}

			return selErr
		}

		opts := &imapc.FetchOptions{}
		if len(path) == 0 {
			opts.Body = true
		} else {
			opts.Part = path
		}

		msgs, ferr := sess.Fetch(ctx, imapc.UIDs(imapc.UID(msg.UID)), opts)
		if ferr != nil {
			if errors.Is(ferr, imapc.ErrFolderNotFound) {
				return ErrMessageGone
			}

			return ferr
		}

		if len(msgs) != 1 {
			return ErrMessageGone
		}

		if len(path) == 0 {
			bytes = msgs[0].BodyBytes
		} else {
			bytes = msgs[0].PartBytes
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrMessageGone) {
			return JobResult{Err: ErrMessageGone}
		}

		return JobResult{Err: classifyFolderError(err)}
	}

	if len(bytes) == 0 {
		return JobResult{Err: ErrMessageGone}
	}

	if int64(len(bytes)) > w.attachmentCap() {
		return JobResult{Err: ErrAttachmentTooLarge}
	}

	return JobResult{Bytes: bytes}
}

// parsePartPath parses an IMAP part path such as "1" or "1.2" into its integer
// segments. An empty segment or non-positive number is refused.
func parsePartPath(part string) ([]int, error) {
	segments := strings.Split(part, ".")
	out := make([]int, 0, len(segments))

	for _, seg := range segments {
		n, err := strconv.Atoi(seg)
		if err != nil || n < 1 {
			return nil, fmt.Errorf("worker: invalid part path %q", part)
		}

		out = append(out, n)
	}

	return out, nil
}
