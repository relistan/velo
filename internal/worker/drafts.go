package worker

import (
	"context"
	"crypto/sha256"
	"encoding/binary"
	"encoding/hex"
	"errors"
	"fmt"
	"hash/fnv"

	"velo/internal/compose"
	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/store"
)

// This file is the server-side drafts executor (024, SPEC §12.1–§12.2): the
// save, discard and parse-back jobs, each run on the foreground lane so it never
// waits behind a sync. The design follows the plan's §3 decisions:
//
//   - Draft identity lives in the SPA. A save carries the Message-ID to reuse
//     and the identity of the copy it replaces (UID, UIDVALIDITY, Message-ID),
//     and the reply returns the identity the next save must send.
//   - Deleting our own copy is verified, never trusted: the worker re-reads the
//     claimed UID in Drafts and compares Message-ID and UIDVALIDITY. A vanished
//     UID, a changed Message-ID or a changed UIDVALIDITY is the two-clients
//     conflict path (the new copy is appended, the old one left alone), not an
//     error.
//   - From is filled by the API, so a draft can never be saved as someone else
//     (P4).

// draftAutosaveDefaultBytes is the fallback draft_autosave_mb cap (1 MiB) when
// cmd/velo does not inject one (SPEC §4 default).
const draftAutosaveDefaultBytes = 1 << 20

// draftDiscardFailedMessage is the opaque refusal text published when a queued
// draft discard fails on the mail server (velo-e1m, P2: the server's own text is
// never forwarded).
const draftDiscardFailedMessage = "The mail server couldn't discard that draft. Please try again."

// Draft sentinels the API classifies to its closed error codes.
var (
	// ErrDraftUploadMissing reports a save that referenced an upload id with no
	// bytes on disk (a swept upload). It is a malformed request, not a server
	// failure.
	ErrDraftUploadMissing = errors.New("worker: draft upload not found")
	// ErrDraftUploadInvalid reports a save that referenced an upload id that is
	// not the hex shape uploads mint, so nothing could ever be loaded for it. It
	// is a malformed request too (024 review note 3).
	ErrDraftUploadInvalid = errors.New("worker: invalid draft upload id")
	// ErrDraftNotFound reports a parse-back of an id that is not one of the
	// user's own drafts.
	ErrDraftNotFound = errors.New("worker: draft not found")
)

// DraftAttachment is one attachment reference in a save request: an upload id
// plus the name and type the SPA showed. The bytes are loaded from the user's
// uploads/ directory by the worker.
type DraftAttachment struct {
	UploadID    string
	Filename    string
	ContentType string
}

// DraftIdentity names the server copy a save or discard operates on. The zero
// value means "no copy yet". It is the client's claim, re-verified against the
// server before any delete.
type DraftIdentity struct {
	UID         uint32
	UIDValidity uint32
	MessageID   string
}

// DraftSave is a PUT /api/drafts/{key} request. Message carries the compose
// state with From already filled by the API; Attachments name the uploads to
// embed on a full save. Full selects a full save (attachments always embedded)
// over an autosave (attachments skipped when the build exceeds the gate).
type DraftSave struct {
	Key         string
	Message     compose.Message
	Attachments []DraftAttachment
	Full        bool
	// MessageID is the id to reuse across saves; empty mints a new one.
	MessageID string
	// Replace is the copy this save supersedes, if any.
	Replace DraftIdentity
}

// DraftResult is a save, discard or parse-back reply. For a save, UID,
// UIDValidity and MessageID are the identity the next save must send;
// OmittedAttachments reports an autosave that skipped them; Duplicate reports
// the two-clients conflict (the old copy was kept). Parsed carries a
// parse-back's compose state.
type DraftResult struct {
	UID                uint32
	UIDValidity        uint32
	MessageID          string
	OmittedAttachments bool
	Duplicate          bool
	Parsed             *compose.ParsedDraft
}

// draftAutosaveBytes returns the configured autosave gate.
func (w *worker) draftAutosaveBytes() int64 {
	if w.cfg.DraftAutosaveBytes > 0 {
		return w.cfg.DraftAutosaveBytes
	}

	return draftAutosaveDefaultBytes
}

// draftIDs builds the worker's one compose.IDSource. It is created once, in
// newWorker, so every save draws from the same stream: a fresh source per build
// would restart its fallback counter and let two drafts share a Message-ID,
// which would make the verified delete's Message-ID check vacuous (024 review
// B1). When cfg.Rand is injected it is the randomness; otherwise the fallback
// reader below varies per call.
func draftIDs(cfg Config, seed string) compose.IDSource {
	if cfg.Rand != nil {
		return compose.NewIDs(cfg.Rand)
	}

	return compose.NewIDs(newIDReader(cfg.Clock, seed))
}

// idReader is the fallback randomness for compose ids when cmd/velo injects no
// source (a unit-test harness). It never repeats: each eight bytes advance a
// splitmix64 state seeded from the worker's key hash and stirred with the
// injected clock, so two saves in one worker and two workers all mint distinct
// Message-IDs and boundaries (024 review B1).
//
// It is read only through compose.ids, which holds a mutex, so it needs no lock
// of its own; the draft jobs run on the loop goroutine besides.
type idReader struct {
	clock Clock
	state uint64
}

// newIDReader seeds a fallback reader from the worker's key hash, so two users'
// workers never share a state even on a fixed test clock.
func newIDReader(clock Clock, seed string) *idReader {
	h := fnv.New64a()
	_, _ = h.Write([]byte(seed))

	return &idReader{clock: clock, state: h.Sum64()}
}

// Read fills p with successive splitmix64 outputs, so it always reports a full
// read (compose asks for 16 or 12 bytes at a time).
func (r *idReader) Read(p []byte) (int, error) {
	for i := 0; i < len(p); i += 8 {
		// The clock stirs the state so a restarted process does not replay the
		// same ids; the increment guarantees movement even on a frozen clock.
		r.state += 0x9e3779b97f4a7c15 + uint64(r.clock.Now().UnixNano())

		z := r.state
		z = (z ^ (z >> 30)) * 0xbf58476d1ce4e5b9
		z = (z ^ (z >> 27)) * 0x94d049bb133111eb
		z ^= z >> 31

		var b [8]byte
		binary.BigEndian.PutUint64(b[:], z)

		copy(p[i:], b[:])
	}

	return len(p), nil
}

// saveDraft runs a PUT /api/drafts/{key}: build the message, apply the size
// gate, APPEND to Drafts with \Draft \Seen, then delete the replaced copy only
// when the server still confirms it is ours (SPEC §12.1).
func (w *worker) saveDraft(ctx context.Context, d *DraftSave) JobResult {
	if d == nil {
		return JobResult{Err: ErrInvalidAction}
	}

	attachments, err := w.resolveDraftUploads(d.Attachments)
	if err != nil {
		return JobResult{Err: err}
	}

	built, omitted, err := w.buildDraft(d, attachments)
	if err != nil {
		return JobResult{Err: err}
	}

	var result DraftResult

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		folder, ferr := w.ensureDraftsFolder(ctx, sess)
		if ferr != nil {
			return ferr
		}

		res, aerr := w.appendDraftCopy(ctx, sess, folder.Name, built, d.Replace)
		if aerr != nil {
			return aerr
		}

		result = res
		result.OmittedAttachments = omitted

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrDraftUploadMissing) || errors.Is(err, ErrDraftUploadInvalid) ||
			errors.Is(err, ErrInvalidAction) {
			return JobResult{Err: err}
		}

		return JobResult{Err: classifyFolderError(err)}
	}

	w.requestSync()

	return JobResult{Draft: &result}
}

// appendDraftCopy APPENDs a built draft with \Draft \Seen, then deletes the copy
// it supersedes only when the server still confirms it is ours (SPEC §12.1). It
// returns the identity the next save or send must reuse; Duplicate reports the
// two-clients conflict (the old copy was kept).
func (w *worker) appendDraftCopy(
	ctx context.Context, sess imapc.Session, folder string, built compose.Built, replace DraftIdentity,
) (DraftResult, error) {
	appended, err := sess.Append(ctx, folder, built.Raw,
		[]imapc.Flag{imapc.FlagDraft, imapc.FlagSeen}, w.cfg.Clock.Now())
	if err != nil {
		return DraftResult{}, err
	}

	result := DraftResult{
		UID:         uint32(appended.UID),
		UIDValidity: appended.UIDValidity,
		MessageID:   built.MessageID,
	}

	if replace.UID == 0 {
		return result, nil
	}

	keep, derr := w.deleteReplacedDraft(ctx, sess, folder, replace, built.MessageID)
	if derr != nil {
		return DraftResult{}, derr
	}

	result.Duplicate = keep

	return result, nil
}

// buildDraft builds the message, applying the autosave gate. A full save always
// embeds attachments and reports an over-attachment_mb build as ErrTooLarge; an
// autosave over draft_autosave_mb (or over attachment_mb) is rebuilt without
// attachments and still succeeds (SPEC §12.1, plan-review note 2).
func (w *worker) buildDraft(d *DraftSave, attachments []compose.Attachment) (compose.Built, bool, error) {
	m := d.Message
	m.MessageID = d.MessageID
	m.Attachments = attachments

	opts := compose.Options{
		Now:                  w.cfg.Clock.Now(),
		IDs:                  w.ids,
		IncludeBcc:           true,
		IncludeForwardedFrom: true,
		AttachmentMaxBytes:   w.cfg.AttachmentMaxBytes,
	}

	built, err := compose.Build(m, opts)
	if err != nil {
		if d.Full || !isAttachmentTooLarge(err) {
			return compose.Built{}, false, err
		}
		// An autosave is never refused for attachment_mb; it is rebuilt without
		// attachments below.
	}

	omitted := false

	if !d.Full && (err != nil || built.Size > w.draftAutosaveBytes()) {
		opts.OmitAttachments = true

		rebuilt, rerr := compose.Build(m, opts)
		if rerr != nil {
			return compose.Built{}, false, rerr
		}

		built, omitted = rebuilt, len(attachments) > 0
	}

	return built, omitted, nil
}

// isAttachmentTooLarge reports whether err is a compose.ErrTooLarge for
// attachment_mb.
func isAttachmentTooLarge(err error) bool {
	var tooLarge *compose.ErrTooLarge

	return errors.As(err, &tooLarge) && tooLarge.Scope == "attachment_mb"
}

// resolveDraftUploads loads each referenced upload's bytes into a resolved
// compose attachment. A missing upload is ErrDraftUploadMissing (the SPA
// referenced one the sweep removed), never a half-built draft.
//
// Each upload is touched before it is read, so the 24-hour sweep (SPEC §12.1)
// treats an upload a save is using as fresh rather than racing the read: the
// touch narrows the window to the stat/rename pair, and the worst case is a
// failed save (which the SPA retries), never a lost draft.
func (w *worker) resolveDraftUploads(refs []DraftAttachment) ([]compose.Attachment, error) {
	hash := w.params.UserKey.Hash()
	now := w.cfg.Clock.Now()

	out := make([]compose.Attachment, 0, len(refs))

	for _, ref := range refs {
		if terr := w.cfg.Paths.TouchUpload(hash, ref.UploadID, now); terr != nil {
			if errors.Is(terr, store.ErrUploadID) {
				return nil, ErrDraftUploadInvalid
			}

			w.log.Warn("worker: touch draft upload", "user_hash", w.hash)
		}

		upload, data, err := w.cfg.Paths.LoadUpload(hash, ref.UploadID)
		if err != nil {
			switch {
			case errors.Is(err, store.ErrUploadNotFound):
				return nil, ErrDraftUploadMissing
			case errors.Is(err, store.ErrUploadID):
				// A malformed attachment reference is the user's request being
				// wrong, not the mail server failing (024 review note 3).
				return nil, ErrDraftUploadInvalid
			}

			return nil, fmt.Errorf("worker: load draft upload: %w", err)
		}

		name := ref.Filename
		if name == "" {
			name = upload.Name
		}

		ct := ref.ContentType
		if ct == "" {
			ct = upload.Type
		}

		out = append(out, compose.Attachment{
			Filename: name, ContentType: ct, Data: data, UploadID: ref.UploadID,
		})
	}

	return out, nil
}

// reopenDraftAttachments materializes each parsed attachment as a stable upload
// reference (037 B3). The draft copy's parts are already on the server; writing
// their bytes to the user's uploads/ directory under an id minted from the
// draft's Message-ID and part path makes the SPA's next save an ordinary full
// save that re-embeds them. The same pre-allocated ids are reused on every
// reopen, so a draft reopened twice does not accumulate uploads. A vanished or
// over-cap part is skipped rather than failing the open; the attachment strip
// simply does not show it.
func (w *worker) reopenDraftAttachments(parsed *compose.ParsedDraft) []compose.Attachment {
	if parsed == nil || len(parsed.Attachments) == 0 {
		return nil
	}

	hash := w.params.UserKey.Hash()
	now := w.cfg.Clock.Now()

	out := make([]compose.Attachment, 0, len(parsed.Attachments))

	for i := range parsed.Attachments {
		a := &parsed.Attachments[i]

		if len(a.Data) == 0 {
			continue
		}

		if int64(len(a.Data)) > w.attachmentCap() {
			continue
		}

		id := draftAttachmentUploadID(parsed.Message.MessageID, a.Part)
		a.UploadID = id

		upload := store.Upload{ID: id, Name: a.Filename, Type: a.ContentType}
		if err := w.cfg.Paths.SaveUpload(hash, upload, a.Data); err != nil {
			w.log.Warn("worker: materialize draft attachment", "user_hash", w.hash)

			continue
		}

		if err := w.cfg.Paths.TouchUpload(hash, id, now); err != nil {
			w.log.Warn("worker: touch draft attachment", "user_hash", w.hash)
		}

		out = append(out, compose.Attachment{
			Filename: a.Filename, ContentType: a.ContentType, Data: a.Data, UploadID: id,
		})
	}

	return out
}

// draftAttachmentUploadID derives the stable upload id a reopened draft uses for
// one in-place part. It is 32 lowercase hex characters, the shape upload ids
// take, and incorporates the draft Message-ID so two drafts' part "2" never
// collide.
func draftAttachmentUploadID(messageID, part string) string {
	sum := sha256.Sum256([]byte(messageID + "\x00" + part))

	return hex.EncodeToString(sum[:16])
}

// pendingDraftAttachments resolves the uploads a size-gated autosave recorded on
// the draft but did not embed, so a reopened window still shows them and the
// next full save re-embeds them (037 B4). A swept upload is skipped rather than
// failing the open: the draft is still readable, and the stale reference simply
// disappears.
func (w *worker) pendingDraftAttachments(parsed *compose.ParsedDraft) []DraftAttachment {
	if parsed == nil || len(parsed.PendingAttachments) == 0 {
		return nil
	}

	refs := make([]DraftAttachment, 0, len(parsed.PendingAttachments))
	for _, a := range parsed.PendingAttachments {
		refs = append(refs, DraftAttachment{
			UploadID: a.UploadID, Filename: a.Filename, ContentType: a.ContentType,
		})
	}

	out := make([]DraftAttachment, 0, len(refs))

	hash := w.params.UserKey.Hash()
	for _, ref := range refs {
		if _, _, err := w.cfg.Paths.LoadUpload(hash, ref.UploadID); err != nil {
			w.log.Warn("worker: pending draft attachment is gone", "user_hash", w.hash)

			continue
		}

		out = append(out, ref)
	}

	return out
}

// ensureDraftsFolder returns the cached Drafts folder, creating it (with the
// SPECIAL-USE attribute where the server advertises it) when the mailbox has no
// drafts role (SPEC §8.1, plan §1).
func (w *worker) ensureDraftsFolder(ctx context.Context, sess imapc.Session) (store.CachedFolder, error) {
	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return store.CachedFolder{}, fmt.Errorf("worker: read folders: %w", err)
	}

	for _, f := range folders {
		if f.Role != nil && *f.Role == store.RoleDrafts {
			return f, nil
		}
	}

	const name = "Drafts"

	var specialUse []imapc.Flag
	if hasRawCap(sess.Capabilities().Raw, "SPECIAL-USE") || hasRawCap(sess.Capabilities().Raw, "CREATE-SPECIAL-USE") {
		specialUse = []imapc.Flag{imapc.FlagDrafts}
	}

	if cerr := sess.Create(ctx, name, specialUse); cerr != nil && !errors.Is(cerr, imapc.ErrFolderExists) {
		return store.CachedFolder{}, cerr
	}

	role := store.RoleDrafts

	id, serr := w.cache.SaveFolder(ctx, store.CachedFolder{Name: name, Delim: w.delimFor(name), Role: &role})
	if serr != nil {
		return store.CachedFolder{}, fmt.Errorf("worker: save drafts folder: %w", serr)
	}

	stored, ferr := w.cache.Folder(ctx, id)
	if ferr != nil {
		return store.CachedFolder{ID: id, Name: name, Role: &role}, nil
	}

	return stored, nil
}

// deleteReplacedDraft re-reads the claimed UID in Drafts and deletes it only when
// the server still shows our copy. It returns keep=true on the conflict path
// (vanished UID, changed Message-ID or changed UIDVALIDITY), where the old copy
// is left alone (SPEC §12.1, P1).
func (w *worker) deleteReplacedDraft(
	ctx context.Context, sess imapc.Session, folder string, claim DraftIdentity, messageID string,
) (bool, error) {
	data, err := sess.Select(ctx, folder, nil)
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) || errors.Is(err, imapc.ErrServerRefused) {
			return true, nil
		}

		return false, err
	}

	// A changed UIDVALIDITY means every UID we knew is meaningless: never delete
	// against a mailbox that has been recreated.
	if claim.UIDValidity != 0 && data.UIDValidity != 0 && claim.UIDValidity != data.UIDValidity {
		return true, nil
	}

	found, err := w.draftMessageID(ctx, sess, claim.UID)
	if err != nil {
		return false, err
	}

	if found == "" {
		// Vanished: another client deleted or moved it. Keep the new copy only.
		return true, nil
	}

	// The copy must still be the draft we are saving, and the identity the client
	// claimed: anything else was changed elsewhere.
	if found != messageID || (claim.MessageID != "" && found != claim.MessageID) {
		return true, nil
	}

	uidSet := imapc.UIDs(imapc.UID(claim.UID))
	if err := sess.Store(ctx, uidSet, imapc.FlagOpAdd, []imapc.Flag{imapc.FlagDeleted}); err != nil {
		return false, err
	}

	if err := sess.Expunge(ctx, uidSet); err != nil {
		return false, err
	}

	return false, nil
}

// draftMessageID returns a UID's Message-ID in the selected folder, or "" when
// the message is gone.
func (w *worker) draftMessageID(ctx context.Context, sess imapc.Session, uid uint32) (string, error) {
	msgs, err := sess.Fetch(ctx, imapc.UIDs(imapc.UID(uid)), &imapc.FetchOptions{Envelope: true})
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) {
			return "", nil
		}

		return "", err
	}

	if len(msgs) == 0 || msgs[0].Envelope == nil {
		return "", nil
	}

	return msgs[0].Envelope.MessageID, nil
}

// discardDraft runs DELETE /api/drafts/{key}: it deletes the save's own copy
// and nothing else, using the same verified-delete rule as a save (SPEC §12.1).
// A copy that has vanished or changed is left alone and the discard succeeds.
func (w *worker) discardDraft(ctx context.Context, claim DraftIdentity) JobResult {
	if claim.UID == 0 {
		return JobResult{Draft: &DraftResult{}}
	}

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		folder, ok, ferr := w.draftsFolder(ctx)
		if ferr != nil || !ok {
			return ferr
		}

		_, derr := w.deleteReplacedDraft(ctx, sess, folder.Name, claim, claim.MessageID)

		return derr
	})
	if err != nil {
		// The API answered 204 when the discard was queued, so the SPA only
		// learns of an IMAP failure from the event stream (velo-e1m).
		w.log.Warn("worker: draft discard failed", "user_hash", w.hash, "error", err)

		w.publish(events.Event{Name: events.NameActionFailed, Data: events.ActionFailed{
			Message: draftDiscardFailedMessage,
		}})

		return JobResult{Err: classifyFolderError(err)}
	}

	w.requestSync()

	return JobResult{Draft: &DraftResult{}}
}

// readDraft parses one of the user's own drafts back into compose state
// (SPEC §12.1, "Opening an existing draft from Drafts parses it back into
// compose state"). The id is a cache row id; an id that is not in the Drafts
// role folder is ErrDraftNotFound, so another user's or a foreign id is a 404.
//
// Every save replaces the draft under a new UID, so the row a client clicked may
// be stale. With its Message-ID the draft is located on the server instead, and
// the row is only a hint for which copy and which cached body to use.
func (w *worker) readDraft(ctx context.Context, rowID int64, messageID string) JobResult {
	msg, err := w.cache.Message(ctx, rowID)
	if err != nil {
		if !errors.Is(err, store.ErrNotFound) {
			return JobResult{Err: fmt.Errorf("worker: read draft message: %w", err)}
		}

		if messageID == "" {
			return JobResult{Err: ErrDraftNotFound}
		}
	}

	var (
		folder   store.CachedFolder
		validity uint32
	)

	if messageID == "" {
		folder, err = w.cache.Folder(ctx, msg.FolderID)
		if err != nil || folder.Role == nil || *folder.Role != store.RoleDrafts {
			return JobResult{Err: ErrDraftNotFound}
		}

		validity, err = w.cache.FolderUIDValidity(ctx, folder.ID)
		if err != nil {
			return JobResult{Err: fmt.Errorf("worker: read draft folder validity: %w", err)}
		}
	} else {
		msg, folder, validity, err = w.liveDraft(ctx, msg, messageID)
		if err != nil {
			return JobResult{Err: err}
		}
	}

	var (
		raw  []byte
		have bool
	)

	// A zero row id is a copy the cache has not ingested yet.
	if msg.ID != 0 {
		raw, have, err = w.cache.RawMessage(ctx, msg.ID)
		if err != nil {
			return JobResult{Err: fmt.Errorf("worker: read draft body: %w", err)}
		}
	}

	if !have {
		raw, err = w.fetchDraftRaw(ctx, folder, msg)
		if err != nil {
			return JobResult{Err: err}
		}
	}

	parsed, err := compose.ParseDraft(raw)
	if err != nil {
		return JobResult{Err: ErrDraftNotFound}
	}

	// A reopened draft's attachments are in-place parts on the server (SPEC
	// §12.1). Materialize them as stable upload references so the SPA's next
	// save re-embeds them instead of dropping them (037 B3).
	parsed.Message.Attachments = w.reopenDraftAttachments(&parsed)

	// A size-gated autosave recorded the uploads it omitted. Carry them back as
	// the window's pending attachments so the badge and a later full save still
	// have them (037 B4).
	for _, ref := range w.pendingDraftAttachments(&parsed) {
		parsed.Message.Attachments = append(parsed.Message.Attachments, compose.Attachment{
			Filename: ref.Filename, ContentType: ref.ContentType, UploadID: ref.UploadID,
		})
	}

	// The parse-back is also the identity the reopened window must supersede.
	// Without it, the first save from the reopened draft would APPEND a second
	// copy instead of replacing this one (SPEC §12.1).
	return JobResult{Draft: &DraftResult{
		UID:         msg.UID,
		UIDValidity: validity,
		MessageID:   parsed.Message.MessageID,
		Parsed:      &parsed,
	}}
}

// draftsFolder returns the cached Drafts folder, if the mailbox has one.
func (w *worker) draftsFolder(ctx context.Context) (store.CachedFolder, bool, error) {
	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return store.CachedFolder{}, false, fmt.Errorf("worker: read folders: %w", err)
	}

	for _, f := range folders {
		if f.Role != nil && *f.Role == store.RoleDrafts {
			return f, true, nil
		}
	}

	return store.CachedFolder{}, false, nil
}

// liveDraft finds the server's current copy of the draft named by messageID. It
// prefers the copy row points at, since two clients can leave two copies under
// one Message-ID, and otherwise takes the newest. The returned message keeps
// row's id only when row is that copy, so no other copy's cached body is read.
func (w *worker) liveDraft(
	ctx context.Context, row store.CachedMessage, messageID string,
) (store.CachedMessage, store.CachedFolder, uint32, error) {
	fail := func(err error) (store.CachedMessage, store.CachedFolder, uint32, error) {
		return store.CachedMessage{}, store.CachedFolder{}, 0, err
	}

	folder, ok, err := w.draftsFolder(ctx)
	if err != nil {
		return fail(err)
	}

	if !ok {
		return fail(ErrDraftNotFound)
	}

	claimed := uint32(0)
	if row.FolderID == folder.ID && row.MessageID == messageID {
		claimed = row.UID
	}

	var uid, validity uint32

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		data, selErr := sess.Select(ctx, folder.Name, nil)
		if selErr != nil {
			if errors.Is(selErr, imapc.ErrFolderNotFound) || errors.Is(selErr, imapc.ErrServerRefused) {
				return ErrDraftNotFound
			}

			return selErr
		}

		validity = data.UIDValidity

		found, serr := sess.Search(ctx, &imapc.SearchCriteria{
			Header: []imapc.HeaderField{{Key: "Message-ID", Value: messageID}},
		})
		if serr != nil {
			return serr
		}

		if nums, _ := found.Nums(); len(nums) == 0 {
			return ErrDraftNotFound
		}

		msgs, ferr := sess.Fetch(ctx, found, &imapc.FetchOptions{Envelope: true})
		if ferr != nil {
			return ferr
		}

		// HEADER search matches substrings, so compare the whole id.
		for _, m := range msgs {
			if m.Envelope == nil || m.Envelope.MessageID != messageID {
				continue
			}

			if got := uint32(m.UID); got == claimed {
				uid = got

				break
			} else if got > uid {
				uid = got
			}
		}

		if uid == 0 {
			return ErrDraftNotFound
		}

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrDraftNotFound) {
			return fail(err)
		}

		return fail(classifyFolderError(err))
	}

	cached, err := w.cache.FolderUIDValidity(ctx, folder.ID)
	if err != nil {
		return fail(fmt.Errorf("worker: read draft folder validity: %w", err))
	}

	if uid != claimed || cached != validity {
		row = store.CachedMessage{UID: uid}
	}

	return row, folder, validity, nil
}

// fetchDraftRaw fetches a draft's raw message on the foreground lane and caches
// it, so a second open is instant.
func (w *worker) fetchDraftRaw(ctx context.Context, folder store.CachedFolder, msg store.CachedMessage) ([]byte, error) {
	var raw []byte

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		if _, selErr := sess.Select(ctx, folder.Name, nil); selErr != nil {
			if errors.Is(selErr, imapc.ErrFolderNotFound) || errors.Is(selErr, imapc.ErrServerRefused) {
				return ErrDraftNotFound
			}

			return selErr
		}

		msgs, ferr := sess.Fetch(ctx, imapc.UIDs(imapc.UID(msg.UID)), &imapc.FetchOptions{Body: true})
		if ferr != nil {
			if errors.Is(ferr, imapc.ErrFolderNotFound) {
				return ErrDraftNotFound
			}

			return ferr
		}

		if len(msgs) != 1 || len(msgs[0].BodyBytes) == 0 {
			return ErrDraftNotFound
		}

		raw = msgs[0].BodyBytes

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrDraftNotFound) {
			return nil, err
		}

		return nil, classifyFolderError(err)
	}

	if msg.ID != 0 {
		w.fillSnippet(ctx, msg.ID, raw)
	}

	if msg.ID == 0 || len(raw) > maxRawMessageBytes || w.tooOld(msg.InternalDate) {
		return raw, nil
	}

	if err := w.cache.PutRawMessage(ctx, msg.ID, raw); err != nil {
		w.log.Warn("worker: cache draft body", "user_hash", w.hash)
	}

	return raw, nil
}
