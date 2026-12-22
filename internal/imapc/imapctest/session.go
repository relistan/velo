// This file implements the fake's Session: the mailbox operations of
// imapc.Session over the shared fakeStore. Each method records the command in
// the log, consumes any scripted failure for that command, and delegates to the
// store. It never touches a socket.
package imapctest

import (
	"context"
	"time"

	"velo/internal/imapc"
)

// fakeSession is one connection's view of the shared mailbox. It embeds the auth
// conn so Login/Capabilities/Close behave as the auth suite expects.
type fakeSession struct {
	*fakeConn

	// selected is the folder this connection currently has open ("" if none).
	selected string
}

func newFakeSession(c *fakeConn) *fakeSession {
	return &fakeSession{fakeConn: c}
}

// List returns the folders matching opts.
func (s *fakeSession) List(ctx context.Context, opts *imapc.ListOptions) ([]imapc.Folder, error) {
	s.server.record("LIST")

	if err := s.takeScripted(); err != nil {
		return nil, err
	}

	pattern := "*"
	if opts != nil && opts.Pattern != "" {
		pattern = opts.Pattern
	}

	return s.server.store.list(pattern), nil
}

// Select opens a folder and returns its data.
func (s *fakeSession) Select(ctx context.Context, name string, opts *imapc.SelectOptions) (imapc.SelectData, error) {
	if opts != nil && opts.ReadOnly {
		s.server.record("EXAMINE " + name)
	} else {
		s.server.record("SELECT " + name)
	}

	if err := s.takeScripted(); err != nil {
		return imapc.SelectData{}, err
	}

	data, err := s.server.store.selectData(name)
	if err != nil {
		return imapc.SelectData{}, err
	}

	s.selected = name

	return data, nil
}

// Status queries a folder without selecting it.
func (s *fakeSession) Status(ctx context.Context, name string) (imapc.StatusData, error) {
	s.server.record("STATUS " + name)

	if err := s.takeScripted(); err != nil {
		return imapc.StatusData{}, err
	}

	return s.server.store.statusData(name)
}

// Create makes a new mailbox, advertising SPECIAL-USE attributes (013).
func (s *fakeSession) Create(ctx context.Context, name string, specialUse []imapc.Flag) error {
	s.server.record("CREATE " + name)

	if err := s.takeScripted(); err != nil {
		return err
	}

	attrs := make([]string, len(specialUse))
	for i, f := range specialUse {
		attrs[i] = string(f)
	}

	return s.server.store.createFolder(name, attrs)
}

// Rename renames (or moves) a mailbox, carrying its subtree (013).
func (s *fakeSession) Rename(ctx context.Context, oldName, newName string) error {
	s.server.record("RENAME " + oldName + " " + newName)

	if err := s.takeScripted(); err != nil {
		return err
	}

	return s.server.store.renameFolder(oldName, newName)
}

// Delete removes a mailbox (013).
func (s *fakeSession) Delete(ctx context.Context, name string) error {
	s.server.record("DELETE " + name)

	if err := s.takeScripted(); err != nil {
		return err
	}

	return s.server.store.deleteMailbox(name)
}

// Fetch returns messages by UID set.
func (s *fakeSession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	s.server.record("FETCH " + uids.String())

	if err := s.takeScripted(); err != nil {
		return nil, err
	}

	return s.server.store.fetch(s.selected, uids, opts)
}

// Store sets, adds or removes flags.
func (s *fakeSession) Store(ctx context.Context, uids imapc.UIDSet, op imapc.FlagOp, flags []imapc.Flag) error {
	s.server.record("STORE " + uids.String())

	if err := s.takeScripted(); err != nil {
		return err
	}

	return s.server.store.storeFlags(s.selected, uids, op, flags)
}

// Move moves messages, choosing MOVE or the UIDPLUS fallback from the caps.
func (s *fakeSession) Move(ctx context.Context, uids imapc.UIDSet, dest string) (imapc.MoveResult, error) {
	useMove := s.server.Capabilities().Move

	if useMove {
		s.server.record("MOVE " + uids.String())
	} else {
		s.server.record("COPY " + uids.String())
	}

	if err := s.takeScripted(); err != nil {
		return imapc.MoveResult{}, err
	}

	return s.server.store.move(s.selected, uids, dest, useMove)
}

// Expunge permanently removes the given \Deleted UIDs.
func (s *fakeSession) Expunge(ctx context.Context, uids imapc.UIDSet) error {
	s.server.record("UID EXPUNGE " + uids.String())

	if err := s.takeScripted(); err != nil {
		return err
	}

	return s.server.store.expunge(s.selected, uids)
}

// Search returns the UIDs matching the criteria.
func (s *fakeSession) Search(ctx context.Context, criteria *imapc.SearchCriteria) (imapc.UIDSet, error) {
	s.server.record("SEARCH")

	if err := s.takeScripted(); err != nil {
		return nil, err
	}

	return s.server.store.search(s.selected, criteria)
}

// Append adds a raw message to dest.
func (s *fakeSession) Append(ctx context.Context, dest string, raw []byte, flags []imapc.Flag, t time.Time) (imapc.AppendResult, error) {
	s.server.record("APPEND " + dest)

	if err := s.takeScripted(); err != nil {
		return imapc.AppendResult{}, err
	}

	flagStrings := make([]string, len(flags))
	for i, f := range flags {
		flagStrings[i] = string(f)
	}

	uid, _, err := s.server.store.appendMessage(dest, raw, flagStrings, t)
	if err != nil {
		return imapc.AppendResult{}, err
	}

	return imapc.AppendResult{UID: uid, UIDValidity: s.server.store.uidValidityOf(dest)}, nil
}

// Idle subscribes handler to updates for the selected folder and returns a
// handle. The fake delivers updates synchronously from the mutating operation,
// so a test never sleeps to observe one (plan §3).
func (s *fakeSession) Idle(ctx context.Context, handler imapc.UpdateHandler) (imapc.IdleHandle, error) {
	s.server.record("IDLE")

	sub := s.server.store.subscribe(s.selected, handler)

	return &fakeIdleHandle{store: s.server.store, sub: sub, done: make(chan struct{})}, nil
}

// Noop records and consumes any scripted failure.
func (s *fakeSession) Noop(ctx context.Context) error {
	s.server.record("NOOP")

	return s.takeScripted()
}

// takeScripted forwards a scripted failure (or nil).
func (s *fakeSession) takeScripted() error {
	return s.server.takeScripted()
}

// fakeIdleHandle unsubscribes on Stop; Stop is idempotent.
type fakeIdleHandle struct {
	store *fakeStore
	sub   *idleSub
	done  chan struct{}
	once  bool
}

func (h *fakeIdleHandle) Stop() error {
	if !h.once {
		h.once = true
		h.store.unsubscribe(h.sub)
		close(h.done)
	}

	return nil
}
