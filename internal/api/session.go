package api

import (
	"net/http"

	"velo/internal/store"
)

// This file is the read half of GET /api/session (014, SPEC §14.2): the
// signed-in user and their settings, so the SPA knows who "me" is, the list row
// shape, the page size and how to render. The write half (DELETE, PATCH
// settings) is 031; the `features` and SMTP-credential fields are additive there
// and in 019. No secret, password or vault data crosses this endpoint.

// userSettingsJSON is the whole of store.Settings on the wire (014, plan §2.1).
// It is pinned here so the SPA and FakeApi can depend on it; 031 only adds a
// PATCH and never re-shapes this.
type userSettingsJSON struct {
	Signature        string `json:"signature"`
	SenderName       string `json:"senderName"`
	SenderAddress    string `json:"senderAddress"`
	ConversationView bool   `json:"conversationView"`
	Density          string `json:"density"`
	PageSize         int    `json:"pageSize"`
	UndoSendSeconds  int    `json:"undoSendSeconds"`
	Images           string `json:"images"`
	Theme            string `json:"theme"`
	Shortcuts        bool   `json:"shortcuts"`
}

// currentSessionResponse is the GET /api/session answer: the signed-in user
// summary plus their settings (014, plan §2.1) and whether this session carries a
// separate SMTP login or password (025, SPEC §5.6, §14.2).
type currentSessionResponse struct {
	User     userSummary      `json:"user"`
	Settings userSettingsJSON `json:"settings"`
	// SMTPCredentialsSet reports a separate SMTP login or password on this
	// session. It is an explicit flag, not inferred from a non-empty password,
	// because "" also means "same as IMAP" (plan-review note 4).
	SMTPCredentialsSet bool `json:"smtpCredentialsSet"`
	// SMTPPasswordSet is the narrower fact that this session holds a separate SMTP
	// password (a login alone leaves it false), so Settings can show "a sending
	// password is saved" and never an empty field. The password itself, and its
	// length, never cross this endpoint (velo-bf4).
	SMTPPasswordSet bool `json:"smtpPasswordSet"`
	// SMTPUsername is the session's separate SMTP login, omitted when it sends as
	// the IMAP username. A login is not a secret, so Settings can show it.
	SMTPUsername string `json:"smtpUsername,omitempty"`
	// SMTPRoaming reports that the per-user store holds the same separate SMTP
	// credentials this session carries, so other browsers and fresh sign-ins get
	// them (SPEC §5.6). It is false when there are none to roam, and also when the
	// mailbox-held key was unavailable, in which case Settings says the credentials
	// apply to this browser only.
	SMTPRoaming bool `json:"smtpRoaming"`
}

// settingsToJSON maps store.Settings onto the wire shape.
func settingsToJSON(s store.Settings) userSettingsJSON {
	return userSettingsJSON{
		Signature:        s.Signature,
		SenderName:       s.SenderName,
		SenderAddress:    s.SenderAddress,
		ConversationView: s.ConversationView,
		Density:          string(s.Density),
		PageSize:         s.PageSize,
		UndoSendSeconds:  s.UndoSendSeconds,
		Images:           string(s.Images),
		Theme:            string(s.Theme),
		Shortcuts:        s.Shortcuts,
	}
}

// serveSession answers GET /api/session (014, SPEC §14.2): the current user and
// settings. It reuses withSession, so it also starts/touches the worker on the
// first request after a reload. Signed out is the one opaque 401 signed_out.
func (s *server) serveSession(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet, http.MethodHead) {
		s.writeMethodNotAllowed(w, r, http.MethodGet, http.MethodHead)

		return
	}

	sess, user, ok := s.withSession(w, r)
	if !ok {
		return
	}

	settings, err := s.deps.Accounts.Settings(r.Context(), user.ID)
	if err != nil {
		s.writeInternal(w, r, err)

		return
	}

	writeJSON(w, s.apiLogger(), http.StatusOK, currentSessionResponse{
		User:               userSummary{ID: user.ID, Username: user.Key.Username},
		Settings:           settingsToJSON(settings),
		SMTPCredentialsSet: sess.auth.SMTPCredentialsSet,
		SMTPPasswordSet:    sess.auth.SMTPPasswordSet,
		SMTPUsername:       sess.auth.SMTPUsername,
		SMTPRoaming:        s.smtpRoaming(sess),
	})
}

// smtpRoaming reports whether the per-user store mirrors this session's separate
// SMTP credentials: there are some, the stored login matches, and a stored
// password is present exactly when the session holds one. It is derived from the
// two rows rather than remembered, so a key store that failed at save or sign-in
// (leaving the session's credentials alone) shows as false.
func (s *server) smtpRoaming(sess authResult) bool {
	if s.deps.Roaming == nil || !sess.auth.SMTPCredentialsSet {
		return false
	}

	return sess.user.SMTPUsername == sess.auth.SMTPUsername &&
		(len(sess.user.SMTPBlob) > 0) == sess.auth.SMTPPasswordSet
}
