package api

import (
	"context"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/mail"
	"strconv"
	"strings"

	"velo/internal/compose"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file serves the drafts endpoints (024, SPEC §12.1, §14.2):
// PUT /api/drafts/{key}, DELETE /api/drafts/{key} and GET /api/drafts/{id}.
//
// The {key} PUT/DELETE path segment is a client-minted opaque draft key: the
// server only checks its shape and derives no path, query or log line from it.
// The GET path segment is a cache row id — a different id space on the same
// prefix, kept distinct by method (plan-review note 7). From is filled here from
// the account address and the settings display name, so the SPA can never mail
// as someone else (P4); a request carries no From at all.

// maxDraftKeyLen bounds a client-minted draft key.
const maxDraftKeyLen = 128

// draftAddressJSON is one recipient on the wire.
type draftAddressJSON struct {
	Name string `json:"name"`
	Addr string `json:"addr"`
}

// draftIdentityJSON is the server copy a save supersedes or a discard targets.
type draftIdentityJSON struct {
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uidValidity"`
	MessageID   string `json:"messageId"`
}

// draftAttachmentJSON is one attachment reference: an upload id and its
// displayed name and type.
type draftAttachmentJSON struct {
	UploadID string `json:"uploadId"`
	Name     string `json:"name"`
	Type     string `json:"type"`
}

// draftBodyJSON is the compose body.
type draftBodyJSON struct {
	HTML  string `json:"html"`
	Text  string `json:"text"`
	Plain bool   `json:"plain"`
}

// draftSaveRequest is the PUT /api/drafts/{key} body. It carries no From.
type draftSaveRequest struct {
	MessageID  string             `json:"messageId"`
	Replace    *draftIdentityJSON `json:"replace"`
	To         []draftAddressJSON `json:"to"`
	Cc         []draftAddressJSON `json:"cc"`
	Bcc        []draftAddressJSON `json:"bcc"`
	Subject    string             `json:"subject"`
	Body       draftBodyJSON      `json:"body"`
	InReplyTo  string             `json:"inReplyTo"`
	References []string           `json:"references"`
	// ForwardedFrom is the original message's Message-ID for a forward (SPEC
	// §12.4); it rides the draft so reopening keeps the $Forwarded link.
	ForwardedFrom string                `json:"forwardedFrom"`
	Attachments   []draftAttachmentJSON `json:"attachments"`
	Full          bool                  `json:"full"`
}

// draftIdentityResponse is the identity the next save must send.
type draftIdentityResponse struct {
	UID                uint32 `json:"uid"`
	UIDValidity        uint32 `json:"uidValidity"`
	MessageID          string `json:"messageId"`
	OmittedAttachments bool   `json:"omittedAttachments"`
	Duplicate          bool   `json:"duplicate"`
}

// draftSaveResponse wraps the saved draft's identity.
type draftSaveResponse struct {
	Draft draftIdentityResponse `json:"draft"`
}

// draftAttachmentResponse is one attachment on a parsed draft.
type draftAttachmentResponse struct {
	Part     string `json:"part"`
	Name     string `json:"name"`
	Type     string `json:"type"`
	Size     int64  `json:"size"`
	UploadID string `json:"uploadId,omitempty"`
}

// draftParseResponse is the GET /api/drafts/{id} answer: the compose state the
// draft carries, with its attachments as in-place part refs and the identity a
// reopened window must supersede on its next save.
type draftParseResponse struct {
	UID           uint32                    `json:"uid"`
	UIDValidity   uint32                    `json:"uidValidity"`
	MessageID     string                    `json:"messageId"`
	To            []draftAddressJSON        `json:"to"`
	Cc            []draftAddressJSON        `json:"cc"`
	Bcc           []draftAddressJSON        `json:"bcc"`
	Subject       string                    `json:"subject"`
	Body          draftBodyJSON             `json:"body"`
	InReplyTo     string                    `json:"inReplyTo"`
	References    []string                  `json:"references"`
	ForwardedFrom string                    `json:"forwardedFrom"`
	Attachments   []draftAttachmentResponse `json:"attachments"`
	// PendingAttachments are the uploads a size-gated autosave omitted (037 B4).
	PendingAttachments []draftAttachmentResponse `json:"pendingAttachments,omitempty"`
}

// isDraftPath reports whether p is /api/drafts/{seg} (one segment, no deeper).
func isDraftPath(p string) bool {
	if !strings.HasPrefix(p, "/api/drafts/") {
		return false
	}

	rest := strings.TrimPrefix(p, "/api/drafts/")

	return rest != "" && !strings.Contains(rest, "/")
}

// serveDraftRoute dispatches /api/drafts/{seg} by method: GET parses a cache row
// id back into compose state; PUT saves and DELETE discards a client-minted key
// (plan-review note 7).
func (s *server) serveDraftRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.serveDraftParse(w, r)
	case http.MethodPut:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.putDraft))
	case http.MethodDelete:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.deleteDraft))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodPut, http.MethodDelete)
	}
}

// draftKey extracts and validates the {key} segment. It writes a 400 for a
// malformed key (never a path comes from it).
func (s *server) draftKey(w http.ResponseWriter, r *http.Request) (string, bool) {
	key := strings.TrimPrefix(r.URL.Path, "/api/drafts/")

	if !validDraftKey(key) {
		s.writeInvalidRequest(w, "That draft key is not valid.")

		return "", false
	}

	return key, true
}

// validDraftKey checks the opaque key's shape: 1..128 printable ASCII characters
// with no separator, whitespace or control byte. The server derives nothing from
// it beyond this check (TESTING §3.4).
func validDraftKey(key string) bool {
	if key == "" || len(key) > maxDraftKeyLen {
		return false
	}

	for i := 0; i < len(key); i++ {
		c := key[i]
		if c < 0x21 || c > 0x7e || c == '/' || c == '\\' {
			return false
		}
	}

	return true
}

// putDraft handles PUT /api/drafts/{key} (SPEC §12.1): it fills From, hands the
// compose state to the worker, and returns the identity the next save must send.
func (s *server) putDraft(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	key, ok := s.draftKey(w, r)
	if !ok {
		return
	}

	var body draftSaveRequest
	if err := decodeJSONBody(r, &body); err != nil {
		s.writeInvalidRequest(w, "The draft couldn't be read.")

		return
	}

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

	// The client's Message-ID is a claim: normalize and validate it here, or
	// compose writes it verbatim inside angle brackets (024 review B2).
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
		Key:     key,
		Message: msg,
		Full:    body.Full,
		// A full save is the natural moment to embed attachments; an autosave
		// may still omit them under the gate (the worker decides).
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

	res, ok := s.submitDraft(w, r, sess, user, worker.NewDraftSaveJob(save))
	if !ok {
		return
	}

	if res == nil {
		s.writeInternal(w, r, errors.New("api: draft save returned no identity"))

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, draftSaveResponse{Draft: draftIdentityResponse{
		UID:                res.UID,
		UIDValidity:        res.UIDValidity,
		MessageID:          res.MessageID,
		OmittedAttachments: res.OmittedAttachments,
		Duplicate:          res.Duplicate,
	}})
}

// deleteDraft handles DELETE /api/drafts/{key} (SPEC §12.1): it discards the
// save's own copy and nothing else. The identity to delete travels in the body
// (a DELETE with a JSON body), because the key alone maps to no server copy.
func (s *server) deleteDraft(w http.ResponseWriter, r *http.Request) {
	sess, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	if _, ok := s.draftKey(w, r); !ok {
		return
	}

	claim, ok := s.draftClaimFromBody(w, r)
	if !ok {
		return
	}

	// Draft discard is asynchronous (velo-e1m): accept the intent and let the
	// worker delete the Drafts copy in the background, like other deletes. The
	// response is 204 as soon as the intent is queued on the worker.
	j := worker.NewDraftDiscardJob(claim)
	if !s.enqueueAction(w, r, sess, user, j) {
		return
	}

	w.WriteHeader(http.StatusNoContent)
}

// serveDraftParse handles GET /api/drafts/{id} (SPEC §12.1): it parses one of the
// user's own drafts back into compose state. A foreign or unknown id is a 404
// (P4).
func (s *server) serveDraftParse(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	id, ok := draftIDPath(r.URL.Path)
	if !ok {
		s.writeDraftNotFound(w, r)

		return
	}

	sess, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	res, ok := s.submitDraft(w, r, sess, user, worker.NewDraftReadJob(id, strings.Trim(r.URL.Query().Get("messageId"), "<> ")))
	if !ok {
		return
	}

	if res == nil || res.Parsed == nil {
		s.writeDraftNotFound(w, r)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, draftParseToJSON(*res))
}

// draftIDPath parses /api/drafts/{id}, where id is a positive cache row id.
func draftIDPath(p string) (int64, bool) {
	rest := strings.TrimPrefix(p, "/api/drafts/")
	if rest == "" || strings.Contains(rest, "/") {
		return 0, false
	}

	id, err := strconv.ParseInt(rest, 10, 64)
	if err != nil || id <= 0 {
		return 0, false
	}

	return id, true
}

// submitDraft sends j to the worker and maps the outcome onto the wire. ok is
// false once it has written a failure (or the caller went away), so a handler can
// stop without double-writing. A successful job with no Draft payload is a nil
// result and ok true (a discard, or a read the handler turns into a 404).
func (s *server) submitDraft(
	w http.ResponseWriter, r *http.Request, sess authResult, user store.User, j *worker.Job,
) (*worker.DraftResult, bool) {
	ensure := func(ctx context.Context) error {
		return s.deps.Workers.Ensure(ctx, s.startParams(user, sess.auth))
	}

	out, err := s.deps.Workers.Submit(r.Context(), user.ID, j, ensure)
	if err != nil {
		if errors.Is(err, context.Canceled) || errors.Is(err, context.DeadlineExceeded) {
			return nil, false
		}

		if errors.Is(err, worker.ErrNoWorker) {
			s.writeSyncing(w, r)

			return nil, false
		}

		s.writeInternal(w, r, err)

		return nil, false
	}

	if out.Err != nil {
		s.writeDraftError(w, r, out.Err)

		return nil, false
	}

	return out.Draft, true
}

// draftSender builds the From address from the account and settings, refusing an
// address that is not a mailbox (the SPA can never set it). P4. The address is the
// sending address from Settings when one is set, else the IMAP login: a relay such
// as SES authorizes the identity mail is sent as, which need not be the login.
//
// The address is normalized to the mailbox net/mail parses back, so the domain
// compose derives for the Message-ID is the one a receiving client sees. A
// stored username with leading space or an inner tab parses to a mailbox whose
// address differs from the raw string, and compose (which derives the id domain
// from the raw From) would then mint an id with a space in it: an id the
// validator must refuse and no client can match (024 review B4).
func (s *server) draftSender(w http.ResponseWriter, user store.User, settings store.Settings) (compose.Address, bool) {
	addr := settings.SenderAddress
	if addr == "" {
		addr = user.Key.Username
	}

	from := compose.Address{Name: settings.SenderName, Addr: strings.TrimSpace(addr)}

	parsed, err := mail.ParseAddress((&mail.Address{Name: from.Name, Address: from.Addr}).String())
	if err != nil {
		s.writeInvalidRequest(w, "Vélo can't use this account's address to write mail.")

		return compose.Address{}, false
	}

	from.Addr = parsed.Address

	return from, true
}

// draftMessageID normalizes and validates a client-supplied Message-ID (024
// review B2). The SPA echoes the id a save returned, but a client may bracket it
// ("<id@example.test>") or send junk; compose writes the value verbatim inside
// angle brackets, so an unnormalized id nests brackets, the verified delete
// never matches and every autosave appends another copy. Trim the brackets,
// refuse anything that is not a plausible local@domain (CR/LF included) as 400
// invalid_request, and accept every id the server can mint — single-label and
// internationalized From domains included (024 review B4). An empty value means
// "mint a new id".
func (s *server) draftMessageID(w http.ResponseWriter, raw string) (string, bool) {
	id := strings.Trim(strings.TrimSpace(raw), "<>")
	if id == "" {
		// Only an absent (or whitespace-only) value means "mint a new id". A
		// bare "<>" is junk, not an absent id.
		if strings.TrimSpace(raw) == "" {
			return "", true
		}

		s.writeInvalidRequest(w, "That draft's message id is not valid.")

		return "", false
	}

	if !plausibleMessageID(id) {
		s.writeInvalidRequest(w, "That draft's message id is not valid.")

		return "", false
	}

	return id, true
}

// plausibleMessageID reports whether id is a bare Message-ID the server can
// write and read back.
//
// The rule is compose.UsableMessageID, the same one Build enforces, so the
// validator and the writer cannot disagree: one "local@domain" whose parts the
// header parser accepts (a dot-atom local part, a dot-atom or "[...]" literal
// domain), header-safe characters only, within compose.MaxMessageIDLen, and —
// the authority for the rest — an id that SetMessageID followed by MessageID
// returns unchanged. That last check is what closes 024 review B6: the RFC 5322
// specials "( ) , : ; [ ]" end the parser's atom early, so an id carrying one
// outside a literal was accepted, written, and then read back empty, making the
// draft one copy per autosave. It is deliberately not the looser "one @, no
// header-breaking character" rule it replaces, which let those specials through.
//
// It still accepts every id the server mints — a single-label or IDN From
// domain, and the bracketed address-literal domains a literal From produces
// ("<token>@[127.0.0.1]"), which is why the specials are refused only *outside*
// a literal (024 review B4). The whole rule, length bound included, lives in
// compose, so the validator and the writer cannot drift again (024 review B5):
// an id the validator accepts is by construction one Build writes and ParseDraft
// re-reads.
func plausibleMessageID(id string) bool {
	return compose.UsableMessageID(id)
}

// draftMessageFromRequest validates and maps the request body onto a compose
// Message. A malformed recipient is a 400 invalid_request (plan §4).
func (s *server) draftMessageFromRequest(
	w http.ResponseWriter, from compose.Address, body draftSaveRequest,
) (compose.Message, bool) {
	to, ok := s.draftAddresses(w, "To", body.To)
	if !ok {
		return compose.Message{}, false
	}

	cc, ok := s.draftAddresses(w, "Cc", body.Cc)
	if !ok {
		return compose.Message{}, false
	}

	bcc, ok := s.draftAddresses(w, "Bcc", body.Bcc)
	if !ok {
		return compose.Message{}, false
	}

	return compose.Message{
		From:          from,
		To:            to,
		Cc:            cc,
		Bcc:           bcc,
		Subject:       body.Subject,
		Body:          compose.Body{HTML: body.Body.HTML, Text: body.Body.Text, Plain: body.Body.Plain},
		InReplyTo:     strings.Trim(body.InReplyTo, "<>"),
		References:    trimmedRefs(body.References),
		ForwardedFrom: strings.Trim(body.ForwardedFrom, "<>"),
	}, true
}

// draftAddresses validates one recipient list.
func (s *server) draftAddresses(w http.ResponseWriter, field string, in []draftAddressJSON) ([]compose.Address, bool) {
	out := make([]compose.Address, 0, len(in))

	for _, a := range in {
		addr := strings.TrimSpace(a.Addr)
		if addr == "" && strings.TrimSpace(a.Name) == "" {
			continue
		}

		if _, err := mail.ParseAddress((&mail.Address{Name: a.Name, Address: addr}).String()); err != nil {
			s.writeInvalidRequest(w, "One of the "+field+" addresses is not valid.")

			return nil, false
		}

		out = append(out, compose.Address{Name: a.Name, Addr: addr})
	}

	return out, true
}

// draftAttachmentsFromRequest maps attachment refs onto worker references.
func draftAttachmentsFromRequest(in []draftAttachmentJSON) []worker.DraftAttachment {
	out := make([]worker.DraftAttachment, 0, len(in))

	for _, a := range in {
		out = append(out, worker.DraftAttachment{
			UploadID: a.UploadID, Filename: a.Name, ContentType: a.Type,
		})
	}

	return out
}

// draftClaimFromBody decodes the discard body. An absent or empty body is a zero
// claim (nothing to delete), which is a no-op success.
func (s *server) draftClaimFromBody(w http.ResponseWriter, r *http.Request) (worker.DraftIdentity, bool) {
	var body draftIdentityJSON

	if r.Body == nil {
		return worker.DraftIdentity{}, true
	}

	dec := json.NewDecoder(r.Body)

	if err := dec.Decode(&body); err != nil {
		// An empty body is a discard of a draft never saved: a no-op. Anything
		// else is a malformed request.
		if !errors.Is(err, io.EOF) {
			s.writeInvalidRequest(w, "The draft couldn't be read.")

			return worker.DraftIdentity{}, false
		}
	}

	claimID, ok := s.draftMessageID(w, body.MessageID)
	if !ok {
		return worker.DraftIdentity{}, false
	}

	return worker.DraftIdentity{
		UID: body.UID, UIDValidity: body.UIDValidity, MessageID: claimID,
	}, true
}

// trimmedRefs strips angle brackets and drops empties, so the worker's Build
// re-wraps them the way it wrote them.
func trimmedRefs(in []string) []string {
	out := make([]string, 0, len(in))

	for _, r := range in {
		r = strings.Trim(strings.TrimSpace(r), "<>")
		if r != "" {
			out = append(out, r)
		}
	}

	return out
}

// draftParseToJSON maps a parsed draft and its identity onto the wire shape.
func draftParseToJSON(res worker.DraftResult) draftParseResponse {
	p := *res.Parsed
	attachments := make([]draftAttachmentResponse, 0, len(p.Attachments))
	for _, a := range p.Attachments {
		attachments = append(attachments, draftAttachmentResponse{
			Part: a.Part, Name: a.Filename, Type: a.ContentType, Size: a.Size, UploadID: a.UploadID,
		})
	}

	pending := make([]draftAttachmentResponse, 0, len(p.PendingAttachments))
	for _, a := range p.PendingAttachments {
		pending = append(pending, draftAttachmentResponse{
			Name: a.Filename, Type: a.ContentType, UploadID: a.UploadID,
		})
	}

	return draftParseResponse{
		UID:                res.UID,
		UIDValidity:        res.UIDValidity,
		MessageID:          p.Message.MessageID,
		To:                 draftAddressesToJSON(p.Message.To),
		Cc:                 draftAddressesToJSON(p.Message.Cc),
		Bcc:                draftAddressesToJSON(p.Message.Bcc),
		Subject:            p.Message.Subject,
		Body:               draftBodyJSON{HTML: p.Message.Body.HTML, Text: p.Message.Body.Text, Plain: p.Message.Body.Plain},
		InReplyTo:          p.Message.InReplyTo,
		References:         p.Message.References,
		ForwardedFrom:      p.Message.ForwardedFrom,
		Attachments:        attachments,
		PendingAttachments: pending,
	}
}

// draftAddressesToJSON maps compose addresses onto the wire shape.
func draftAddressesToJSON(in []compose.Address) []draftAddressJSON {
	out := make([]draftAddressJSON, 0, len(in))

	for _, a := range in {
		out = append(out, draftAddressJSON{Name: a.Name, Addr: a.Addr})
	}

	return out
}

// writeDraftError maps a worker draft sentinel onto the closed §14.1 codes
// (plan §4). A mail-server refusal stays opaque (P2).
func (s *server) writeDraftError(w http.ResponseWriter, r *http.Request, err error) {
	switch {
	case errors.Is(err, worker.ErrDraftNotFound):
		s.writeDraftNotFound(w, r)
	case errors.Is(err, worker.ErrDraftUploadMissing):
		s.writeInvalidRequest(w, "One of the attachments is no longer available. Please attach it again.")
	case errors.Is(err, worker.ErrDraftUploadInvalid):
		s.writeInvalidRequest(w, "One of the attachments is not valid. Please attach it again.")
	case errors.Is(err, compose.ErrNoSender), errors.Is(err, compose.ErrBadSender):
		s.writeInvalidRequest(w, "Vélo can't use this account's address to write mail.")
	case errors.Is(err, compose.ErrBadMessageID):
		// The handler validates the id first, so this is the worker's own guard
		// agreeing with the API rather than a client error it can fix.
		s.writeInvalidRequest(w, "That draft's message id is not valid.")
	case errors.Is(err, compose.ErrUnmintableID):
		s.writeInvalidRequest(w, "Vélo can't use this account's address to write mail.")
	case isTooLarge(err):
		limit, actual := tooLargeNumbers(err)
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusRequestEntityTooLarge, Code: "too_large",
			Message: "This draft is too large to save (" + sizePair(limit, actual) + ").",
		})
	default:
		s.apiLogger().Error("api: draft save failed", userLogAttrs(r, "path", logPath(r.URL.Path), "error", err)...)
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusBadGateway, Code: "mail_server_error",
			Message: "The mail server couldn't save that draft. Please try again.",
		})
	}
}

// writeDraftNotFound writes the 404 for a draft outside this user's Drafts.
func (s *server) writeDraftNotFound(w http.ResponseWriter, r *http.Request) {
	writeFailure(w, s.apiLogger(), Failure{
		Status: http.StatusNotFound, Code: "not_found", Message: "That draft does not exist.",
	})
}

// isTooLarge reports whether err is a compose size refusal.
func isTooLarge(err error) bool {
	var tooLarge *compose.ErrTooLarge

	return errors.As(err, &tooLarge)
}

// tooLargeNumbers extracts a size refusal's limit and actual.
func tooLargeNumbers(err error) (int64, int64) {
	var tooLarge *compose.ErrTooLarge
	if errors.As(err, &tooLarge) {
		return tooLarge.Limit, tooLarge.Actual
	}

	return 0, 0
}

// sizePair renders a limit/actual pair with binary units for the user message.
func sizePair(limit, actual int64) string {
	return "limit " + humanSize(limit) + ", actual " + humanSize(actual)
}

// humanSize renders a byte count in binary units.
func humanSize(n int64) string {
	const unit = 1024

	switch {
	case n >= unit*unit*unit:
		return strconv.FormatFloat(float64(n)/(unit*unit*unit), 'f', 1, 64) + " GiB"
	case n >= unit*unit:
		return strconv.FormatFloat(float64(n)/(unit*unit), 'f', 1, 64) + " MiB"
	case n >= unit:
		return strconv.FormatFloat(float64(n)/unit, 'f', 1, 64) + " KiB"
	default:
		return strconv.FormatInt(n, 10) + " B"
	}
}
