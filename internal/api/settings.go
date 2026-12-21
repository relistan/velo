package api

import (
	"errors"
	"net/http"

	"velo/internal/store"
)

// This file is the write half of the settings surface (031, SPEC §14.2): GET and
// PATCH /api/settings. GET returns exactly the userSettingsJSON that GET
// /api/session pins, so the two never drift. PATCH is partial: only the fields
// present in the body change, the rest keep their stored values. The handler
// normalizes free text (trim, bound, strip CR/NUL — the "031's job" the store
// comment names) and maps an invalid enum/number to a 400 invalid_request.

// settingsPatch is the PARTIAL PATCH /api/settings body (031). Every field is a
// pointer, so an omitted field is untouched and an explicit null still counts as
// "not provided". A body with no recognised field is a 400, never a silent no-op.
type settingsPatch struct {
	Signature        *string `json:"signature"`
	SenderName       *string `json:"senderName"`
	SenderAddress    *string `json:"senderAddress"`
	ConversationView *bool   `json:"conversationView"`
	Density          *string `json:"density"`
	PageSize         *int    `json:"pageSize"`
	UndoSendSeconds  *int    `json:"undoSendSeconds"`
	Images           *string `json:"images"`
	Theme            *string `json:"theme"`
	Shortcuts        *bool   `json:"shortcuts"`
}

// empty reports whether the patch carries no recognised field.
func (p settingsPatch) empty() bool {
	return p.Signature == nil &&
		p.SenderName == nil &&
		p.SenderAddress == nil &&
		p.ConversationView == nil &&
		p.Density == nil &&
		p.PageSize == nil &&
		p.UndoSendSeconds == nil &&
		p.Images == nil &&
		p.Theme == nil &&
		p.Shortcuts == nil
}

// apply overlays the patch's present fields onto s.
func (p settingsPatch) apply(s store.Settings) store.Settings {
	if p.Signature != nil {
		s.Signature = *p.Signature
	}

	if p.SenderName != nil {
		s.SenderName = *p.SenderName
	}

	if p.SenderAddress != nil {
		s.SenderAddress = *p.SenderAddress
	}

	if p.ConversationView != nil {
		s.ConversationView = *p.ConversationView
	}

	if p.Density != nil {
		s.Density = store.Density(*p.Density)
	}

	if p.PageSize != nil {
		s.PageSize = *p.PageSize
	}

	if p.UndoSendSeconds != nil {
		s.UndoSendSeconds = *p.UndoSendSeconds
	}

	if p.Images != nil {
		s.Images = store.ImagesPolicy(*p.Images)
	}

	if p.Theme != nil {
		s.Theme = store.Theme(*p.Theme)
	}

	if p.Shortcuts != nil {
		s.Shortcuts = *p.Shortcuts
	}

	return s
}

// serveSettingsRoute dispatches GET/HEAD (read) and PATCH (write) on
// /api/settings (031). The PATCH is behind the §5.3 CSRF check and the §16 body
// cap; the GET is a plain authenticated read.
func (s *server) serveSettingsRoute(w http.ResponseWriter, r *http.Request) {
	switch r.Method {
	case http.MethodGet, http.MethodHead:
		s.getSettings(w, r)
	case http.MethodPatch:
		s.serveProtectedAPI(w, r, http.HandlerFunc(s.patchSettings))
	default:
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead, http.MethodPatch)
	}
}

// getSettings answers GET /api/settings with the same userSettingsJSON the
// session endpoint pins (031, SPEC §14.2).
func (s *server) getSettings(w http.ResponseWriter, r *http.Request) {
	_, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	settings, err := s.deps.Accounts.Settings(r.Context(), user.ID)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, settingsToJSON(settings))
}

// patchSettings handles PATCH /api/settings: it overlays the partial body onto
// the stored settings, normalizes free text, validates the enums and numbers,
// saves, and echoes the saved settings (031, SPEC §14.2). A body with no
// recognised field, an invalid enum/number, or an oversized free-text field is a
// 400 invalid_request, never a 500 or a silent no-op.
func (s *server) patchSettings(w http.ResponseWriter, r *http.Request) {
	_, user, ok := s.sessionOrFail(w, r)
	if !ok {
		return
	}

	var patch settingsPatch
	if err := decodeJSONBody(r, &patch); err != nil {
		s.writeInvalidRequest(w, "Those settings couldn't be read.")

		return
	}

	if patch.empty() {
		s.writeInvalidRequest(w, "No settings to change.")

		return
	}

	current, err := s.deps.Accounts.Settings(r.Context(), user.ID)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	next := store.NormalizeSettings(patch.apply(current))

	if err := next.Validate(); err != nil {
		if errors.Is(err, store.ErrInvalidSenderAddress) {
			s.writeInvalidRequest(w, "That sending address isn't a valid email address.")

			return
		}

		s.writeInvalidRequest(w, "Those settings aren't valid.")

		return
	}

	if err := s.deps.Accounts.SaveSettings(r.Context(), user.ID, next); err != nil {
		s.writeInternal(w, r, err)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, settingsToJSON(next))
}
