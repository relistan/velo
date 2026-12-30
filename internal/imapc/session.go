package imapc

import (
	"context"
	"errors"
	"time"
)

// The Session boundary is the one package through which every later item talks
// IMAP (SPEC.md §3). Factory/Conn stay byte-identical because 005's sign-in
// service, the API, the fake and hand-written test fakes all consume them; the
// richer Session interface embeds Conn rather than replacing it, so widening
// the wrapper never disturbs the sign-in slice.

// Session is one authenticated IMAP connection with the operations the worker
// (011/012) and action planner (019) need. It embeds Conn so Login,
// Capabilities and Close are unchanged; a caller dials once and logs in through
// the embedded methods.
type Session interface {
	Conn

	// List returns the mailboxes matching the options.
	List(ctx context.Context, opts *ListOptions) ([]Folder, error)
	// Select (or Examine, when read-only) opens a mailbox.
	Select(ctx context.Context, name string, opts *SelectOptions) (SelectData, error)
	// Status queries a mailbox without selecting it.
	Status(ctx context.Context, name string) (StatusData, error)
	// Create makes a new mailbox, advertising the given SPECIAL-USE attributes
	// when the server supports CREATE-SPECIAL-USE (013, SPEC §8.2).
	Create(ctx context.Context, name string, specialUse []Flag) error
	// Rename renames (or moves) a mailbox. On most servers a rename carries the
	// subtree; that is a server property, not an imapc guarantee (013).
	Rename(ctx context.Context, oldName, newName string) error
	// Delete removes a mailbox. The server deletes its mail; a non-empty folder
	// is refused before this is called (013).
	Delete(ctx context.Context, name string) error
	// Fetch returns messages by UID set.
	Fetch(ctx context.Context, uids UIDSet, opts *FetchOptions) ([]Message, error)
	// Store sets, adds or removes flags.
	Store(ctx context.Context, uids UIDSet, op FlagOp, flags []Flag) error
	// Move moves messages, using MOVE when available and a UIDPLUS COPY+
	// STORE+EXPUNGE fallback otherwise.
	Move(ctx context.Context, uids UIDSet, dest string) (MoveResult, error)
	// Expunge permanently removes the given \Deleted UIDs (UID EXPUNGE).
	Expunge(ctx context.Context, uids UIDSet) error
	// Search returns the UIDs matching the criteria.
	Search(ctx context.Context, criteria *SearchCriteria) (UIDSet, error)
	// Append adds a raw RFC 5322 message to dest.
	Append(ctx context.Context, dest string, raw []byte, flags []Flag, t time.Time) (AppendResult, error)
	// Idle runs IDLE, surfacing updates through handler until the returned
	// handle is stopped or ctx is cancelled.
	Idle(ctx context.Context, handler UpdateHandler) (IdleHandle, error)
	// Noop keeps the connection alive and flushes pending updates.
	Noop(ctx context.Context) error
}

// Opener opens an unauthenticated Session: it dials, secures and reads the
// greeting. The caller logs in through the embedded Conn (the pool's first
// acquire does Login + CheckRequired). MailboxServer's Opener and the
// integration harness both rely on this "unauthenticated Session" reading.
type Opener interface {
	Open(ctx context.Context, cfg Config) (Session, error)
}

// Client is the real implementation: it is both the sign-in Factory and the
// Session Opener. Existing call sites assign the constructor's result to a
// signin parameter typed imapc.Factory, which a wider interface value
// satisfies.
type Client interface {
	Factory
	Opener
}

// ListOptions selects which mailboxes a List returns. The zero value lists the
// top-level mailboxes with their attributes.
type ListOptions struct {
	// Reference is the LIST reference name (usually empty).
	Reference string
	// Pattern is the LIST pattern (e.g. "*"); empty means "*".
	Pattern string
	// SpecialUse asks for SPECIAL-USE attributes (requires SPECIAL-USE).
	SpecialUse bool
}

// SelectOptions controls SELECT/EXAMINE.
type SelectOptions struct {
	// ReadOnly examines instead of selecting (EXAMINE).
	ReadOnly bool
	// CondStore requests CONDSTORE data (requires CONDSTORE).
	CondStore bool
}

// FetchOptions selects which message fields Fetch returns. UID is always
// fetched. Body fetches the raw message bytes. References asks the server for
// the References header (a BODY.PEEK[HEADER.FIELDS (References)] section) that
// the envelope does not carry.
type FetchOptions struct {
	Flags         bool
	Envelope      bool
	InternalDate  bool
	Size          bool
	BodyStructure bool
	ModSeq        bool
	// Body requests the raw RFC 5322 message bytes.
	Body bool
	// Part selects one MIME part by its IMAP path (017). When non-empty the
	// fetch returns that part's decoded body in Message.PartBytes instead of
	// the whole message.
	Part []int
	// PrefixPart selects one MIME part by its IMAP path and returns at most the
	// first PrefixBytes of its still-encoded body in Message.Prefix
	// (BODY.PEEK[part]<0.n>), so a snippet costs no whole body.
	PrefixPart  []int
	PrefixBytes int64
	// Header requests only the message header block (BODY.PEEK[HEADER]) in
	// Message.HeaderBytes, so a >2 MiB open can build a reduced body without
	// fetching the whole message (017).
	Header bool
	// References requests the References header (never a failure when absent).
	References bool
	// ChangedSince limits the fetch to messages with a higher MODSEQ
	// (requires CONDSTORE); zero means no limit.
	ChangedSince uint64
}

// Sentinels. The existing three stay; the additions are the small closed set
// the sync and folder code needs. Server text never escapes (P2): the wrap of
// ErrServerRefused keeps the library error for logs only, and callers must
// match the sentinel, never render the chain.
var (
	// ErrServerRefused reports any server NO/BAD response. It wraps the
	// library error for logs only; the user never sees that text.
	ErrServerRefused = errors.New("imapc: server refused the command")
	// ErrFolderNotFound reports that a mailbox does not exist (NONEXISTENT or
	// TRYCREATE). It is one of the two refusals 013 distinguishes.
	ErrFolderNotFound = errors.New("imapc: folder not found")
	// ErrFolderExists reports that a mailbox already exists (ALREADYEXISTS).
	ErrFolderExists = errors.New("imapc: folder already exists")
)
