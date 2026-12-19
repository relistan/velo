package mailbox

import (
	"errors"
	"sort"
	"strings"
)

// This file is the pure action planner (SPEC §8.4, §8.5, §19; TESTING §8.1).
// It translates a mailbox action plus a selection into ordered logical IMAP
// operations and the inverse operations for undo. It performs no I/O and
// imports only the standard library: the worker (021) adapts these operations
// onto imapc.Session calls and owns the undo registry/window.

// ActionKind names an action from SPEC §8.4.
type ActionKind string

const (
	ActionArchive       ActionKind = "archive"
	ActionDelete        ActionKind = "delete"
	ActionDeleteForever ActionKind = "delete_forever"
	ActionEmptyTrash    ActionKind = "empty_trash"
	ActionEmptyJunk     ActionKind = "empty_junk"
	ActionReportSpam    ActionKind = "report_spam"
	ActionNotSpam       ActionKind = "not_spam"
	ActionStar          ActionKind = "star"
	ActionUnstar        ActionKind = "unstar"
	ActionMarkRead      ActionKind = "mark_read"
	ActionMarkUnread    ActionKind = "mark_unread"
	ActionMove          ActionKind = "move"
)

// ViewKind names the current view (SPEC §8.3). It governs Move-to scoping:
// folder views act only on messages in the view's folder, while Starred, All
// Mail and Search accept each message from its own folder.
type ViewKind string

const (
	ViewInbox   ViewKind = "inbox"
	ViewStarred ViewKind = "starred"
	ViewSent    ViewKind = "sent"
	ViewDrafts  ViewKind = "drafts"
	ViewSpam    ViewKind = "spam"
	ViewTrash   ViewKind = "trash"
	ViewArchive ViewKind = "archive"
	ViewAll     ViewKind = "all"
	ViewFolder  ViewKind = "folder"
	ViewSearch  ViewKind = "search"
)

// Message is one cache row the planner may act on. Messages are supplied
// oldest first (018 detail order); the newest is the last one. Role is "" for
// a plain folder. ID is an opaque handle the executor uses to locate the cache
// row; the planner never reads it.
type Message struct {
	ID        int64
	UID       uint32
	Folder    string
	Role      string
	Flags     []string
	MessageID string
}

// FolderInfo is the slice of a folder catalog the planner needs.
type FolderInfo struct {
	Name            string
	Role            string
	KeywordsAllowed bool
}

// Caps is the server capability set that changes the plan. A move itself is
// always logical: MOVE versus COPY+STORE+EXPUNGE is decided inside imapc.
type Caps struct {
	Move             bool
	UIDPlus          bool
	Gmail            bool // X-GM-EXT-1
	CreateSpecialUse bool
}

// View is the current view. Folder is the view's folder name for folder views;
// Role may identify it when a name is not supplied.
type View struct {
	Kind   ViewKind
	Folder string
	Role   string
}

// Selection is the messages the action acts on. Single restricts the action
// to Messages[0] (the user selected one message inside a conversation).
type Selection struct {
	Messages []Message
	Single   bool
}

// Request is the planner's whole input. WholeFolder is the authoritative set
// of messages in the role folder for Empty Trash/Junk; the planner never
// derives it from Selection and never emits a bare folder-wide EXPUNGE.
type Request struct {
	Action      ActionKind
	Target      string // ActionMove destination folder
	Selection   Selection
	View        View
	Folders     []FolderInfo
	Caps        Caps
	WholeFolder []Message
}

// OpKind names one logical operation.
type OpKind string

const (
	OpCreateFolder OpKind = "create_folder"
	OpStoreFlags   OpKind = "store_flags"
	OpMove         OpKind = "move"
	OpExpunge      OpKind = "expunge"
)

// FlagOp is the mutation a StoreFlags operation performs.
type FlagOp string

const (
	FlagAdd FlagOp = "add"
	FlagDel FlagOp = "del"
	FlagSet FlagOp = "set"
)

// MoveMessage carries the source UID and stable Message-ID of a message being
// moved. Inverse moves leave UID zero: a destination UID exists only after
// execution (COPYUID), and the planner never invents one.
type MoveMessage struct {
	UID       uint32
	MessageID string
}

// Op is one logical IMAP operation. Fields apply by Kind:
//
//	OpCreateFolder  Name, SpecialUse
//	OpStoreFlags    Folder, UIDs, FlagOp, Flags
//	OpMove          Folder, Dest, Messages, CopyOf
//	OpExpunge       Folder, UIDs
type Op struct {
	Kind OpKind

	Name       string
	SpecialUse bool
	Folder     string
	UIDs       []uint32
	FlagOp     FlagOp
	Flags      []string
	Dest       string
	Messages   []MoveMessage
	CopyOf     int // inverse moves: index into the forward Ops list; -1 otherwise
}

// ActionPlan is the ordered forward operation list plus its inverse. Undoable
// is false for delete forever and the two empty actions. A no-op plan has no
// ops and Undoable false.
type ActionPlan struct {
	Ops      []Op
	Inverse  []Op
	Undoable bool
}

var (
	// ErrNoDestination means a role folder needed by the action is absent from
	// the supplied catalog.
	ErrNoDestination = errors.New("mailbox: destination folder missing")
	// ErrCannotCreateArchive means the action needs an Archive folder but the
	// catalog lacks one and CREATE-SPECIAL-USE is unavailable.
	ErrCannotCreateArchive = errors.New("mailbox: cannot create Archive")
)

const (
	flagDeleted  = "\\Deleted"
	flagFlagged  = "\\Flagged"
	flagSeen     = "\\Seen"
	flagJunk     = "$Junk"
	flagNotJunk  = "$NotJunk"
	archiveName  = "Archive"
	createCopyOf = -1
)

// Plan turns a request into logical operations and their inverses. It is pure
// and deterministic: folder groups and UIDs are sorted, and map iteration
// order never reaches the output.
func Plan(req Request) (ActionPlan, error) {
	switch req.Action {
	case ActionArchive:
		return planArchive(req)
	case ActionDelete:
		return planMove(req)
	case ActionMove:
		return planMove(req)
	case ActionDeleteForever:
		return planExpunge(req.Selection.Messages, false), nil
	case ActionEmptyTrash, ActionEmptyJunk:
		return planExpunge(req.WholeFolder, false), nil
	case ActionReportSpam:
		return planSpam(req, RoleJunk, flagJunk, flagNotJunk)
	case ActionNotSpam:
		return planSpam(req, RoleInbox, flagNotJunk, flagJunk)
	case ActionStar:
		return planFlagNewest(req, flagFlagged, true)
	case ActionUnstar:
		return planFlagAll(req, flagFlagged, false)
	case ActionMarkRead:
		return planFlagAll(req, flagSeen, true)
	case ActionMarkUnread:
		return planFlagNewest(req, flagSeen, false)
	default:
		return ActionPlan{}, nil
	}
}

// selected returns the scoped selection. A single-message selection narrows to
// its first message.
func selected(sel Selection) []Message {
	if sel.Single {
		if len(sel.Messages) == 0 {
			return nil
		}
		return sel.Messages[:1]
	}
	return sel.Messages
}

func roleFolder(folders []FolderInfo, role string) (string, bool) {
	best := ""
	for _, f := range folders {
		if f.Role != role {
			continue
		}
		if best == "" || strings.ToLower(f.Name) < strings.ToLower(best) {
			best = f.Name
		}
	}
	return best, best != ""
}

func folderInfo(folders []FolderInfo, name string) (FolderInfo, bool) {
	for _, f := range folders {
		if f.Name == name {
			return f, true
		}
	}
	return FolderInfo{}, false
}

func keywordsAllowed(folders []FolderInfo, name string) bool {
	f, ok := folderInfo(folders, name)
	return ok && f.KeywordsAllowed
}

func hasFlag(m Message, flag string) bool {
	for _, f := range m.Flags {
		if strings.EqualFold(f, flag) {
			return true
		}
	}
	return false
}

// folderGroup is a deterministic group of messages in one source folder.
type folderGroup struct {
	folder string
	msgs   []Message
}

// groupByFolder returns groups sorted by folder name and messages sorted by
// UID, so planning the same input twice yields byte-identical op order.
func groupByFolder(msgs []Message) []folderGroup {
	byFolder := make(map[string][]Message)
	for _, m := range msgs {
		byFolder[m.Folder] = append(byFolder[m.Folder], m)
	}
	names := make([]string, 0, len(byFolder))
	for name := range byFolder {
		names = append(names, name)
	}
	sort.Strings(names)

	out := make([]folderGroup, 0, len(names))
	for _, name := range names {
		g := byFolder[name]
		sort.SliceStable(g, func(i, j int) bool { return g[i].UID < g[j].UID })
		out = append(out, folderGroup{folder: name, msgs: g})
	}
	return out
}

func uidsOf(msgs []Message) []uint32 {
	uids := make([]uint32, 0, len(msgs))
	for _, m := range msgs {
		uids = append(uids, m.UID)
	}
	sort.Slice(uids, func(i, j int) bool { return uids[i] < uids[j] })
	return uids
}

func moveMessages(msgs []Message) []MoveMessage {
	out := make([]MoveMessage, 0, len(msgs))
	for _, m := range msgs {
		out = append(out, MoveMessage{UID: m.UID, MessageID: m.MessageID})
	}
	return out
}

// planMove implements Delete and Move to folder: every scoped message whose
// source folder differs from dest is moved, grouped by source folder.
func planMove(req Request) (ActionPlan, error) {
	dest := req.Target
	if req.Action == ActionDelete {
		var ok bool
		dest, ok = roleFolder(req.Folders, RoleTrash)
		if !ok {
			return ActionPlan{}, ErrNoDestination
		}
	}

	msgs := selected(req.Selection)
	if req.Action == ActionMove {
		msgs = filterMoveView(msgs, req.View)
	}

	var plan ActionPlan
	for _, g := range groupByFolder(msgs) {
		affected := make([]Message, 0, len(g.msgs))
		for _, m := range g.msgs {
			if m.Folder == dest {
				continue
			}
			affected = append(affected, m)
		}
		if len(affected) == 0 {
			continue
		}

		fwdIdx := len(plan.Ops)
		plan.Ops = append(plan.Ops, Op{
			Kind:     OpMove,
			Folder:   g.folder,
			Dest:     dest,
			Messages: moveMessages(affected),
			CopyOf:   createCopyOf,
		})
		plan.Inverse = append(plan.Inverse, inverseMove(dest, g.folder, affected, fwdIdx))
	}

	plan.Undoable = len(plan.Ops) > 0
	return plan, nil
}

// filterMoveView applies SPEC §8.4's Move-to scoping. Folder views act only on
// selected messages in the view's folder; non-folder views keep each message's
// own folder.
func filterMoveView(msgs []Message, v View) []Message {
	switch v.Kind {
	case ViewStarred, ViewAll, ViewSearch, "":
		return msgs
	}

	out := make([]Message, 0, len(msgs))
	for _, m := range msgs {
		switch {
		case v.Folder != "" && m.Folder == v.Folder:
			out = append(out, m)
		case v.Folder == "" && v.Role != "" && m.Role == v.Role:
			out = append(out, m)
		}
	}
	return out
}

// planArchive moves only the conversation's Inbox copies to the archive
// destination (SPEC §8.4). Destination precedence: Gmail's \All, then the
// archive role; with neither, CREATE Archive first when SPECIAL-USE creation is
// available.
func planArchive(req Request) (ActionPlan, error) {
	dest := ""
	if req.Caps.Gmail {
		dest, _ = roleFolder(req.Folders, RoleAll)
	}
	if dest == "" {
		dest, _ = roleFolder(req.Folders, RoleArchive)
	}

	var plan ActionPlan
	if dest == "" {
		if !req.Caps.CreateSpecialUse {
			return ActionPlan{}, ErrCannotCreateArchive
		}
		dest = archiveName
		plan.Ops = append(plan.Ops, Op{
			Kind:       OpCreateFolder,
			Name:       archiveName,
			SpecialUse: true,
		})
	}

	var inbox []Message
	for _, m := range selected(req.Selection) {
		if m.Role == RoleInbox {
			inbox = append(inbox, m)
		}
	}

	for _, g := range groupByFolder(inbox) {
		affected := make([]Message, 0, len(g.msgs))
		for _, m := range g.msgs {
			if m.Folder == dest {
				continue
			}
			affected = append(affected, m)
		}
		if len(affected) == 0 {
			continue
		}

		fwdIdx := len(plan.Ops)
		plan.Ops = append(plan.Ops, Op{
			Kind:     OpMove,
			Folder:   g.folder,
			Dest:     dest,
			Messages: moveMessages(affected),
			CopyOf:   createCopyOf,
		})
		plan.Inverse = append(plan.Inverse, inverseMove(dest, g.folder, affected, fwdIdx))
	}

	for _, op := range plan.Ops {
		if op.Kind == OpMove {
			plan.Undoable = true
			break
		}
	}
	return plan, nil
}

// planSpam implements Report spam and Not spam: store the junk keywords on the
// source folders that allow keywords, then move every affected message to dest.
// Inverse moves back first, then restores the prior keyword membership.
func planSpam(req Request, destRole, addFlag, delFlag string) (ActionPlan, error) {
	dest, ok := roleFolder(req.Folders, destRole)
	if !ok {
		return ActionPlan{}, ErrNoDestination
	}

	var msgs []Message
	for _, m := range selected(req.Selection) {
		if m.Role == RoleSent {
			continue // received messages only
		}
		if m.Folder == dest {
			continue
		}
		msgs = append(msgs, m)
	}

	type groupPlan struct {
		group    folderGroup
		affected []Message
		fwdIdx   int
		allowed  bool
		addUIDs  []uint32 // forward addFlag / inverse delFlag
		delUIDs  []uint32 // forward delFlag / inverse addFlag
	}

	var groups []groupPlan
	var plan ActionPlan
	for _, g := range groupByFolder(msgs) {
		gp := groupPlan{
			group:    g,
			affected: g.msgs,
			fwdIdx:   -1,
			allowed:  keywordsAllowed(req.Folders, g.folder),
		}
		if gp.allowed {
			var addMsgs, delMsgs []Message
			for _, m := range g.msgs {
				if !hasFlag(m, addFlag) {
					addMsgs = append(addMsgs, m)
				}
				if hasFlag(m, delFlag) {
					delMsgs = append(delMsgs, m)
				}
			}
			gp.addUIDs = uidsOf(addMsgs)
			gp.delUIDs = uidsOf(delMsgs)
		}
		groups = append(groups, gp)
	}

	// Forward: keywords precede moves, on the source folder.
	for i := range groups {
		gp := &groups[i]
		if gp.allowed && len(gp.addUIDs) > 0 {
			plan.Ops = append(plan.Ops, flagOp(gp.group.folder, gp.addUIDs, FlagAdd, addFlag))
		}
		if gp.allowed && len(gp.delUIDs) > 0 {
			plan.Ops = append(plan.Ops, flagOp(gp.group.folder, gp.delUIDs, FlagDel, delFlag))
		}
	}
	for i := range groups {
		gp := &groups[i]
		gp.fwdIdx = len(plan.Ops)
		plan.Ops = append(plan.Ops, Op{
			Kind:     OpMove,
			Folder:   gp.group.folder,
			Dest:     dest,
			Messages: moveMessages(gp.affected),
			CopyOf:   createCopyOf,
		})
	}

	// Inverse: move back first, then restore keyword membership in the source.
	for i := range groups {
		gp := &groups[i]
		plan.Inverse = append(plan.Inverse, inverseMove(dest, gp.group.folder, gp.affected, gp.fwdIdx))
	}
	for i := range groups {
		gp := &groups[i]
		if !gp.allowed {
			continue
		}
		if len(gp.addUIDs) > 0 {
			plan.Inverse = append(plan.Inverse, flagOp(gp.group.folder, gp.addUIDs, FlagDel, addFlag))
		}
		if len(gp.delUIDs) > 0 {
			plan.Inverse = append(plan.Inverse, flagOp(gp.group.folder, gp.delUIDs, FlagAdd, delFlag))
		}
	}

	plan.Undoable = len(plan.Ops) > 0
	return plan, nil
}

func inverseMove(from, back string, affected []Message, fwdIdx int) Op {
	msgs := make([]MoveMessage, 0, len(affected))
	for _, m := range affected {
		msgs = append(msgs, MoveMessage{MessageID: m.MessageID})
	}
	return Op{
		Kind:     OpMove,
		Folder:   from,
		Dest:     back,
		Messages: msgs,
		CopyOf:   fwdIdx,
	}
}

func flagOp(folder string, uids []uint32, op FlagOp, flag string) Op {
	return Op{
		Kind:   OpStoreFlags,
		Folder: folder,
		UIDs:   append([]uint32(nil), uids...),
		FlagOp: op,
		Flags:  []string{flag},
	}
}

// planFlagAll applies flag to every message not already in the desired state,
// grouped by folder. The inverse restores exactly those messages.
func planFlagAll(req Request, flag string, add bool) (ActionPlan, error) {
	msgs := selected(req.Selection)
	var plan ActionPlan
	for _, g := range groupByFolder(msgs) {
		var affected []Message
		for _, m := range g.msgs {
			if hasFlag(m, flag) == add {
				continue
			}
			affected = append(affected, m)
		}
		if len(affected) == 0 {
			continue
		}
		uids := uidsOf(affected)
		if add {
			plan.Ops = append(plan.Ops, flagOp(g.folder, uids, FlagAdd, flag))
			plan.Inverse = append(plan.Inverse, flagOp(g.folder, uids, FlagDel, flag))
		} else {
			plan.Ops = append(plan.Ops, flagOp(g.folder, uids, FlagDel, flag))
			plan.Inverse = append(plan.Inverse, flagOp(g.folder, uids, FlagAdd, flag))
		}
	}
	plan.Undoable = len(plan.Ops) > 0
	return plan, nil
}

// planFlagNewest acts on the newest message only (SPEC §8.4 star/mark-unread).
func planFlagNewest(req Request, flag string, add bool) (ActionPlan, error) {
	msgs := selected(req.Selection)
	if len(msgs) == 0 {
		return ActionPlan{}, nil
	}
	newest := msgs[len(msgs)-1]
	if hasFlag(newest, flag) == add {
		return ActionPlan{}, nil
	}

	var plan ActionPlan
	if add {
		plan.Ops = append(plan.Ops, flagOp(newest.Folder, []uint32{newest.UID}, FlagAdd, flag))
		plan.Inverse = append(plan.Inverse, flagOp(newest.Folder, []uint32{newest.UID}, FlagDel, flag))
	} else {
		plan.Ops = append(plan.Ops, flagOp(newest.Folder, []uint32{newest.UID}, FlagDel, flag))
		plan.Inverse = append(plan.Inverse, flagOp(newest.Folder, []uint32{newest.UID}, FlagAdd, flag))
	}
	plan.Undoable = true
	return plan, nil
}

// planExpunge stores \Deleted then expunges exactly the supplied UIDs, grouped
// by folder. It is used by delete forever and the two empty actions, all of
// which are not undoable.
func planExpunge(msgs []Message, undoable bool) ActionPlan {
	if len(msgs) == 0 {
		return ActionPlan{}
	}
	var plan ActionPlan
	for _, g := range groupByFolder(msgs) {
		uids := uidsOf(g.msgs)
		plan.Ops = append(plan.Ops, flagOp(g.folder, uids, FlagAdd, flagDeleted))
		plan.Ops = append(plan.Ops, Op{
			Kind:   OpExpunge,
			Folder: g.folder,
			UIDs:   append([]uint32(nil), uids...),
		})
	}
	plan.Undoable = undoable
	return plan
}
