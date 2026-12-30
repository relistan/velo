package imapc

import (
	"fmt"
	"strings"
	"time"
)

// Velo owns every type crossing the imapc boundary (SPEC.md §3): no go-imap
// type is exported, so a library change touches only the conversion helpers in
// convert.go. The shapes here carry what the worker (011/012) and the action
// planner (019) need; later items extend them rather than widening the raw
// library surface.

// UID is an IMAP message unique identifier.
type UID uint32

// UIDRange is an inclusive range of UIDs. A zero Stop means "to the end"
// (IMAP's n:*), and a zero Start means "*".
type UIDRange struct {
	Start UID
	Stop  UID
}

// UIDSet is a set of message UIDs, expressed as ranges in the order they are
// added. It mirrors IMAP's sequence-set syntax so a caller can fetch "1:*"
// without expanding every UID.
type UIDSet []UIDRange

// UIDs builds a UIDSet from individual UIDs.
func UIDs(uids ...UID) UIDSet {
	s := make(UIDSet, 0, len(uids))
	for _, u := range uids {
		s = append(s, UIDRange{Start: u, Stop: u})
	}

	return s
}

// RangeUIDs builds a UIDSet from one inclusive range.
func RangeUIDs(start, stop UID) UIDSet {
	return UIDSet{{Start: start, Stop: stop}}
}

// Add appends UIDs to the set.
func (s *UIDSet) Add(uids ...UID) {
	for _, u := range uids {
		*s = append(*s, UIDRange{Start: u, Stop: u})
	}
}

// Contains reports whether uid is in the set.
func (s UIDSet) Contains(uid UID) bool {
	if uid == 0 {
		return false
	}

	for _, r := range s {
		if r.Start == 0 {
			return true // "*"
		}

		if r.Stop == 0 {
			if uid >= r.Start {
				return true // n:*
			}

			continue
		}

		if uid >= r.Start && uid <= r.Stop {
			return true
		}
	}

	return false
}

// IsEmpty reports whether the set has no ranges.
func (s UIDSet) IsEmpty() bool { return len(s) == 0 }

// Nums expands the set to concrete UIDs. It returns false when the set is
// dynamic ("*" or "n:*") and therefore cannot be enumerated without the
// mailbox.
func (s UIDSet) Nums() ([]UID, bool) {
	var out []UID

	for _, r := range s {
		if r.Start == 0 || r.Stop == 0 {
			return nil, false
		}

		for u := r.Start; ; u++ {
			out = append(out, u)

			if u == r.Stop || u == ^UID(0) {
				break
			}
		}
	}

	return out, true
}

// String renders the set in IMAP sequence-set syntax.
func (s UIDSet) String() string {
	var b strings.Builder

	for i, r := range s {
		if i > 0 {
			b.WriteByte(',')
		}

		switch {
		case r.Start == 0:
			b.WriteByte('*')
		case r.Stop == 0:
			fmt.Fprintf(&b, "%d:*", r.Start)
		case r.Start == r.Stop:
			fmt.Fprintf(&b, "%d", r.Start)
		default:
			fmt.Fprintf(&b, "%d:%d", r.Start, r.Stop)
		}
	}

	return b.String()
}

// Flag is a message flag or keyword. System flags are backslash-prefixed
// (e.g. FlagSeen); keywords are arbitrary atoms ($Junk, $Forwarded, ...).
type Flag string

// The system flags Velo reasons about (RFC 9051 §2.3.2).
const (
	FlagSeen     Flag = "\\Seen"
	FlagAnswered Flag = "\\Answered"
	FlagFlagged  Flag = "\\Flagged"
	FlagDeleted  Flag = "\\Deleted"
	FlagDraft    Flag = "\\Draft"
	// FlagDrafts is the SPECIAL-USE attribute naming the Drafts mailbox (RFC
	// 6154). It is a mailbox attribute, not a message flag, but Create takes
	// the same type, so a created drafts folder can advertise it (024, §8.1).
	FlagDrafts Flag = "\\Drafts"
	// FlagWildcard means the server accepts arbitrary keywords.
	FlagWildcard Flag = "\\*"
)

// FlagOp is a STORE operation: replace, add or remove flags.
type FlagOp int

const (
	// FlagOpSet replaces the flag set.
	FlagOpSet FlagOp = iota
	// FlagOpAdd adds flags.
	FlagOpAdd
	// FlagOpDel removes flags.
	FlagOpDel
)

// Address is one envelope address.
type Address struct {
	Name    string
	Mailbox string
	Host    string
}

// Addr returns "mailbox@host", or "" for a group marker.
func (a Address) Addr() string {
	if a.Mailbox == "" || a.Host == "" {
		return ""
	}

	return a.Mailbox + "@" + a.Host
}

// Envelope is the message envelope: the addressing and threading headers 012's
// ingest stores without parsing MIME (SPEC.md §8, §10).
type Envelope struct {
	Date      time.Time
	Subject   string
	From      []Address
	Sender    []Address
	ReplyTo   []Address
	To        []Address
	Cc        []Address
	Bcc       []Address
	InReplyTo []string
	MessageID string
}

// BodyPart is one part in a body-structure summary. Path is the IMAP part path
// (empty for the root), so 015 can choose a part to fetch later. ContentID is
// the part's Content-ID (angle brackets stripped) when it has one, which 017's
// cid: inline images resolve against.
type BodyPart struct {
	Path        []int
	MediaType   string
	Params      map[string]string
	Disposition string
	Filename    string
	// Encoding is a leaf part's Content-Transfer-Encoding.
	Encoding  string
	Size      uint32
	ContentID string
}

// BodyStructure is a summary of a message's MIME tree: the root media type plus
// every part. It is not the message bytes; 015 parses those.
type BodyStructure struct {
	MediaType string
	Parts     []BodyPart
}

// Message is one fetched message. Which fields are populated depends on the
// FetchOptions requested; UID is always set.
type Message struct {
	UID          UID
	SeqNum       uint32
	ModSeq       uint64
	Flags        []Flag
	InternalDate time.Time
	Size         int64
	Envelope     *Envelope
	Body         *BodyStructure
	// References is the raw References header value(s) when
	// FetchOptions.References was set. It is empty when the header is absent.
	References []string
	// BodyBytes is the raw RFC 5322 message when FetchOptions.Body was set.
	BodyBytes []byte
	// PartMIME is one MIME part's full entity (its headers and body) when
	// FetchOptions.Part was set (017).
	PartMIME []byte
	// PartBytes is that part's body decoded from its Content-Transfer-Encoding
	// (017), which is what a download serves.
	PartBytes []byte
	// Prefix is the start of one part's still-encoded body when
	// FetchOptions.PrefixPart was set.
	Prefix []byte
	// HeaderBytes is the raw message header block when FetchOptions.Header was
	// set (017).
	HeaderBytes []byte
}

// Folder is one mailbox from LIST. Attributes are the raw IMAP attributes
// (e.g. "\Sent", "\Noselect"); 011 assigns roles from these or the name.
type Folder struct {
	Name       string
	Delimiter  rune
	Attributes []string
}

// HasAttribute reports whether the folder carries the given attribute
// case-insensitively.
func (f Folder) HasAttribute(attr string) bool {
	for _, a := range f.Attributes {
		if strings.EqualFold(a, attr) {
			return true
		}
	}

	return false
}

// SelectData is the result of SELECT/EXAMINE.
type SelectData struct {
	Flags          []Flag
	PermanentFlags []Flag
	NumMessages    uint32
	UIDNext        UID
	UIDValidity    uint32
	HighestModSeq  uint64
	ReadOnly       bool
}

// StatusData is the result of STATUS. Pointer fields are nil when the server
// did not report the item.
type StatusData struct {
	Mailbox       string
	NumMessages   *uint32
	NumUnseen     *uint32
	UIDNext       UID
	UIDValidity   uint32
	HighestModSeq uint64
}

// MoveResult is the result of MOVE: the destination UIDVALIDITY and the UID
// mapping from COPYUID (empty when the server omitted it).
type MoveResult struct {
	UIDValidity uint32
	SourceUIDs  UIDSet
	DestUIDs    UIDSet
}

// AppendResult is the result of APPEND.
type AppendResult struct {
	UID         UID
	UIDValidity uint32
}

// HeaderField is one header search criterion.
type HeaderField struct {
	Key   string
	Value string
}

// SearchCriteria is a Velo-owned subset of IMAP search keys. Zero-valued
// fields are ignored; populated fields intersect.
type SearchCriteria struct {
	UIDs     UIDSet
	Flags    []Flag
	NotFlags []Flag
	Since    time.Time
	Before   time.Time
	Header   []HeaderField
	Text     []string
	Body     []string
	Larger   int64
	Smaller  int64
	Not      []SearchCriteria
	Or       [][2]SearchCriteria
}

// UpdateKind classifies an IDLE/unilateral update.
type UpdateKind int

const (
	// UpdateFlags reports that a message's flags changed.
	UpdateFlags UpdateKind = iota
	// UpdateExpunge reports that a message was expunged.
	UpdateExpunge
	// UpdateExists reports a new mailbox message count.
	UpdateExists
)

// Update is one unilateral mailbox event surfaced through an UpdateHandler.
type Update struct {
	Kind        UpdateKind
	SeqNum      uint32
	UID         UID
	Flags       []Flag
	NumMessages uint32
}

// UpdateHandler receives unilateral updates while IDLE runs. The library may
// invoke it from an arbitrary goroutine, so a handler must not block the
// connection; hand work to a buffered channel.
type UpdateHandler func(Update)

// IdleHandle controls a running IDLE. Stop stops IDLE and joins its goroutine;
// it is idempotent.
type IdleHandle interface {
	Stop() error
}
