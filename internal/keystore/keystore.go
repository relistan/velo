// Package keystore keeps a user's vault key in the user's own mailbox (SPEC
// §5.6): "the database holds the lock, the mailbox holds the key". The key seals
// the user's separate SMTP password (internal/vault), and lives only as one small
// message in a dedicated, unsubscribed IMAP folder (default "Velo"), so a stolen
// velo.db yields no password without mailbox access.
//
// Every operation is best-effort. A read-only account, a refused CREATE or APPEND,
// a deleted message or a server error is "no key": the caller falls back to
// per-session credentials and never fails a sign-in on it. Each operation runs
// inside one injected-clock budget and closes the session if the budget runs out.
//
// The package reads no clock but the injected one, takes its random source as a
// dependency, owns no goroutine beyond one it joins before returning, and never
// logs. Errors carry the failing Stage and never the key, the blob or a password.
package keystore

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	netmail "net/mail"
	"slices"
	"strings"
	"sync"
	"time"

	"velo/internal/imapc"
	"velo/internal/vault"
)

const (
	// DefaultFolder is the folder name the key message lives in when the operator
	// does not choose another.
	DefaultFolder = "Velo"

	// headerKeyID names the header the key message carries its key id in, which is
	// what the server-side SEARCH finds it by.
	headerKeyID = "X-Velo-Vault-Key-Id"
	// messageID is the fixed Message-ID of the key message, the fallback SEARCH key
	// for a message whose key-id header a server stripped.
	messageID = "<velo-vault-key@velo.invalid>"
	// maxMessageBytes caps what Fetch will parse: the key message is a few hundred
	// bytes, so anything larger is not ours.
	maxMessageBytes = 64 << 10
)

var (
	// ErrNoKey reports that the mailbox holds no key message: no folder, or no
	// message in it. It is the normal answer for a user who never saved a separate
	// SMTP password, so a caller does not log it as a failure.
	ErrNoKey = errors.New("keystore: no vault key in the mailbox")
	// ErrUnavailable is matched by every *Error: the key store could not be read or
	// written, and the caller should fall back to per-session credentials.
	ErrUnavailable = errors.New("keystore: key store unavailable")
	// ErrTimeout reports that the operation exceeded its budget.
	ErrTimeout = errors.New("keystore: timed out")
)

// Stage names the step an operation failed at, so a caller can log which one
// without the error carrying anything sensitive.
type Stage string

// The stages an operation reports.
const (
	StageDial     Stage = "dial"
	StageLogin    Stage = "login"
	StageList     Stage = "list"
	StageCreate   Stage = "create"
	StageSelect   Stage = "select"
	StageSearch   Stage = "search"
	StageFetch    Stage = "fetch"
	StageParse    Stage = "parse"
	StageGenerate Stage = "generate"
	StageAppend   Stage = "append"
	StageDelete   Stage = "delete"
	StageTimeout  Stage = "timeout"
	StageStore    Stage = "store"
)

// Error is a key-store failure at one stage. It matches ErrUnavailable and
// unwraps to the underlying cause, which never holds the key.
type Error struct {
	Stage Stage
	Err   error
}

// Error renders the stage and cause.
func (e *Error) Error() string { return "keystore: " + string(e.Stage) + ": " + e.Err.Error() }

// Unwrap returns the underlying cause.
func (e *Error) Unwrap() error { return e.Err }

// Is makes every *Error match ErrUnavailable.
func (e *Error) Is(target error) bool { return target == ErrUnavailable }

// StageOf returns the stage err failed at, or "" when err is not an *Error.
func StageOf(err error) Stage {
	var ke *Error
	if errors.As(err, &ke) {
		return ke.Stage
	}

	return ""
}

// Clock is the slice of time the store needs: the instant stamped on the key
// message and a timer channel for the budget. clockwork.Clock satisfies it.
type Clock interface {
	Now() time.Time
	After(d time.Duration) <-chan time.Time
}

// Config is the store's policy.
type Config struct {
	// Folder is the key folder's name before any namespace prefix; "" is
	// DefaultFolder.
	Folder string
	// Timeout is the budget for one Fetch or Ensure, including a dial and login
	// where the caller makes them. Zero means no budget, which only a test uses.
	Timeout time.Duration
}

// Store reads and writes the key message through an authenticated session.
type Store struct {
	rand    io.Reader
	clock   Clock
	folder  string
	timeout time.Duration
}

// New builds a store. rand mints a new key and clock stamps its message and times
// the budget.
func New(rand io.Reader, clock Clock, cfg Config) *Store {
	folder := cfg.Folder
	if folder == "" {
		folder = DefaultFolder
	}

	return &Store{rand: rand, clock: clock, folder: folder, timeout: cfg.Timeout}
}

// Fetch returns the user's vault key from the mailbox behind sess, which must
// already be logged in. It returns ErrNoKey when the mailbox holds none, and an
// *Error (matching ErrUnavailable) for any failure. It never creates anything and
// opens the folder read-only. If the budget runs out it closes sess.
func (s *Store) Fetch(ctx context.Context, sess imapc.Session) (vault.Key, error) {
	sl := &slot{}
	sl.adopt(sess)

	return s.run(ctx, sl, func() (vault.Key, error) { return s.fetch(ctx, sess) })
}

// Ensure is Fetch that also creates the key when it is absent: it makes the
// folder, appends a fresh key message and resolves a first-use race (below). It
// returns the key the mailbox ends up holding. If the budget runs out it closes
// sess.
func (s *Store) Ensure(ctx context.Context, sess imapc.Session) (vault.Key, error) {
	sl := &slot{}
	sl.adopt(sess)

	return s.run(ctx, sl, func() (vault.Key, error) { return s.ensure(ctx, sess) })
}

// run executes fn on its own goroutine and waits for it inside the budget. When
// the budget or ctx ends first it closes whatever sl holds, which unblocks a
// command stuck on the wire (a close, not a cancellation, is what the IMAP client
// honours), then joins fn so no goroutine outlives the call.
func (s *Store) run(ctx context.Context, sl *slot, fn func() (vault.Key, error)) (vault.Key, error) {
	type outcome struct {
		key vault.Key
		err error
	}

	done := make(chan outcome, 1)

	go func() {
		key, err := fn()
		done <- outcome{key: key, err: err}
	}()

	var expiry <-chan time.Time
	if s.timeout > 0 {
		expiry = s.clock.After(s.timeout)
	}

	select {
	case out := <-done:
		return out.key, out.err
	case <-expiry:
		sl.close()
		<-done

		return vault.Key{}, &Error{Stage: StageTimeout, Err: ErrTimeout}
	case <-ctx.Done():
		sl.close()
		<-done

		return vault.Key{}, &Error{Stage: StageTimeout, Err: ctx.Err()}
	}
}

// fetch is Fetch without the budget.
func (s *Store) fetch(ctx context.Context, sess imapc.Session) (vault.Key, error) {
	name, found, err := s.locate(ctx, sess)
	if err != nil {
		return vault.Key{}, err
	}

	if !found {
		return vault.Key{}, ErrNoKey
	}

	return s.fetchIn(ctx, sess, name)
}

// ensure is Ensure without the budget.
func (s *Store) ensure(ctx context.Context, sess imapc.Session) (vault.Key, error) {
	name, found, err := s.locate(ctx, sess)
	if err != nil {
		return vault.Key{}, err
	}

	if found {
		key, err := s.fetchIn(ctx, sess, name)
		if !errors.Is(err, ErrNoKey) {
			return key, err
		}
	} else if err := sess.Create(ctx, name, nil); err != nil && !errors.Is(err, imapc.ErrFolderExists) {
		return vault.Key{}, &Error{Stage: StageCreate, Err: err}
	}

	mine, err := vault.NewKey(s.rand)
	if err != nil {
		return vault.Key{}, &Error{Stage: StageGenerate, Err: err}
	}

	// The folder is deliberately not subscribed and INBOX is never touched. \Seen
	// keeps the message from showing up as new mail anywhere.
	if _, err := sess.Append(
		ctx, name, s.message(mine), []imapc.Flag{imapc.FlagSeen}, s.clock.Now(),
	); err != nil {
		return vault.Key{}, &Error{Stage: StageAppend, Err: err}
	}

	return s.converge(ctx, sess, name, mine)
}

// fetchIn reads the key from an existing folder, read-only.
func (s *Store) fetchIn(ctx context.Context, sess imapc.Session, name string) (vault.Key, error) {
	if err := s.open(ctx, sess, name, true); err != nil {
		return vault.Key{}, err
	}

	return s.lowest(ctx, sess)
}

// converge settles the first-use race after mine was appended. Two sessions may
// both have found no key and both appended, so the rule is: search again and the
// lowest UID wins. UIDs are assigned in commit order, so every racer sees the
// same winner. A loser removes its own message and adopts the winner's key.
func (s *Store) converge(ctx context.Context, sess imapc.Session, name string, mine vault.Key) (vault.Key, error) {
	if err := s.open(ctx, sess, name, false); err != nil {
		return vault.Key{}, err
	}

	winner, err := s.lowest(ctx, sess)
	if errors.Is(err, ErrNoKey) {
		// Our own append is not visible: the server lost it, which is a failure,
		// not a missing key.
		return vault.Key{}, &Error{Stage: StageSearch, Err: errors.New("appended key message not found")}
	}

	if err != nil {
		return vault.Key{}, err
	}

	if winner.ID() == mine.ID() {
		return mine, nil
	}

	// A cleanup failure leaves a stray message with a higher UID, which never wins
	// because the lowest does, so it is not worth failing a key we already have.
	_ = s.remove(ctx, sess, mine.ID())

	return winner, nil
}

// remove deletes the messages carrying keyID: \Deleted, then UID EXPUNGE so no
// other \Deleted message in the folder is disturbed.
func (s *Store) remove(ctx context.Context, sess imapc.Session, keyID string) error {
	uids, err := s.search(ctx, sess, imapc.HeaderField{Key: headerKeyID, Value: keyID})
	if err != nil || len(uids) == 0 {
		return err
	}

	set := imapc.UIDs(uids...)

	if err := sess.Store(ctx, set, imapc.FlagOpAdd, []imapc.Flag{imapc.FlagDeleted}); err != nil {
		return &Error{Stage: StageDelete, Err: err}
	}

	if err := sess.Expunge(ctx, set); err != nil {
		return &Error{Stage: StageDelete, Err: err}
	}

	return nil
}

// open selects (or examines) the key folder. A folder that vanished since LIST is
// "no key".
func (s *Store) open(ctx context.Context, sess imapc.Session, name string, readOnly bool) error {
	_, err := sess.Select(ctx, name, &imapc.SelectOptions{ReadOnly: readOnly})
	if errors.Is(err, imapc.ErrFolderNotFound) {
		return ErrNoKey
	}

	if err != nil {
		return &Error{Stage: StageSelect, Err: err}
	}

	return nil
}

// lowest returns the key in the lowest-UID key message of the selected folder, or
// ErrNoKey when there is none.
func (s *Store) lowest(ctx context.Context, sess imapc.Session) (vault.Key, error) {
	// The key-id header is the primary search; a server that strips unknown
	// headers is caught by the fixed Message-ID.
	uids, err := s.search(ctx, sess, imapc.HeaderField{Key: headerKeyID})
	if err != nil {
		return vault.Key{}, err
	}

	if len(uids) == 0 {
		uids, err = s.search(ctx, sess, imapc.HeaderField{Key: "Message-ID", Value: messageID})
		if err != nil {
			return vault.Key{}, err
		}
	}

	if len(uids) == 0 {
		return vault.Key{}, ErrNoKey
	}

	msgs, err := sess.Fetch(ctx, imapc.UIDs(uids[0]), &imapc.FetchOptions{Body: true})
	if err != nil {
		return vault.Key{}, &Error{Stage: StageFetch, Err: err}
	}

	if len(msgs) != 1 {
		return vault.Key{}, &Error{Stage: StageFetch, Err: errors.New("key message not returned")}
	}

	key, err := parse(msgs[0].BodyBytes)
	if err != nil {
		return vault.Key{}, &Error{Stage: StageParse, Err: err}
	}

	return key, nil
}

// search returns the UIDs of the selected folder's messages matching one header
// criterion, ascending. An empty Value matches every message that has the header.
func (s *Store) search(ctx context.Context, sess imapc.Session, h imapc.HeaderField) ([]imapc.UID, error) {
	set, err := sess.Search(ctx, &imapc.SearchCriteria{Header: []imapc.HeaderField{h}})
	if err != nil {
		return nil, &Error{Stage: StageSearch, Err: err}
	}

	uids, ok := set.Nums()
	if !ok {
		return nil, &Error{Stage: StageSearch, Err: errors.New("search returned a dynamic UID set")}
	}

	slices.Sort(uids)

	return slices.Compact(uids), nil
}

// locate lists the mailbox and returns the full name of the key folder, honouring
// the server's hierarchy delimiter and namespace prefix, and whether it exists.
func (s *Store) locate(ctx context.Context, sess imapc.Session) (name string, found bool, err error) {
	folders, err := sess.List(ctx, &imapc.ListOptions{Pattern: "*"})
	if err != nil {
		return "", false, &Error{Stage: StageList, Err: err}
	}

	name = namespacePrefix(folders) + s.folder

	for _, f := range folders {
		if f.Name == name {
			return name, true, nil
		}
	}

	return name, false, nil
}

// namespacePrefix is the prefix a new top-level folder needs on this server. A
// server such as Dovecot with an "INBOX." namespace lists every personal folder
// beneath INBOX (INBOX, INBOX.Sent, ...), and refuses a top-level CREATE. When
// every folder is INBOX or below it the prefix is "INBOX" plus the delimiter;
// otherwise (a folder exists outside INBOX, or INBOX stands alone) the namespace
// is the root and the prefix is empty.
func namespacePrefix(folders []imapc.Folder) string {
	delim := hierarchyDelimiter(folders)
	if delim == 0 {
		return ""
	}

	prefix := "INBOX" + string(delim)
	nested := false

	for _, f := range folders {
		switch {
		case strings.EqualFold(f.Name, "INBOX"):
		case len(f.Name) > len(prefix) && strings.EqualFold(f.Name[:len(prefix)], prefix):
			nested = true
		default:
			return ""
		}
	}

	if !nested {
		return ""
	}

	return prefix
}

// hierarchyDelimiter is the server's hierarchy delimiter: INBOX's when LIST shows
// it, otherwise any folder's, otherwise '/'. Zero means a flat namespace.
func hierarchyDelimiter(folders []imapc.Folder) rune {
	for _, f := range folders {
		if strings.EqualFold(f.Name, "INBOX") {
			return f.Delimiter
		}
	}

	for _, f := range folders {
		if f.Delimiter != 0 {
			return f.Delimiter
		}
	}

	return '/'
}

// message renders the key message as an RFC 5322 message with CRLF line endings:
// the key id and a fixed Message-ID in the headers, a short warning, then the
// base64 key as the last line of the body.
func (s *Store) message(key vault.Key) []byte {
	var b bytes.Buffer

	line := func(text string) { b.WriteString(text + "\r\n") }

	line("Message-ID: " + messageID)
	line(headerKeyID + ": " + key.ID())
	line("Subject: Velo vault key (do not delete)")
	line("From: Velo <velo@velo.invalid>")
	line("Date: " + s.clock.Now().UTC().Format(time.RFC1123Z))
	line("MIME-Version: 1.0")
	line("Content-Type: text/plain; charset=utf-8")
	line("Content-Transfer-Encoding: 7bit")
	line("")
	line("This message holds the key that protects the separate sending password Velo")
	line("stores for your account. Do not delete or edit it, or Velo will ask for that")
	line("password again. It is safe to ignore.")
	line("")
	line(base64.StdEncoding.EncodeToString(key.Bytes()))

	return b.Bytes()
}

// parse reads the key back out of a key message: the last non-blank body line is
// the base64 key, and a key-id header, when present, must name that key.
func parse(raw []byte) (vault.Key, error) {
	if len(raw) == 0 || len(raw) > maxMessageBytes {
		return vault.Key{}, errors.New("key message has an unexpected size")
	}

	msg, err := netmail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return vault.Key{}, fmt.Errorf("read message: %w", err)
	}

	body, err := io.ReadAll(io.LimitReader(msg.Body, maxMessageBytes))
	if err != nil {
		return vault.Key{}, fmt.Errorf("read body: %w", err)
	}

	lines := strings.Split(strings.TrimSpace(string(body)), "\n")

	decoded, err := base64.StdEncoding.DecodeString(strings.TrimSpace(lines[len(lines)-1]))
	if err != nil {
		return vault.Key{}, errors.New("key line is not base64")
	}

	key, err := vault.ParseKey(decoded)
	if err != nil {
		return vault.Key{}, errors.New("key line is not a 32-byte key")
	}

	if id := strings.TrimSpace(msg.Header.Get(headerKeyID)); id != "" && id != key.ID() {
		return vault.Key{}, errors.New("key id header does not match the key")
	}

	return key, nil
}

// slot guards the session an operation is using so the budget branch can close
// it. adopt returns false when close already ran (the dial lost the race with the
// budget); close is idempotent.
type slot struct {
	mu     sync.Mutex
	conn   io.Closer
	closed bool
}

// adopt stores c and reports whether it may be used. If the slot was already
// closed, it closes c and returns false.
func (s *slot) adopt(c io.Closer) bool {
	s.mu.Lock()
	if s.closed {
		s.mu.Unlock()

		_ = c.Close()

		return false
	}

	s.conn = c

	s.mu.Unlock()

	return true
}

// close closes any adopted session and marks the slot closed, so a dial that
// finishes later is closed on adopt.
func (s *slot) close() {
	s.mu.Lock()
	s.closed = true
	c := s.conn
	s.conn = nil
	s.mu.Unlock()

	if c != nil {
		_ = c.Close()
	}
}
