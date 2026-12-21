package api

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"time"

	"velo/internal/auth"
	"velo/internal/compose"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the send surface (025, SPEC §12.3, §5.6, §14.2):
// POST /api/drafts/{key}/send, POST /api/sends/{id}/undo, PUT and DELETE
// /api/smtp_credentials, plus the GET /api/session SMTP flag (session.go).
//
// The send handler full-saves first (P1), arms the outbox with the user's Undo
// Send delay, and answers {send_id, deadline} before any SMTP transaction. Undo
// is the synchronous counterpart. The credentials pair re-seals this session's
// secret and updates the live worker, so sending picks up a change without a
// restart while other browsers keep their sealed copy until next sign-in.

// sendResponse is POST /api/drafts/{key}/send's answer.
type sendResponse struct {
	SendID   string `json:"send_id"`
	Deadline string `json:"deadline"`
}

// sendUndoResponse is POST /api/sends/{id}/undo's answer: the draft to reopen.
type sendUndoResponse struct {
	MessageID   string `json:"message_id"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uidValidity"`
}

// smtpCredentialsRequest is PUT /api/smtp_credentials' body. A blank username
// means "same as IMAP username" and a blank password "same as IMAP password";
// at least one must be set. A password that is omitted (or null) is the "keep the
// saved password" mode: only the login changes, because the server never returns
// the password and so a client editing the login cannot resend it (velo-bf4).
type smtpCredentialsRequest struct {
	Username string  `json:"username"`
	Password *string `json:"password"`
}

// isDraftSendPath reports whether p is /api/drafts/{key}/send.
func isDraftSendPath(p string) bool {
	if !strings.HasPrefix(p, "/api/drafts/") || !strings.HasSuffix(p, "/send") {
		return false
	}

	rest := strings.TrimSuffix(strings.TrimPrefix(p, "/api/drafts/"), "/send")

	return rest != "" && !strings.Contains(rest, "/")
}

// isSendUndoPath reports whether p is /api/sends/{id}/undo.
func isSendUndoPath(p string) bool {
	if !strings.HasPrefix(p, "/api/sends/") || !strings.HasSuffix(p, "/undo") {
		return false
	}

	rest := strings.TrimSuffix(strings.TrimPrefix(p, "/api/sends/"), "/undo")

	return rest != "" && !strings.Contains(rest, "/")
}

// serveDraftSendRoute dispatches POST /api/drafts/{key}/send.
func (s *server) serveDraftSendRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeMethodNotAllowed(w, r, http.MethodPost)

		return
	}

	s.serveProtectedAPI(w, r, http.HandlerFunc(s.postSend))
}

// serveSendUndoRoute dispatches POST /api/sends/{id}/undo.
func (s *server) serveSendUndoRoute(w http.ResponseWriter, r *http.Request) {
	if r.Method != http.MethodPost {
		s.writeMethodNotAllowed(w, r, http.MethodPost)

		return
	}

	s.serveProtectedAPI(w, r, http.HandlerFunc(s.postSendUndo))
}

// serveSMTPCredentialsRoute dispatches PUT and DELETE on /api/smtp_credentials.
func (s *server) serveSMTPCredentialsRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodPut:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.putSMTPCredentials))
	case http.MethodDelete:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.deleteSMTPCredentials))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodPut, http.MethodDelete)
	}
}

// postSend handles POST /api/drafts/{key}/send: it full-saves, arms the outbox
// with the user's Undo Send delay and returns the send id and deadline (SPEC
// §12.3). It never waits for the SMTP transaction.
func (s *server) postSend(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	key, ok := s.draftSendKey(w, r)
	if !ok {
		return
	}

	var body draftSaveRequest
	if err := decodeJSONBody(r, &body); err != nil {
		s.writeInvalidRequest(w, "The message couldn't be read.")

		return
	}

	// The send full-saves, so the same validation a save applies runs first
	// (SPEC §12.3 step 1).
	body.Full = true

	settings, err := s.deps.Accounts.Settings(r.Context(), user.ID)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	from, ok := s.draftSender(w, user, settings)
	if !ok {
		return
	}

	msg, ok := s.draftMessageFromRequest(w, from, body)
	if !ok {
		return
	}

	messageID, ok := s.draftMessageID(w, body.MessageID)
	if !ok {
		return
	}

	msg.MessageID = messageID

	forwardedFrom, ok := s.draftMessageID(w, body.ForwardedFrom)
	if !ok {
		return
	}

	msg.ForwardedFrom = forwardedFrom

	save := &worker.DraftSave{
		Key:         key,
		Message:     msg,
		Full:        true,
		MessageID:   messageID,
		Attachments: draftAttachmentsFromRequest(body.Attachments),
	}

	if body.Replace != nil {
		replaceID, ok := s.draftMessageID(w, body.Replace.MessageID)
		if !ok {
			return
		}

		save.Replace = worker.DraftIdentity{
			UID:         body.Replace.UID,
			UIDValidity: body.Replace.UIDValidity,
			MessageID:   replaceID,
		}
	}

	delay := undoDelay(settings)

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	res, err := s.deps.Workers.Submit(r.Context(), user.ID, worker.NewSendJob(save, delay), ensure)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}

		if errors.Is(err, worker.ErrNoWorker) {
			s.writeSyncing(w, r)

			return
		}

		s.writeInternal(w, r, err)

		return
	}

	if res.Err != nil {
		s.writeSendError(w, r, res.Err)

		return
	}

	if res.Send == nil {
		s.writeInternal(w, r, errors.New("api: send returned no id"))

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, sendResponse{
		SendID:   res.Send.SendID,
		Deadline: res.Send.Deadline.UTC().Format(time.RFC3339Nano),
	})
}

// postSendUndo handles POST /api/sends/{id}/undo: it cancels an armed send before
// its deadline and returns the draft to reopen. At or after the deadline, or for
// an unknown id, it is a 404 (SPEC §12.3).
func (s *server) postSendUndo(w http.ResponseWriter, r *http.Request) {
	sendID := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/sends/"), "/undo")
	if !validDraftKey(sendID) {
		s.writeSendNotFound(w, r)

		return
	}

	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	res, err := s.deps.Workers.Submit(r.Context(), user.ID, worker.NewSendUndoJob(sendID), ensure)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return
		}

		if errors.Is(err, worker.ErrNoWorker) {
			// With no worker the outbox is already gone (a crash or a restart),
			// so the send cannot be undone.
			s.writeSendNotFound(w, r)

			return
		}

		s.writeInternal(w, r, err)

		return
	}

	if res.Err != nil {
		s.writeSendError(w, r, res.Err)

		return
	}

	if res.DraftIdentity == nil {
		s.writeSendNotFound(w, r)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, sendUndoResponse{
		MessageID:   res.DraftIdentity.MessageID,
		UID:         res.DraftIdentity.UID,
		UIDValidity: res.DraftIdentity.UIDValidity,
	})
}

// putSMTPCredentials handles PUT /api/smtp_credentials: it replaces this
// session's separate SMTP login and (re-sealed) password, updates the live worker
// and persists them per user so other browsers roam to them (SPEC §5.6).
func (s *server) putSMTPCredentials(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	var body smtpCredentialsRequest
	if err := decodeJSONBody(r, &body); err != nil {
		s.writeInvalidRequest(w, "Those credentials couldn't be read.")

		return
	}

	username, err := auth.NormalizeSMTPUsername(body.Username, user.Key.Username)
	if err != nil {
		s.writeInvalidRequest(w, "That sending username isn't valid.")

		return
	}

	if body.Password == nil {
		s.keepSMTPPassword(w, r, sess, user, username)

		return
	}

	var password *string

	if strings.TrimSpace(*body.Password) != "" {
		password = body.Password
	}

	if username == "" && password == nil {
		s.writeInvalidRequest(w, "Please enter a sending username or password.")

		return
	}

	cookie, ok := s.sessionCookie(w, r)
	if !ok {
		return
	}

	if err := s.deps.Auth.UpdateSMTPCredentials(r.Context(), cookie, username, password); err != nil {
		if errors.Is(err, auth.ErrSignedOut) {
			s.writeSignedOut(w, r)

			return
		}

		s.writeInternal(w, r, err)

		return
	}

	// Take effect without a restart, for this worker (SPEC §5.6).
	if password != nil {
		s.deps.Workers.SetSMTPCredentials(user.ID, username, *password, true)
	} else {
		s.deps.Workers.SetSMTPCredentials(user.ID, username, "", false)
	}

	if err := s.saveRoamingCredentials(r.Context(), sess, user, username, password); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// saveRoamingCredentials persists the credentials just applied to the session in
// the per-user store (SPEC §5.6). The key in the user's mailbox is only needed for
// a password, so a login alone never touches the mailbox. A key store that cannot
// be reached is not an error here: the session keeps the credentials, and GET
// /api/session reports smtpRoaming false.
func (s *server) saveRoamingCredentials(
	ctx context.Context, sess authResult, user store.User, username string, password *string,
) error {
	if s.deps.Roaming == nil {
		return nil
	}

	var imapPassword string

	if password != nil {
		var err error

		if imapPassword, err = sess.auth.IMAPPassword(); err != nil {
			return fmt.Errorf("api: read imap password: %w", err)
		}
	}

	return s.deps.Roaming.Save(ctx, user, imapPassword, username, password)
}

// keepSMTPPassword is PUT /api/smtp_credentials with the password omitted: it
// changes only the separate login and leaves the saved password, in the session
// row, the live worker and the per-user store, untouched (velo-bf4). With no saved
// password and a blank login there is nothing to keep, which is the same 400 an
// empty replace gets.
func (s *server) keepSMTPPassword(
	w http.ResponseWriter, r *http.Request, sess authResult, user store.User, username string,
) {
	passwordSet := sess.auth.SMTPPasswordSet

	if username == "" && !passwordSet {
		s.writeInvalidRequest(w, "Please enter a sending username or password.")

		return
	}

	cookie, ok := s.sessionCookie(w, r)
	if !ok {
		return
	}

	if err := s.deps.Auth.UpdateSMTPUsername(r.Context(), cookie, username); err != nil {
		if errors.Is(err, auth.ErrSignedOut) {
			s.writeSignedOut(w, r)

			return
		}

		s.writeInternal(w, r, err)

		return
	}

	s.deps.Workers.SetSMTPUsername(user.ID, username)

	// A session password that never reached the per-user store (credentials from
	// before roaming, or a sign-in's Advanced fields) stays session-only: storing
	// the new login alone would send other browsers out with it and the IMAP
	// password. It roams once the password is saved again.
	if s.deps.Roaming != nil && (!passwordSet || len(user.SMTPBlob) > 0) {
		if err := s.deps.Roaming.SaveUsername(r.Context(), user.ID, username); err != nil {
			s.writeInternal(w, r, err)

			return
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// deleteSMTPCredentials handles DELETE /api/smtp_credentials: it clears this
// session's and the user's separate SMTP login and password, returning them to
// "same as IMAP" (SPEC §5.6). The key message in the user's mailbox stays.
func (s *server) deleteSMTPCredentials(w http.ResponseWriter, r *http.Request) {
	_, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	cookie, ok := s.sessionCookie(w, r)
	if !ok {
		return
	}

	if err := s.deps.Auth.UpdateSMTPCredentials(r.Context(), cookie, "", nil); err != nil {
		if errors.Is(err, auth.ErrSignedOut) {
			s.writeSignedOut(w, r)

			return
		}

		s.writeInternal(w, r, err)

		return
	}

	s.deps.Workers.SetSMTPCredentials(user.ID, "", "", false)

	if s.deps.Roaming != nil {
		if err := s.deps.Roaming.Clear(r.Context(), user.ID); err != nil {
			s.writeInternal(w, r, err)

			return
		}
	}

	w.WriteHeader(http.StatusNoContent)
}

// draftSendKey extracts and validates the {key} segment of
// /api/drafts/{key}/send. A malformed key is a 400 (spec's "bad key").
func (s *server) draftSendKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimSuffix(strings.TrimPrefix(r.URL.Path, "/api/drafts/"), "/send")

	if !validDraftKey(key) {
		s.writeInvalidRequest(w, "That draft key is not valid.")

		return "", false
	}

	return key, true
}

// sessionCookie returns the request's session cookie value, or writes the
// signed-out 401.
func (s *server) sessionCookie(w http.ResponseWriter, r *http.Request) (string, bool) {
	cookie, err := r.Cookie(auth.CookieName)
	if err != nil {
		s.writeSignedOut(w, r)

		return "", false
	}

	return cookie.Value, true
}

// undoDelay returns the Undo Send delay from the user's settings, defaulting to 5
// seconds when unset (SPEC §12.3 step 2).
func undoDelay(settings store.Settings) time.Duration {
	secs := settings.UndoSendSeconds
	if secs <= 0 {
		secs = 5
	}

	return time.Duration(secs) * time.Second
}

// writeSendError maps a worker send sentinel onto the closed §14.1 codes (P2: a
// mail server's own text never forwards).
func (s *server) writeSendError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, worker.ErrSendNotFound):
		s.writeSendNotFound(w, r)
	case errors.Is(err, worker.ErrSendNoRecipients):
		s.writeInvalidRequest(w, "Add at least one recipient before sending.")
	case errors.Is(err, worker.ErrDraftUploadMissing):
		s.writeInvalidRequest(w, "One of the attachments is no longer available. Please attach it again.")
	case errors.Is(err, worker.ErrDraftUploadInvalid):
		s.writeInvalidRequest(w, "One of the attachments is not valid. Please attach it again.")
	case errors.Is(err, compose.ErrNoSender), errors.Is(err, compose.ErrBadSender),
		errors.Is(err, compose.ErrUnmintableID):
		s.writeInvalidRequest(w, "Vélo can't use this account's address to write mail.")
	case errors.Is(err, compose.ErrBadMessageID):
		s.writeInvalidRequest(w, "That draft's message id is not valid.")
	case isTooLarge(err):
		limit, actual := tooLargeNumbers(err)
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusRequestEntityTooLarge, Code: "too_large",
			Message: "This message is too large to send (" + sizePair(limit, actual) + ").",
		})
	default:
		s.apiLogger().Error("api: send failed", userLogAttrs(r, "path", logPath(r.URL.Path), "error", err)...)
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusBadGateway, Code: "mail_server_error",
			Message: "The mail server couldn't send this message. It's still in Drafts.",
		})
	}
}

// writeSendNotFound writes the 404 for an unknown or already-submitted send id
// (SPEC §12.3).
func (s *server) writeSendNotFound(w http.ResponseWriter, r *http.Request) {
	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusNotFound, Code: "not_found", Message: "That send is no longer pending.",
	})
}
