package imapc

import (
	"context"
	"time"

	"github.com/emersion/go-imap/v2"
)

// This file implements Session's real operations as thin translations over
// go-imap. Each method checks ctx up front and maps library errors to Velo
// sentinels through mapError. go-imap commands do not take a context once
// written, so an in-flight command is bounded by the library's socket timeouts
// (30 s response, 5 min literal); callers use ctx to avoid starting commands
// and to bound dialing and login.

// List returns the mailboxes matching opts.
func (c *conn) List(ctx context.Context, opts *ListOptions) ([]Folder, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	ref, pattern := "", "*"
	listOpts := &imap.ListOptions{}

	if opts != nil {
		ref = opts.Reference
		if opts.Pattern != "" {
			pattern = opts.Pattern
		}

		listOpts.ReturnSpecialUse = opts.SpecialUse
	}

	data, err := c.client.List(ref, pattern, listOpts).Collect()
	if err != nil {
		return nil, mapError(err)
	}

	folders := make([]Folder, 0, len(data))
	for _, d := range data {
		folders = append(folders, toFolder(d))
	}

	return folders, nil
}

// Select (or EXAMINE) opens a mailbox.
func (c *conn) Select(ctx context.Context, name string, opts *SelectOptions) (SelectData, error) {
	if err := ctx.Err(); err != nil {
		return SelectData{}, err
	}

	selOpts := &imap.SelectOptions{}
	if opts != nil {
		selOpts.ReadOnly = opts.ReadOnly
		selOpts.CondStore = opts.CondStore
	}

	data, err := c.client.Select(name, selOpts).Wait()
	if err != nil {
		return SelectData{}, mapError(err)
	}

	return toSelectData(data), nil
}

// Status queries a mailbox without selecting it. HIGHESTMODSEQ is requested
// only when the server advertises CONDSTORE, so a plain server does not reject
// an unknown STATUS item.
func (c *conn) Status(ctx context.Context, name string) (StatusData, error) {
	if err := ctx.Err(); err != nil {
		return StatusData{}, err
	}

	opts := &imap.StatusOptions{
		NumMessages: true,
		UIDNext:     true,
		UIDValidity: true,
		NumUnseen:   true,
	}

	if c.Capabilities().Condstore {
		opts.HighestModSeq = true
	}

	data, err := c.client.Status(name, opts).Wait()
	if err != nil {
		return StatusData{}, mapError(err)
	}

	return toStatusData(data), nil
}

// Create makes a new mailbox, advertising SPECIAL-USE attributes when supported
// (013, SPEC §8.2).
func (c *conn) Create(ctx context.Context, name string, specialUse []Flag) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	opts := &imap.CreateOptions{}
	for _, f := range specialUse {
		opts.SpecialUse = append(opts.SpecialUse, imap.MailboxAttr(f))
	}

	return mapError(c.client.Create(name, opts).Wait())
}

// Rename renames or moves a mailbox (013).
func (c *conn) Rename(ctx context.Context, oldName, newName string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	return mapError(c.client.Rename(oldName, newName, nil).Wait())
}

// Delete removes a mailbox (013).
func (c *conn) Delete(ctx context.Context, name string) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	return mapError(c.client.Delete(name).Wait())
}

// Fetch returns messages by UID set.
func (c *conn) Fetch(ctx context.Context, uids UIDSet, opts *FetchOptions) ([]Message, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	fetchOpts := &imap.FetchOptions{UID: true}

	var (
		bodySection   *imap.FetchItemBodySection
		partSection   *imap.FetchItemBodySection
		partMIME      *imap.FetchItemBodySection
		refsSection   *imap.FetchItemBodySection
		headerSection *imap.FetchItemBodySection
		prefixSection *imap.FetchItemBodySection
	)

	if opts != nil {
		fetchOpts.Flags = opts.Flags
		fetchOpts.Envelope = opts.Envelope
		fetchOpts.InternalDate = opts.InternalDate
		fetchOpts.RFC822Size = opts.Size
		fetchOpts.BodyStructure = boolToBodyStructure(opts.BodyStructure)
		fetchOpts.ModSeq = opts.ModSeq
		fetchOpts.ChangedSince = opts.ChangedSince

		if opts.Body {
			bodySection = &imap.FetchItemBodySection{Peek: true}
			fetchOpts.BodySection = append(fetchOpts.BodySection, bodySection)
		}

		if len(opts.Part) > 0 {
			// BODY[part] carries the part's body (a multipart part's section
			// includes that part's headers), while BODY[part.MIME] always
			// carries the part's MIME headers. A non-multipart message's part 1
			// body omits its headers, so keep both and rebuild the entity.
			partSection = &imap.FetchItemBodySection{
				Part: append([]int(nil), opts.Part...),
				Peek: true,
			}
			partMIME = &imap.FetchItemBodySection{
				Part:      append([]int(nil), opts.Part...),
				Specifier: imap.PartSpecifierMIME,
				Peek:      true,
			}
			fetchOpts.BodySection = append(fetchOpts.BodySection, partSection, partMIME)
		}

		if len(opts.PrefixPart) > 0 && opts.PrefixBytes > 0 {
			prefixSection = &imap.FetchItemBodySection{
				Part:    append([]int(nil), opts.PrefixPart...),
				Partial: &imap.SectionPartial{Size: opts.PrefixBytes},
				Peek:    true,
			}
			fetchOpts.BodySection = append(fetchOpts.BodySection, prefixSection)
		}

		if opts.Header {
			headerSection = &imap.FetchItemBodySection{Specifier: imap.PartSpecifierHeader, Peek: true}
			fetchOpts.BodySection = append(fetchOpts.BodySection, headerSection)
		}

		if opts.References {
			refsSection = referencesSection()
			fetchOpts.BodySection = append(fetchOpts.BodySection, refsSection)
		}
	}

	bufs, err := c.client.Fetch(fromUIDSet(uids), fetchOpts).Collect()
	if err != nil {
		return nil, mapError(err)
	}

	msgs := make([]Message, 0, len(bufs))
	for _, buf := range bufs {
		msg := toMessage(buf, bodySection, partSection, partMIME, refsSection, headerSection)

		if prefixSection != nil {
			data := buf.FindBodySection(prefixSection)
			// A server that ignores the range must not widen the read.
			if int64(len(data)) > opts.PrefixBytes {
				data = data[:opts.PrefixBytes]
			}

			msg.Prefix = append([]byte(nil), data...)
		}

		msgs = append(msgs, msg)
	}

	return msgs, nil
}

// referencesSection is the BODY.PEEK[HEADER.FIELDS (References)] section that
// carries the threading References header the envelope omits.
func referencesSection() *imap.FetchItemBodySection {
	return &imap.FetchItemBodySection{
		Specifier:    imap.PartSpecifierHeader,
		HeaderFields: []string{"References"},
		Peek:         true,
	}
}

// Store sets, adds or removes flags.
func (c *conn) Store(ctx context.Context, uids UIDSet, op FlagOp, flags []Flag) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	cmd := c.client.Store(fromUIDSet(uids), &imap.StoreFlags{
		Op:     storeOp(op),
		Silent: true,
		Flags:  fromFlags(flags),
	}, nil)

	return mapError(cmd.Close())
}

// Move moves messages, using MOVE when available and a UIDPLUS COPY+STORE+
// EXPUNGE fallback otherwise (go-imap picks the path from the caps; both leave
// unrelated \Deleted mail untouched, plan §3).
func (c *conn) Move(ctx context.Context, uids UIDSet, dest string) (MoveResult, error) {
	if err := ctx.Err(); err != nil {
		return MoveResult{}, err
	}

	data, err := c.client.Move(fromUIDSet(uids), dest).Wait()
	if err != nil {
		return MoveResult{}, mapError(err)
	}

	return MoveResult{
		UIDValidity: data.UIDValidity,
		SourceUIDs:  numSetToUIDSet(data.SourceUIDs),
		DestUIDs:    numSetToUIDSet(data.DestUIDs),
	}, nil
}

// Expunge permanently removes the given \Deleted UIDs (UID EXPUNGE).
func (c *conn) Expunge(ctx context.Context, uids UIDSet) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	_, err := c.client.UIDExpunge(fromUIDSet(uids)).Collect()

	return mapError(err)
}

// Search returns the UIDs matching the criteria.
func (c *conn) Search(ctx context.Context, criteria *SearchCriteria) (UIDSet, error) {
	if err := ctx.Err(); err != nil {
		return nil, err
	}

	data, err := c.client.UIDSearch(toSearchCriteria(criteria), nil).Wait()
	if err != nil {
		return nil, mapError(err)
	}

	uidSet, ok := data.All.(imap.UIDSet)
	if !ok {
		return nil, nil
	}

	return toUIDSet(uidSet), nil
}

// Append adds a raw RFC 5322 message to dest.
func (c *conn) Append(ctx context.Context, dest string, raw []byte, flags []Flag, t time.Time) (AppendResult, error) {
	if err := ctx.Err(); err != nil {
		return AppendResult{}, err
	}

	cmd := c.client.Append(dest, int64(len(raw)), &imap.AppendOptions{
		Flags: fromFlags(flags),
		Time:  t,
	})

	if _, err := cmd.Write(raw); err != nil {
		_ = cmd.Close()

		return AppendResult{}, mapError(err)
	}

	if err := cmd.Close(); err != nil {
		return AppendResult{}, mapError(err)
	}

	data, err := cmd.Wait()
	if err != nil {
		return AppendResult{}, mapError(err)
	}

	return AppendResult{UID: UID(data.UID), UIDValidity: data.UIDValidity}, nil
}

// Noop keeps the connection alive and flushes pending updates.
func (c *conn) Noop(ctx context.Context) error {
	if err := ctx.Err(); err != nil {
		return err
	}

	return mapError(c.client.Noop().Wait())
}

// storeOp converts Velo's FlagOp into go-imap's StoreFlagsOp.
func storeOp(op FlagOp) imap.StoreFlagsOp {
	switch op {
	case FlagOpAdd:
		return imap.StoreFlagsAdd
	case FlagOpDel:
		return imap.StoreFlagsDel
	default:
		return imap.StoreFlagsSet
	}
}

// boolToBodyStructure requests BODYSTRUCTURE when enabled.
func boolToBodyStructure(enabled bool) *imap.FetchItemBodyStructure {
	if !enabled {
		return nil
	}

	return &imap.FetchItemBodyStructure{Extended: true}
}

// numSetToUIDSet converts a go-imap CopyData/MoveData UID set. The data is
// always a UIDSet for UID commands; an empty result returns an empty set.
func numSetToUIDSet(set imap.NumSet) UIDSet {
	if uidSet, ok := set.(imap.UIDSet); ok {
		return toUIDSet(uidSet)
	}

	return nil
}
