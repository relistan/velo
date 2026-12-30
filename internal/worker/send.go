package worker

import (
	"context"
	"errors"
	"fmt"
	"strings"
	"sync"
	"time"

	"velo/internal/compose"
	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/smtpc"
	"velo/internal/store"
)

// This file is the outbox and send executor (025, SPEC §12.3, §12.4, §5.6, §17).
// A send is three steps that must never drift apart: the draft is saved to the
// server first (P1), the message is armed on the worker loop with an Undo Send
// deadline, and at the deadline it is submitted over SMTP (off the loop) and then
// filed (on the loop, so the cache stays single-writer): the Sent copy, the
// \Answered/$Forwarded flag on the original, the verified draft delete and the
// recipient counters.
//
// A refusal sends nothing and keeps the draft; a crash during the window loses
// the outbox but never the draft or a double send (SPEC §12.3).

// Send sentinels the API classifies to its closed error codes.
var (
	// ErrSendNotFound reports an undo for an unknown, already-submitted or
	// expired send id (SPEC §12.3).
	ErrSendNotFound = errors.New("worker: send not found")
	// ErrSendNoRecipients reports a send with no To/Cc/Bcc address, a malformed
	// request rather than a server failure (plan-review note 9).
	ErrSendNoRecipients = errors.New("worker: send has no recipients")
)

// shutdownFlushTimeout bounds a whole shutdown flush, sends and joining included.
// It is short on purpose: the §17 budget is 30 s for the entire drain (HTTP
// requests, streams and sends), and a draft kept beside an unsent message is the
// safe outcome (SPEC §12.3).
const shutdownFlushTimeout = 10 * time.Second

// The §12.4 filing policy values, mirroring config.smtp.saves_sent.
const (
	// SavesSentAuto files sent mail only for a server without X-GM-EXT-1.
	SavesSentAuto = "auto"
	// SavesSentAlways always files sent mail.
	SavesSentAlways = "true"
	// SavesSentNever never files sent mail.
	SavesSentNever = "false"
)

// The closed failure codes a send{failed} event carries live in the events
// package (027), shared with the SPA so it selects recovery wording from a code,
// never the human text (P2).

// SendResult is a send job's reply: the id an undo targets and the instant the
// message will be submitted (now + the user's Undo Send delay).
type SendResult struct {
	SendID   string
	Deadline time.Time
}

// outboxEntry is one armed send: the two built messages (no-Bcc wire copy and
// Bcc-bearing Sent copy sharing one Message-ID), the envelope, the draft copy to
// delete and the original to flag. The loop builds it; from then on the outbox
// mutex guards its membership in the outbox and its submitted flag, because the
// entry's own timer goroutine can dispatch it while the loop is busy syncing.
type outboxEntry struct {
	id       string
	deadline time.Time
	// draftKey is the client's draft key, kept for the failure log so an operator
	// can follow one compose window (a random id, never content).
	draftKey string
	// wire is the no-Bcc message sent over SMTP; sent is the Bcc-bearing copy
	// filed to Sent (both share messageID, SPEC §12.3/§12.4).
	wire      []byte
	sent      []byte
	messageID string
	from      string
	envelope  []string
	// draft is the server copy a successful send deletes.
	draft DraftIdentity
	// inReplyTo is the message this replies to; forwardedFrom is the message
	// this forwards. forwardedFrom wins the $Forwarded flag (SPEC §12.4).
	inReplyTo     string
	forwardedFrom string
	// recipients are the To+Cc addresses counted as sent contacts when no Sent
	// copy is filed (the filed copy is counted by ingest, avoiding a double
	// bump).
	recipients []store.Address
	// submitted marks an entry already handed to a sender goroutine, so a
	// shutdown flush never double-submits it. Guarded by worker.outboxMu.
	submitted bool
	// stop ends the entry's timer goroutine (an undo, a filed send or a worker
	// teardown); stopOnce makes closing it idempotent.
	stop     chan struct{}
	stopOnce sync.Once
}

// stopTimer releases the entry's timer goroutine. It is safe to call any number
// of times from any goroutine.
func (e *outboxEntry) stopTimer() {
	e.stopOnce.Do(func() { close(e.stop) })
}

// sendOutcome is a finished submission, delivered to the loop to file.
type sendOutcome struct {
	entry *outboxEntry
	err   error
}

// sendJob performs the P1 save, builds the two messages, appends the draft copy
// and arms the deadline on the outbox. It returns {send_id, deadline} before any
// SMTP transaction (plan-review note 10).
func (w *worker) sendDraft(ctx context.Context, d *DraftSave, delay time.Duration) JobResult {
	if d == nil {
		return JobResult{Err: ErrInvalidAction}
	}

	if len(d.Message.To)+len(d.Message.Cc)+len(d.Message.Bcc) == 0 {
		return JobResult{Err: ErrSendNoRecipients}
	}

	attachments, err := w.resolveDraftUploads(d.Attachments)
	if err != nil {
		return JobResult{Err: err}
	}

	// The draft copy keeps Bcc and every attachment (a later open shows the full
	// draft); the wire copy drops Bcc; the Sent copy keeps it. All three must
	// share one Message-ID (SPEC §12.4), so the draft is built first and its id is
	// pinned for the other two: a per-build source would otherwise mint three
	// different ids and the verified draft delete would never match.
	draftBuilt, err := w.buildMessage(d, attachments, true, true, "")
	if err != nil {
		return JobResult{Err: err}
	}

	wireBuilt, err := w.buildMessage(d, attachments, false, false, draftBuilt.MessageID)
	if err != nil {
		return JobResult{Err: err}
	}

	sentBuilt, err := w.buildMessage(d, attachments, true, false, draftBuilt.MessageID)
	if err != nil {
		return JobResult{Err: err}
	}

	var saved DraftResult

	err = w.withForeground(ctx, func(sess imapc.Session) error {
		folder, ferr := w.ensureDraftsFolder(ctx, sess)
		if ferr != nil {
			return ferr
		}

		res, aerr := w.appendDraftCopy(ctx, sess, folder.Name, draftBuilt, d.Replace)
		if aerr != nil {
			return aerr
		}

		saved = res

		return nil
	})
	if err != nil {
		if errors.Is(err, ErrDraftUploadMissing) || errors.Is(err, ErrDraftUploadInvalid) ||
			errors.Is(err, ErrInvalidAction) {
			return JobResult{Err: err}
		}

		return JobResult{Err: classifyFolderError(err)}
	}

	entry := &outboxEntry{
		stop:          make(chan struct{}),
		id:            w.mintActionID(),
		deadline:      w.cfg.Clock.Now().Add(delay),
		draftKey:      d.Key,
		wire:          wireBuilt.Raw,
		sent:          sentBuilt.Raw,
		messageID:     draftBuilt.MessageID,
		from:          d.Message.From.Addr,
		envelope:      envelopeRecipients(d.Message),
		draft:         DraftIdentity{UID: saved.UID, UIDValidity: saved.UIDValidity, MessageID: draftBuilt.MessageID},
		inReplyTo:     strings.Trim(d.Message.InReplyTo, "<>"),
		forwardedFrom: strings.Trim(d.Message.ForwardedFrom, "<>"),
		recipients:    sentRecipients(d.Message),
	}

	w.armSend(entry)

	w.requestSync()

	return JobResult{Send: &SendResult{SendID: entry.id, Deadline: entry.deadline}}
}

// undoSend cancels an armed send before its deadline and returns the draft
// identity to reopen. After the deadline (already dispatched), or for an unknown
// id, it is ErrSendNotFound (SPEC §12.3).
func (w *worker) undoSend(sendID string) JobResult {
	w.outboxMu.Lock()

	entry, ok := w.outbox[sendID]
	if !ok || entry.submitted {
		w.outboxMu.Unlock()

		return JobResult{Err: ErrSendNotFound}
	}

	delete(w.outbox, sendID)
	w.outboxMu.Unlock()

	entry.stopTimer()

	return JobResult{Send: &SendResult{SendID: sendID}, DraftIdentity: &entry.draft}
}

// runSendUndo is undoSend on the caller's goroutine.
func (w *worker) runSendUndo(_ context.Context, j *Job) (JobResult, error) {
	select {
	case <-w.done:
		return JobResult{}, errWorkerStopped
	default:
	}

	return w.undoSend(j.SendID), nil
}

// buildMessage builds one representation with the shared identity and clock. The
// draft uses IncludeBcc and carries the forward-origin header; the wire copy drops
// Bcc; the Sent copy keeps Bcc but drops the draft-only forward header.
func (w *worker) buildMessage(
	d *DraftSave, attachments []compose.Attachment, includeBcc, includeForwarded bool, messageID string,
) (compose.Built, error) {
	m := d.Message
	m.MessageID = messageID
	if messageID == "" {
		m.MessageID = d.MessageID
	}

	m.Attachments = attachments

	return compose.Build(m, compose.Options{
		Now:                  w.cfg.Clock.Now(),
		IDs:                  w.ids,
		IncludeBcc:           includeBcc,
		IncludeForwardedFrom: includeForwarded,
		AttachmentMaxBytes:   w.cfg.AttachmentMaxBytes,
	})
}

// envelopeRecipients flattens To, Cc and Bcc into the SMTP envelope (the wire
// body carries no Bcc, so Bcc recipients exist only here, SPEC §12.3).
func envelopeRecipients(m compose.Message) []string {
	out := make([]string, 0, len(m.To)+len(m.Cc)+len(m.Bcc))

	for _, a := range append(append(append([]compose.Address{}, m.To...), m.Cc...), m.Bcc...) {
		if a.Addr != "" {
			out = append(out, a.Addr)
		}
	}

	return out
}

// sentRecipients is the To+Cc set counted as sent contacts (§12.4: "To+Cc
// counted").
func sentRecipients(m compose.Message) []store.Address {
	out := make([]store.Address, 0, len(m.To)+len(m.Cc))

	for _, a := range append(append([]compose.Address{}, m.To...), m.Cc...) {
		if a.Addr != "" {
			out = append(out, store.Address{Name: a.Name, Addr: a.Addr})
		}
	}

	return out
}

// armSend puts a built send on the outbox and starts its timer. The timer fires
// at the deadline on the injected clock and submits the message from its own
// goroutine, so an Undo Send window that ends while the loop is inside a long
// sync pass still submits at once: SMTP needs no IMAP connection (SPEC §12.3).
// The loop's dispatchDueSends stays as the backstop for an entry whose timer was
// skipped (a shutdown join was running when it fired). The timer is armed here,
// not in the goroutine, so a fake clock sees it before the job's reply.
func (w *worker) armSend(entry *outboxEntry) {
	timer := w.cfg.Clock.NewTimer(entry.deadline.Sub(w.cfg.Clock.Now()))

	w.outboxMu.Lock()
	w.outbox[entry.id] = entry
	w.outboxMu.Unlock()

	w.armWG.Add(1)

	go func() {
		defer w.armWG.Done()
		defer timer.Stop()

		select {
		case <-timer.Chan():
			if w.claimSend(entry) {
				go w.runSender(entry)
			}
		case <-entry.stop:
		case <-w.ctx.Done():
			// The worker is stopping; its final flush submits what is pending.
		}
	}()
}

// claimSend marks an entry submitted and registers its sender goroutine with
// sendWG. It reports false when the entry was undone, filed or already claimed,
// or when a shutdown join is waiting on sendWG (an Add must not race that Wait);
// the caller then does nothing and the loop's backstop or the flush takes over.
func (w *worker) claimSend(entry *outboxEntry) bool {
	w.outboxMu.Lock()
	defer w.outboxMu.Unlock()

	if w.outbox[entry.id] != entry || entry.submitted || w.joiningSenders {
		return false
	}

	entry.submitted = true

	w.sendWG.Add(1)

	return true
}

// claimForFlush marks an entry submitted for the shutdown flush, which submits it
// inline rather than through a sender goroutine. It reports false when the entry
// is gone or was already claimed.
func (w *worker) claimForFlush(entry *outboxEntry) bool {
	w.outboxMu.Lock()
	defer w.outboxMu.Unlock()

	if w.outbox[entry.id] != entry || entry.submitted {
		return false
	}

	entry.submitted = true

	return true
}

// pendingSends returns a snapshot of the entries not yet submitted.
func (w *worker) pendingSends() []*outboxEntry {
	w.outboxMu.Lock()
	defer w.outboxMu.Unlock()

	out := make([]*outboxEntry, 0, len(w.outbox))

	for _, entry := range w.outbox {
		if !entry.submitted {
			out = append(out, entry)
		}
	}

	return out
}

// dispatchDueSends hands every due entry to a sender goroutine, off the loop, so
// a slow server cannot stall IMAP (SPEC §12.3, plan §3). Each entry's own timer
// normally does this first; this is the backstop, and claimSend makes the two
// race-free.
func (w *worker) dispatchDueSends(now time.Time) {
	for _, entry := range w.pendingSends() {
		if now.Before(entry.deadline) || !w.claimSend(entry) {
			continue
		}

		go w.runSender(entry)
	}
}

// runSender submits one claimed entry and hands the outcome to the loop to file.
// It runs on its own goroutine, never the loop.
func (w *worker) runSender(e *outboxEntry) {
	defer w.sendWG.Done()

	err := w.submit(e, w.ctx)

	select {
	case w.sendDone <- sendOutcome{entry: e, err: err}:
		select {
		case w.sendNotify <- struct{}{}:
		default:
		}
	case <-w.done:
		// The worker ended before the loop could file this outcome. The message
		// may or may not have been delivered, and nobody will be told, so the log
		// is the only record (velo-5dw).
		w.logSendDropped(e, err)
	}
}

// stopArmed releases every outbox entry's timer goroutine and joins them, so a
// stopped worker leaves none behind. A send still pending is dropped with the
// in-memory outbox; its draft stays on the server (SPEC §12.3).
func (w *worker) stopArmed() {
	w.outboxMu.Lock()

	for _, entry := range w.outbox {
		entry.stopTimer()
	}

	w.outboxMu.Unlock()

	w.armWG.Wait()
}

// finishSend files a successfully submitted message on the loop, or keeps the
// draft and publishes the failure. Every path removes the entry and publishes a
// terminal `send` event.
func (w *worker) finishSend(ctx context.Context, out sendOutcome) {
	entry := out.entry

	w.outboxMu.Lock()
	delete(w.outbox, entry.id)
	w.outboxMu.Unlock()

	entry.stopTimer()

	if out.err != nil {
		w.publishSendFailure(entry, out.err)

		return
	}

	w.log.Info("worker: send submitted", "user_hash", w.hash, "send_id", entry.id,
		"draft_key", entry.draftKey, "host", w.params.SMTP.Host, "port", w.params.SMTP.Port,
		"recipients", len(entry.envelope), "size_bytes", len(entry.wire))

	w.fileSent(ctx, entry)

	w.publish(events.Event{Name: events.NameSend, Data: events.Send{
		SendID: entry.id, State: "sent",
	}})

	w.requestSync()
}

// publishSendFailure logs a refused send, then publishes the safe failure reason
// and its closed code and leaves the draft in place (SPEC §12.3, §18). The log
// line is the operator's only view of why (velo-5dw): it carries the stage, the
// endpoint, the classified reason and the sanitized cause, never a password, an
// address or message content (SPEC §16). The event also carries the draft copy's
// identity, so the SPA reopens the draft with the copy the send appended and
// supersedes it, rather than claiming a stale pre-send identity and manufacturing
// a duplicate (027 B3).
func (w *worker) publishSendFailure(entry *outboxEntry, err error) {
	f := classifySendFailure(err, w.sendSecrets())

	w.logSendFailure(entry, f, outcomeFailed)

	w.publish(events.Event{Name: events.NameSend, Data: events.Send{
		SendID: entry.id, State: "failed", Message: f.Message, Code: f.Code,
		Draft: sendDraftIdentity(entry.draft),
	}})
}

// The outcome a send failure's log record carries: failed, the user was told, or
// dropped, the worker ended before it could tell them.
const (
	outcomeFailed  = "failed"
	outcomeDropped = "dropped"
)

// logSendFailure writes the one structured line every failed send produces.
func (w *worker) logSendFailure(entry *outboxEntry, f *sendFailure, outcome string) {
	attrs := []any{
		"user_hash", w.hash,
		"send_id", entry.id,
		"draft_key", entry.draftKey,
		"draft_uid", entry.draft.UID,
		"outcome", outcome,
		"stage", f.Stage,
		"host", w.params.SMTP.Host,
		"port", w.params.SMTP.Port,
		"security", string(w.params.SMTP.Security),
		"reason", f.Reason,
		"code", f.Code,
		"error", f.Error(),
	}

	if f.SMTPCode != 0 {
		attrs = append(attrs, "smtp_code", f.SMTPCode)
	}

	if f.Enhanced != "" {
		attrs = append(attrs, "enhanced_code", f.Enhanced)
	}

	if f.Detail != "" {
		attrs = append(attrs, "detail", f.Detail)
	}

	if f.Size > 0 {
		attrs = append(attrs, "size_bytes", f.Size, "limit_bytes", f.Limit)
	}

	w.log.Log(context.Background(), f.Level, "worker: send failed", attrs...)
}

// logSendDropped records a finished submission nobody can be told about because
// the worker ended first. A failure goes through the same record as any refused
// send, marked outcome=dropped, so it carries the same fields; a success is logged
// as submitted (the draft may linger).
func (w *worker) logSendDropped(entry *outboxEntry, err error) {
	if err == nil {
		w.log.Warn("worker: send finished after the worker stopped", "user_hash", w.hash,
			"send_id", entry.id, "draft_key", entry.draftKey, "outcome", "submitted")

		return
	}

	w.logSendFailure(entry, classifySendFailure(err, w.sendSecrets()), outcomeDropped)
}

// sendSecrets lists every value a send failure's text must never carry: the IMAP
// and sending usernames and passwords.
func (w *worker) sendSecrets() []string {
	w.smtpMu.Lock()
	user, pass := w.smtpUsername, w.smtpPassword
	w.smtpMu.Unlock()

	secrets := []string{w.params.UserKey.Username, user, pass}

	if w.params.Password != nil {
		if imap, err := w.params.Password(); err == nil {
			secrets = append(secrets, imap)
		}
	}

	return keepSecrets(secrets)
}

// sendDraftIdentity returns the draft identity a failure event carries, or nil
// when the send appended no copy. A zero UID or empty Message-ID is not an
// identity, so the SPA falls back to a fresh save instead of claiming nothing
// (027 B3).
func sendDraftIdentity(d DraftIdentity) *events.SendDraft {
	if d.UID == 0 || d.MessageID == "" {
		return nil
	}

	return &events.SendDraft{MessageID: d.MessageID, UID: d.UID, UIDValidity: d.UIDValidity}
}

// submit opens one SMTP connection, checks the wire size against the advertised
// SIZE, authenticates when required and submits the transaction. It runs on a
// sender goroutine, never the loop. A failure comes back as a *sendFailure,
// classified here while the credentials are in scope to redact from its text.
func (w *worker) submit(entry *outboxEntry, ctx context.Context) error {
	if w.cfg.SMTPDialer == nil {
		return classifySendFailure(errNoSMTPDialer, nil)
	}

	sub := smtpc.Submission{From: entry.from, To: entry.envelope, Raw: entry.wire}

	secrets := []string{w.params.UserKey.Username}

	if w.smtpAuthRequired() {
		user, pass, err := w.smtpCredentials()
		if err != nil {
			return classifySendFailure(err, nil)
		}

		sub.Auth = true
		sub.Username = user
		sub.Password = pass
		secrets = append(secrets, user, pass)
	}

	secrets = keepSecrets(secrets)

	sess, err := w.cfg.SMTPDialer.Open(ctx, w.params.SMTP)
	if err != nil {
		return classifySendFailureIn(ctx, err, secrets)
	}

	defer func() { _ = sess.Close() }()

	if maxSize := sess.MaxSize(); maxSize > 0 && int64(len(entry.wire)) > maxSize {
		f := classifySendFailure(&smtpc.Error{Stage: smtpc.StageMailFrom, Kind: smtpc.ErrTooLarge}, secrets)
		f.Size, f.Limit = int64(len(entry.wire)), maxSize

		return f
	}

	if err := sess.Submit(ctx, sub); err != nil {
		f := classifySendFailureIn(ctx, err, secrets)
		if f.Code == events.SendFailureTooLarge {
			f.Size, f.Limit = int64(len(entry.wire)), sess.MaxSize()
		}

		return f
	}

	return nil
}

// minSecretLen is the shortest secret worth redacting from a log line: a shorter
// one would garble the text it is replaced in for no protection.
const minSecretLen = 3

// keepSecrets drops values too short to redact usefully.
func keepSecrets(in []string) []string {
	out := make([]string, 0, len(in))

	for _, s := range in {
		if len(s) >= minSecretLen {
			out = append(out, s)
		}
	}

	return out
}

// smtpAuthRequired reports whether this endpoint must authenticate: always for a
// user's own server, and for the operator's default only when smtp.auth is set.
func (w *worker) smtpAuthRequired() bool {
	return w.cfg.SMTPAuth || !w.params.SMTP.Trusted
}

// smtpCredentials returns the submission username and password. A separate SMTP
// login and password set on this session each win independently; whichever is
// not set falls back to the IMAP one (SPEC §5.6). The error is
// errCredentialsUnavailable when the IMAP password is needed and cannot be read;
// its cause is dropped on purpose, because a password error chain is never
// rendered (P2), and the failure log says "credentials_unavailable".
func (w *worker) smtpCredentials() (string, string, error) {
	w.smtpMu.Lock()
	user := w.smtpUsername
	separate := w.smtpPassword
	set := w.smtpSet
	w.smtpMu.Unlock()

	if user == "" {
		user = w.params.UserKey.Username
	}

	if set {
		return user, separate, nil
	}

	if w.params.Password == nil {
		return "", "", errCredentialsUnavailable
	}

	pass, err := w.params.Password()
	if err != nil {
		return "", "", errCredentialsUnavailable
	}

	return user, pass, nil
}

// setSMTPCredentials replaces (or clears) the worker's in-memory SMTP login and
// password, so PUT/DELETE /api/smtp_credentials takes effect without a restart
// while other browsers keep their sealed copy until next sign-in (SPEC §5.6).
func (w *worker) setSMTPCredentials(username, password string, set bool) {
	w.smtpMu.Lock()
	w.smtpUsername = username
	w.smtpPassword = password
	w.smtpSet = set
	w.smtpMu.Unlock()
}

// setSMTPUsername replaces only the worker's in-memory SMTP login, leaving the
// separate password and its "set" flag alone (SPEC §5.6, velo-bf4).
func (w *worker) setSMTPUsername(username string) {
	w.smtpMu.Lock()
	w.smtpUsername = username
	w.smtpMu.Unlock()
}

// adoptStart hands a live worker the separate sending login and password a later
// start carries, so a sign-in or first-request Ensure whose worker is already
// running still sends with the right credential rather than the IMAP one (SPEC
// §5.6, review B1). It only ever upgrades: a start without a separate login or
// password leaves the running worker alone, because clearing them is the
// credentials route's job and an omitted field must not silently drop a
// configured one.
func (w *worker) adoptStart(p StartParams) {
	havePassword := p.SMTPPasswordSet && p.SMTPPassword != nil
	if p.SMTPUsername == "" && !havePassword {
		return
	}

	var pass string

	if havePassword {
		var err error

		pass, err = p.SMTPPassword()
		if err != nil {
			w.log.Warn("worker: smtp password unavailable", "user_hash", w.hash)

			return
		}
	}

	w.smtpMu.Lock()
	defer w.smtpMu.Unlock()

	if p.SMTPUsername != "" {
		w.smtpUsername = p.SMTPUsername
	}

	if havePassword {
		w.smtpPassword = pass
		w.smtpSet = true
	}
}

// fileSent performs §12.4's after-send work on the loop: the Sent copy (unless
// the server files it), the \Answered/$Forwarded flag on the original, the
// verified draft delete and, when nothing is filed, the recipient counters. A
// step that fails is logged and skipped: the message is already delivered, so a
// stale draft or an unflagged original is acceptable while a second send is not
// (SPEC §12.3).
func (w *worker) fileSent(ctx context.Context, entry *outboxEntry) {
	filed := false

	err := w.withForeground(ctx, func(sess imapc.Session) error {
		if w.shouldFileSent(sess) {
			if ferr := w.appendSentCopy(ctx, sess, entry); ferr != nil {
				w.log.Warn("worker: file sent copy", "user_hash", w.hash, "error", ferr)
			} else {
				filed = true
			}
		}

		w.flagOriginal(ctx, sess, entry)
		w.deleteSentDraft(ctx, sess, entry)

		return nil
	})
	if err != nil {
		w.log.Warn("worker: after-send filing", "user_hash", w.hash, "error", err)
	}

	// The filed Sent copy is counted by ingest when it is read back (folder
	// direction, once per Message-ID), so only the unfiled case is counted here,
	// which avoids a double bump (P1).
	if !filed && len(entry.recipients) > 0 {
		if rerr := w.cache.RecordAddresses(ctx, entry.recipients, true, w.cfg.Clock.Now()); rerr != nil {
			w.log.Warn("worker: record sent addresses", "user_hash", w.hash, "error", rerr)
		}
	}
}

// shouldFileSent applies saves_sent against the live session's capabilities
// (plan-review note 2): "auto" files unless the server is Gmail (X-GM-EXT-1),
// which files its own.
func (w *worker) shouldFileSent(sess imapc.Session) bool {
	switch w.cfg.SMTPSavesSent {
	case SavesSentAlways:
		return true
	case SavesSentNever:
		return false
	default:
		return !hasRawCap(sess.Capabilities().Raw, "X-GM-EXT-1")
	}
}

// appendSentCopy APPENDs the Bcc-bearing message to the Sent folder with \Seen. A
// mailbox with no Sent role is skipped (nothing to file into).
func (w *worker) appendSentCopy(ctx context.Context, sess imapc.Session, entry *outboxEntry) error {
	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return err
	}

	name := ""

	for _, f := range folders {
		if f.Role != nil && *f.Role == store.RoleSent {
			name = f.Name
			break
		}
	}

	if name == "" {
		return nil
	}

	if _, err := sess.Append(ctx, name, entry.sent, []imapc.Flag{imapc.FlagSeen}, w.cfg.Clock.Now()); err != nil {
		return err
	}

	return nil
}

// flagOriginal sets \Answered (a reply) or $Forwarded (a forward) on every cached
// copy of the original. A missing original is fine; an already-answered reply is
// skipped (plan §3). $Forwarded is set only where the folder permits keywords
// (SPEC §8.4, §12.4).
func (w *worker) flagOriginal(ctx context.Context, sess imapc.Session, entry *outboxEntry) {
	target := entry.forwardedFrom
	flag := imapc.Flag("$Forwarded")

	if target == "" {
		target = entry.inReplyTo
		flag = imapc.FlagAnswered
	}

	if target == "" {
		return
	}

	copies, err := w.cache.MessagesByMessageID(ctx, target)
	if err != nil {
		return
	}

	for _, cp := range copies {
		// Never re-flag a message already marked in the foldered copy. \Answered is
		// a system flag; $Forwarded is a keyword, which the cache stores in a
		// separate column, so each list is checked for its own case.
		if msg, merr := w.cache.Message(ctx, cp.ID); merr == nil && flagPresent(msg, string(flag)) {
			continue
		}

		data, serr := sess.Select(ctx, cp.Folder, nil)
		if serr != nil {
			continue
		}

		if string(flag) == "$Forwarded" && !keywordPermitted(data) {
			continue
		}

		if serr := sess.Store(ctx, imapc.UIDs(imapc.UID(cp.UID)), imapc.FlagOpAdd, []imapc.Flag{flag}); serr != nil {
			continue
		}

		_ = w.cache.UpdateFlags(ctx, []int64{cp.ID}, true, []string{string(flag)})
	}
}

// keywordPermitted reports whether a SELECT's permanent flags allow an arbitrary
// keyword (\*).
func keywordPermitted(data imapc.SelectData) bool {
	for _, f := range data.PermanentFlags {
		if f == imapc.FlagWildcard {
			return true
		}
	}

	return false
}

// deleteSentDraft deletes the draft copy this send appended, using the same
// verified-delete rule as a save (SPEC §12.1): a vanished or changed copy is left
// alone.
func (w *worker) deleteSentDraft(ctx context.Context, sess imapc.Session, entry *outboxEntry) {
	if entry.draft.UID == 0 {
		return
	}

	folders, err := w.cache.Folders(ctx)
	if err != nil {
		return
	}

	name := ""

	for _, f := range folders {
		if f.Role != nil && *f.Role == store.RoleDrafts {
			name = f.Name
			break
		}
	}

	if name == "" {
		return
	}

	if _, err := w.deleteReplacedDraft(ctx, sess, name, entry.draft, entry.messageID); err != nil {
		w.log.Warn("worker: delete sent draft", "user_hash", w.hash, "error", err)
	}
}

// flagPresent reports whether a cached message already carries flag. A system
// flag (\Answered) lives in the flags column and a keyword ($Forwarded) in the
// keyword column, so the right list is chosen rather than assuming one holds
// both (SPEC §8.4).
func flagPresent(msg store.CachedMessage, flag string) bool {
	if strings.HasPrefix(flag, `\`) {
		return flagListHas(msg.Flags, flag)
	}

	return flagListHas(msg.Keywords, flag)
}

// flagListHas reports whether list carries want (case-insensitive).
func flagListHas(list []string, want string) bool {
	for _, got := range list {
		if strings.EqualFold(got, want) {
			return true
		}
	}

	return false
}

// flushRequest asks the loop to submit its pending sends now (a shutdown
// flush). It carries the caller's budget, so the submit itself — not only the
// channel hand-off — is bounded: a silent submission endpoint cannot hold the
// process past the §17 shutdown budget.
type flushRequest struct {
	ctx context.Context
	ack chan struct{}
}

// flushSendsNow submits every remaining pending send immediately, filing each as
// it completes (SPEC §12.3: graceful shutdown submits pending sends rather than
// holding them; a worker stop with sends pending submits now). It runs on the loop
// during shutdown, so a body it needs is still open. Each submission is bounded by
// ctx and by shutdownFlushTimeout, so a slow or silent server fails the send (and
// keeps the draft) instead of hanging the exit; a send that never got its turn is
// left pending for the next flush. It then joins any in-flight sender goroutines.
func (w *worker) flushSendsNow(ctx context.Context) {
	deadlineCtx, cancel := w.flushContext(ctx)
	defer cancel()

	for _, entry := range w.pendingSends() {
		if deadlineCtx.Err() != nil {
			// The drain budget is spent. Leave the rest pending: the caller either
			// retries (Manager.FlushSends) or the process is exiting, and a kept
			// draft is the safe outcome (SPEC §12.3).
			w.log.Warn("worker: shutdown flush ran out of budget", "user_hash", w.hash)

			break
		}

		if !w.claimForFlush(entry) {
			continue
		}

		out := sendOutcome{entry: entry, err: w.submit(entry, deadlineCtx)}
		w.finishSend(deadlineCtx, out)
	}

	w.joinSenders(deadlineCtx)
}

// setCloseFlushContext records Manager.Close's remaining drain budget, so the
// worker's deferred final flush is bounded by the same deadline as the rest of
// the shutdown rather than by shutdownFlushTimeout alone (review B2). It is set
// before the worker is cancelled and read once by run's deferred flush.
func (w *worker) setCloseFlushContext(ctx context.Context) {
	w.closeFlushMu.Lock()
	w.closeFlushCtx = ctx
	w.closeFlushMu.Unlock()
}

// closeFlushContext returns the budget Manager.Close handed over, or
// context.Background() when Close did not set one (a bare Stop or an idle stop),
// so flushContext falls back to shutdownFlushTimeout.
func (w *worker) closeFlushContext() context.Context {
	w.closeFlushMu.Lock()
	defer w.closeFlushMu.Unlock()

	if w.closeFlushCtx == nil {
		return context.Background()
	}

	return w.closeFlushCtx
}

// flushContext bounds the whole shutdown flush: the caller's deadline when it is
// sooner, otherwise shutdownFlushTimeout from the injected clock.
func (w *worker) flushContext(ctx context.Context) (context.Context, context.CancelFunc) {
	return boundedContext(ctx, w.cfg.Clock, shutdownFlushTimeout)
}

// errBudgetSpent is the cancellation cause boundedContext records when its
// budget elapses, as opposed to its parent ending. budgetError reads it so a
// timeout is distinguishable from a shutdown cancel.
var errBudgetSpent = errors.New("worker: time budget spent")

// boundedContext derives a context from parent that ends when parent does or
// when budget elapses on the injected clock, whichever is sooner. It reads no
// wall clock (TESTING §4.5) and its watcher goroutine exits on cancel, so callers
// stay goleak-clean. A budget expiry cancels with errBudgetSpent as the cause
// (ctx.Err() is still context.Canceled), so budgetError can tell it from the
// parent ending.
func boundedContext(parent context.Context, clock Clock, budget time.Duration) (context.Context, context.CancelFunc) {
	if deadline, ok := parent.Deadline(); ok {
		if remaining := deadline.Sub(clock.Now()); remaining < budget {
			budget = remaining
		}
	}

	if budget <= 0 {
		// Already spent: a cancelled context whose watcher never starts.
		ctx, cancel := context.WithCancelCause(parent)
		cancel(nil)

		return ctx, func() {}
	}

	ctx, cancel := context.WithCancelCause(parent)

	timer := clock.NewTimer(budget)

	go func() {
		select {
		case <-timer.Chan():
			cancel(errBudgetSpent)
		case <-ctx.Done():
		}
	}()

	return ctx, func() {
		timer.Stop()
		cancel(nil)
	}
}

// budgetError reports err as a budget timeout (wrapping context.DeadlineExceeded)
// when ctx, a boundedContext, ended because its budget elapsed while the parent
// was still live. Any other error, including the bare cancel of a shutdown,
// passes through unchanged. Call it before the context's cancel func, which
// would overwrite the cause.
func budgetError(ctx context.Context, what string, budget time.Duration, err error) error {
	if err == nil || !errors.Is(err, context.Canceled) || !errors.Is(context.Cause(ctx), errBudgetSpent) {
		return err
	}

	return fmt.Errorf("worker: %s exceeded %s: %w", what, budget, context.DeadlineExceeded)
}

// joinSenders waits for in-flight sender goroutines, filing each as it finishes,
// or gives up when ctx's budget ends so a wedged server cannot outlive shutdown
// (SPEC §17). It must not run while the loop is also reading sendDone; only the
// shutdown path calls it.
func (w *worker) joinSenders(ctx context.Context) {
	// While this join waits on sendWG, no timer goroutine may claim a send: an Add
	// racing a Wait is a WaitGroup misuse. An entry skipped here is submitted by
	// the flush or the loop's backstop.
	w.outboxMu.Lock()
	w.joiningSenders = true
	w.outboxMu.Unlock()

	defer func() {
		w.outboxMu.Lock()
		w.joiningSenders = false
		w.outboxMu.Unlock()
	}()

	done := make(chan struct{})

	go func() {
		w.sendWG.Wait()
		close(done)
	}()

	for {
		select {
		case out := <-w.sendDone:
			w.finishSend(ctx, out)
		case <-done:
			// Drain anything that arrived between Wait returning and this branch.
			for {
				select {
				case out := <-w.sendDone:
					w.finishSend(ctx, out)
				default:
					return
				}
			}
		case <-ctx.Done():
			// The budget is spent: a sender still running is aborted by the same
			// deadline on its own submission and publishes its failure.
			w.log.Warn("worker: shutdown flush incomplete", "user_hash", w.hash)

			return
		}
	}
}

// drainSendDone files every finished submission queued since the last pass and
// reports whether any did, so the loop can treat the filing as activity and
// re-run its deadline arithmetic. It runs only on the loop goroutine.
func (w *worker) drainSendDone() bool {
	drained := false

	for {
		select {
		case out := <-w.sendDone:
			w.finishSend(w.ctx, out)
			drained = true
		default:
			return drained
		}
	}
}

// nextSendDeadline returns the earliest deadline among entries not yet submitted,
// or the zero time when none is pending.
func (w *worker) nextSendDeadline() time.Time {
	var earliest time.Time

	for _, entry := range w.pendingSends() {
		if earliest.IsZero() || entry.deadline.Before(earliest) {
			earliest = entry.deadline
		}
	}

	return earliest
}

// flushAsync asks the loop to submit pending sends now and waits for it, so
// Manager.FlushSends is loop-safe. ctx bounds the hand-off *and* the submit; it
// returns false if ctx ended before the flush acknowledged.
func (w *worker) flushAsync(ctx context.Context) bool {
	req := flushRequest{ctx: ctx, ack: make(chan struct{})}

	select {
	case w.flushCh <- req:
	case <-w.done:
		return false
	case <-ctx.Done():
		return false
	}

	select {
	case <-req.ack:
		return true
	case <-w.done:
		return false
	case <-ctx.Done():
		return false
	}
}
