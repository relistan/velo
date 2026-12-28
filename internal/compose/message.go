package compose

import (
	"errors"
	"fmt"
	"time"
)

// Address is one mail address: an optional display name and the bare address.
type Address struct {
	Name string
	Addr string
}

// PartRef names an attachment that lives on the server and is fetched later
// (017's JobFetchPart). When a PartRef is set and Data is empty the attachment
// is unresolved and Build refuses to proceed rather than dial.
type PartRef struct {
	MessageRowID int64
	Part         string
}

// Attachment is one attachment: its filename and content type, its bytes when
// resolved, or a PartRef to fetch them.
type Attachment struct {
	Filename    string
	ContentType string
	Data        []byte
	Ref         *PartRef
	// UploadID is the compose-upload id the SPA referenced. A draft autosave that
	// omits its attachments records these ids in draft-only headers, so a reopened
	// window still knows which uploads are pending (037 B4).
	UploadID string
}

// Body is the message body. HTML is the editor's HTML. Text, when set, is used
// verbatim as the text/plain alternative; when empty it is derived from HTML via
// HTMLToText. Plain sends only text/plain (no HTML alternative), and takes the
// plain editor's own HTML back to the typed text unchanged.
type Body struct {
	HTML  string
	Text  string
	Plain bool
}

// Message is the compose state the caller hands to Build.
type Message struct {
	From        Address
	ReplyTo     Address
	To, Cc, Bcc []Address
	Subject     string
	Body        Body

	MessageID  string
	InReplyTo  string
	References []string
	// ForwardedFrom is the original message's Message-ID when this is a forward
	// (SPEC §12.4). It rides the draft as an X-Velo-Forwarded-From header so a
	// reopened draft still knows its origin, and it is what the worker resolves
	// to flag $Forwarded on the original when the message is sent. It is never
	// written to the Sent copy's threading headers.
	ForwardedFrom string
	Attachments   []Attachment
}

// IDSource supplies the two identifiers Build cannot invent deterministically:
// a Message-ID local part and a MIME boundary. Production fills it from the
// process's random source and the From domain; tests inject a counter.
type IDSource interface {
	// MessageID returns a Message-ID local part joined to domain with "@",
	// without angle brackets (e.g. "3f2a…9c@example.com", SPEC §12.2).
	MessageID(domain string) string
	// Boundary returns a multipart boundary token.
	Boundary() string
}

// Options carries the injected clock, identifiers, the filing/size policy and
// the limits Build checks the result against.
type Options struct {
	Now time.Time
	IDs IDSource

	// IncludeBcc emits Bcc on the built message (the Drafts and Sent copies).
	IncludeBcc bool
	// IncludeForwardedFrom emits the draft-only X-Velo-Forwarded-From header that
	// records a forward's origin. It is set for the Drafts copy so a parse-back
	// can recover it; the wire and Sent copies carry In-Reply-To/References
	// instead and never this header.
	IncludeForwardedFrom bool
	// OmitAttachments builds the message without its attachments (autosave when
	// over draft_autosave_mb).
	OmitAttachments bool

	// AttachmentMaxBytes is attachment_mb in bytes; 0 means unset.
	AttachmentMaxBytes int64
	// SMTPMaxBytes is the SMTP server's SIZE limit in bytes; 0 means unset.
	SMTPMaxBytes int64
}

// Built is the result of a successful Build.
type Built struct {
	Raw             []byte
	MessageID       string
	Size            int64
	AttachmentBytes int64
}

// OriginalPart mirrors internal/store/cacheschema.go's part row: one MIME part
// of the original message, used to prefill forwards and replies.
type OriginalPart struct {
	MessageRowID int64
	Part         string
	Filename     string
	ContentType  string
	ContentID    string
	Size         int64
	Inline       bool
}

// Original is the message a reply or forward is built from. HTML is
// render.Result.HTML (already sanitized; quote roots wrapped in div.velo-quote).
// Text is the rendered plain alternative as stored; the reply/forward builders
// derive their text from HTML so the two halves stay in step, so this field is
// for the 026 compose UI's prefill, not read here.
type Original struct {
	Subject    string
	From       Address
	ReplyTo    Address
	To, Cc     []Address
	Date       time.Time
	MessageID  string
	References []string
	HTML       string
	Text       string
	Parts      []OriginalPart
}

// ReplyOptions configures Reply.
type ReplyOptions struct {
	From Address
	Me   []Address
	All  bool
}

// ForwardOptions configures Forward.
type ForwardOptions struct {
	From Address
}

// headerForwardedFrom is the draft-only header that records a forward's origin
// Message-ID (SPEC §12.4). It is not a standard threading header: a forward is
// not a reply, so the original gets $Forwarded rather than the thread gaining a
// reply edge.
const headerForwardedFrom = "X-Velo-Forwarded-From"

// headerPendingAttachment records one attachment an autosave omitted under the
// size gate (037 B3/B4). The value is base64url(JSON{uploadId,name,type}), so a
// filename can never inject a header line.
const headerPendingAttachment = "X-Velo-Pending-Attachment"

// PendingAttachment is one attachment an autosave omitted under the size gate.
// The bytes still live in uploads/, so a reopened draft can show the pending
// badge and the next full save can embed them (037 B4).
type PendingAttachment struct {
	UploadID    string
	Filename    string
	ContentType string
}

// Validation errors. Each returns a zero Built.
var (
	// ErrNoSender reports a Message with no From address.
	ErrNoSender = errors.New("compose: no sender address")
	// ErrBadSender reports a From address that is not a parseable mailbox; it is
	// refused rather than emitted as a corrupt sender header.
	ErrBadSender = errors.New("compose: sender address is not a mailbox")
	// ErrNoIDs reports Options.IDs is nil.
	ErrNoIDs = errors.New("compose: no ID source")
	// ErrNoDate reports Options.Now is zero.
	ErrNoDate = errors.New("compose: no date")
	// ErrBadMessageID reports a caller-supplied Message-ID the Message-Id header
	// cannot carry back: a header-breaking character, an RFC 5322 special the
	// parser stops its atom at, or a length past MaxMessageIDLen where go-message
	// folds the line and ParseDraft reads an empty id (024 review B5, B6).
	// UsableMessageID is the rule; this is its refusal.
	ErrBadMessageID = errors.New("compose: message id is not usable")
	// ErrUnmintableID reports a From whose domain would mint a Message-ID the
	// header cannot carry back, so the draft could never be replaced (024 review
	// B5).
	ErrUnmintableID = errors.New("compose: sender domain cannot mint a readable message id")
	// ErrUnresolvedAttachment reports an Attachment with a Ref but no Data.
	ErrUnresolvedAttachment = errors.New("compose: unresolved attachment")
)

// ErrTooLarge reports that the built message exceeded a size limit. It returns
// a populated Built so the caller can report the numbers.
type ErrTooLarge struct {
	Scope  string // "attachment_mb" or "smtp_size"
	Limit  int64
	Actual int64
}

func (e *ErrTooLarge) Error() string {
	return fmt.Sprintf("compose: %s limit exceeded: %d > %d", e.Scope, e.Actual, e.Limit)
}
