// Package events is Velo's in-memory event bus (SPEC §14.3, §5.5). It carries
// hint events from the account worker to the HTTP SSE stream; it is pure
// in-memory fan-out, with no I/O, no clock and no store.
//
// The wire vocabulary is the contract (plan §2): the typed payloads and the
// event names below are pinned so the worker publishes and the SPA consumes the
// same shapes. Each user has their own subscriber set; there is no cross-user
// channel and no user id ever appears in a URL (P4).
package events

// Event names (SPEC §14.3). They are the `event:` field on the SSE wire.
const (
	NameCounts       = "counts"
	NameChanged      = "changed"
	NameSync         = "sync"
	NameActionFailed = "action_failed"
	NameSend         = "send"
	NameSearchMore   = "search_more"
	NameSignedOut    = "signed_out"
)

// DefaultBuffer is the per-subscriber channel capacity. Events are hints, so a
// full buffer drops new events rather than blocking the publisher (plan §2).
const DefaultBuffer = 16

// Event is one hint: a name from the constants and one of the typed payloads.
type Event struct {
	Name string
	Data any
}

// CountsFolder is one folder's totals in a Counts payload.
type CountsFolder struct {
	ID     int64 `json:"id"`
	Total  int   `json:"total"`
	Unread int   `json:"unread"`
}

// Counts updates navigation and the tab title (SPEC §14.3).
type Counts struct {
	Folders []CountsFolder `json:"folders"`
}

// Changed tells the SPA which conversations and folders changed (SPEC §14.3).
type Changed struct {
	Threads []string `json:"threads"`
	Folders []int64  `json:"folders"`
}

// Sync reports first-sync progress: phase, the folder being synced, and how
// many messages have been cached out of the total (SPEC §14.3). Folder is
// omitted on the terminal "done" frame.
type Sync struct {
	Phase  string `json:"phase"`
	Done   int    `json:"done"`
	Total  int    `json:"total"`
	Folder string `json:"folder,omitempty"`
}

// ActionFailed reports a refused action (021 produces it; the shape is pinned
// here now so later items only publish).
type ActionFailed struct {
	ActionID string `json:"action_id"`
	Message  string `json:"message"`
}

// Send failure codes are a closed vocabulary shared with the SPA (027,
// SPEC §18).
const (
	// SendFailureAuth marks an SMTP authentication refusal: sending is blocked,
	// sign-in is untouched.
	SendFailureAuth = "smtp_auth"
	// SendFailureTooLarge marks a message over the server's SIZE limit.
	SendFailureTooLarge = "too_large"
	// SendFailureGeneric marks every other submission refusal.
	SendFailureGeneric = "mail_server_error"
	// SendFailureUnreachable marks a sending server that could not be reached: it
	// would not resolve, refused the connection or was blocked by network policy.
	SendFailureUnreachable = "smtp_unreachable"
	// SendFailureTLS marks a TLS problem with the sending server: a certificate
	// that does not verify, a failed handshake or no STARTTLS offered.
	SendFailureTLS = "smtp_tls"
	// SendFailureTimeout marks a sending server that took too long to answer.
	SendFailureTimeout = "smtp_timeout"
	// SendFailureRecipient marks a recipient the server refused.
	SendFailureRecipient = "recipient_rejected"
	// SendFailureSender marks a sender address the server refused to send as.
	SendFailureSender = "sender_rejected"
	// SendFailureRejected marks a message body the server refused (spam or policy),
	// not for its size.
	SendFailureRejected = "message_rejected"
	// SendFailureIdentity marks a sending identity the server is not authorized
	// to send from, refused at DATA.
	SendFailureIdentity = "identity_rejected"
)

// SendDraft is the server draft copy a refused send left in place: the identity
// its next save must claim. A failure event carries it so the SPA can adopt it
// when it reopens the draft, superseding that copy instead of appending a
// duplicate (027 B3, SPEC §12.1). Its shape matches the undo reply.
type SendDraft struct {
	MessageID   string `json:"message_id"`
	UID         uint32 `json:"uid"`
	UIDValidity uint32 `json:"uidValidity"`
}

// Send reports an outbox transition (025 produces it). Message is optional.
// Code is a stable, closed reason a send failed (027); the SPA selects its
// recovery wording from it instead of matching the server's text (P2). It is
// empty for a successful send. Draft is present on a failure, carrying the
// draft copy the send left behind (027 B3); it is nil for a successful send.
type Send struct {
	SendID  string     `json:"send_id"`
	State   string     `json:"state"`
	Message string     `json:"message,omitempty"`
	Code    string     `json:"code,omitempty"`
	Draft   *SendDraft `json:"draft,omitempty"`
}

// SearchMore reports that the server pass finished its query's scope, so the
// SPA may drop its "Searching older mail…" notice; it is not published by a pass
// a cap truncated (029 review B9). Merged says whether the pass added anything to
// the cache: only then is a refetch worth making, so a pass with nothing left to
// merge ends the notice without re-arming a refetch loop.
type SearchMore struct {
	Query  string `json:"query"`
	Merged bool   `json:"merged"`
}

// SignedOut reports that the user's credentials were refused (SPEC §5.5).
type SignedOut struct {
	Reason string `json:"reason"`
}

// Publisher is the worker's view of the hub. A nil Publisher means "publish
// nothing", so worker tests need no hub at all (plan §2).
type Publisher interface {
	Publish(userID int64, ev Event)
}

var _ Publisher = (*Hub)(nil)
