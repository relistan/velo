package mailbox_test

import (
	"reflect"
	"testing"

	"velo/internal/mailbox"
)

// folderCatalog is the standard fixture: inbox, sent, trash, junk, archive and
// a plain folder; every folder allows keywords unless a case says otherwise.
func folderCatalog() []mailbox.FolderInfo {
	return []mailbox.FolderInfo{
		{Name: "INBOX", Role: mailbox.RoleInbox, KeywordsAllowed: true},
		{Name: "Sent", Role: mailbox.RoleSent, KeywordsAllowed: true},
		{Name: "Trash", Role: mailbox.RoleTrash, KeywordsAllowed: true},
		{Name: "Junk", Role: mailbox.RoleJunk, KeywordsAllowed: true},
		{Name: "Archive", Role: mailbox.RoleArchive, KeywordsAllowed: true},
		{Name: "Projects", KeywordsAllowed: true},
	}
}

func gmailCatalog() []mailbox.FolderInfo {
	return append(folderCatalog(), mailbox.FolderInfo{Name: "All Mail", Role: mailbox.RoleAll, KeywordsAllowed: true})
}

func msg(uid uint32, folder, role string, flags ...string) mailbox.Message {
	return mailbox.Message{UID: uid, Folder: folder, Role: role, Flags: flags, MessageID: folder + "-" + itoa(uid) + "@test"}
}

func itoa(n uint32) string {
	if n == 0 {
		return "0"
	}
	var b [10]byte
	i := len(b)
	for n > 0 {
		i--
		b[i] = byte('0' + n%10)
		n /= 10
	}
	return string(b[i:])
}

func inboxConversation() []mailbox.Message {
	return []mailbox.Message{
		msg(10, "INBOX", mailbox.RoleInbox),
		msg(20, "INBOX", mailbox.RoleInbox, "\\Seen"),
		msg(30, "Sent", mailbox.RoleSent),
	}
}

func convSelection(msgs ...mailbox.Message) mailbox.Selection {
	return mailbox.Selection{Messages: msgs}
}

// TestPlanArchive pins SPEC §8.4 archive precedence: Gmail \All beats archive,
// else the archive role, else CREATE Archive when available.
func TestPlanArchive(t *testing.T) {
	t.Parallel()

	t.Run("archive role", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionArchive,
			Selection: convSelection(inboxConversation()...),
			Folders:   folderCatalog(),
			Caps:      mailbox.Caps{Move: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || plan.Ops[0].Kind != mailbox.OpMove || plan.Ops[0].Dest != "Archive" {
			t.Fatalf("ops = %+v, want one move to Archive", plan.Ops)
		}
		// Only the Inbox copies move, not the Sent copy.
		if got := plan.Ops[0].Messages; len(got) != 2 || got[0].UID != 10 || got[1].UID != 20 {
			t.Errorf("moved = %+v, want UIDs 10,20", got)
		}
		if !plan.Undoable || len(plan.Inverse) != 1 || plan.Inverse[0].Dest != "INBOX" || plan.Inverse[0].CopyOf != 0 {
			t.Errorf("inverse = %+v undoable=%v", plan.Inverse, plan.Undoable)
		}
	})

	t.Run("gmail all wins", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionArchive,
			Selection: convSelection(inboxConversation()...),
			Folders:   gmailCatalog(),
			Caps:      mailbox.Caps{Move: true, Gmail: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Ops[0].Dest != "All Mail" {
			t.Errorf("dest = %q, want All Mail", plan.Ops[0].Dest)
		}
	})

	t.Run("creates Archive", func(t *testing.T) {
		t.Parallel()
		folders := []mailbox.FolderInfo{{Name: "INBOX", Role: mailbox.RoleInbox, KeywordsAllowed: true}}
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionArchive,
			Selection: convSelection(msg(1, "INBOX", mailbox.RoleInbox)),
			Folders:   folders,
			Caps:      mailbox.Caps{Move: true, CreateSpecialUse: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 2 || plan.Ops[0].Kind != mailbox.OpCreateFolder || plan.Ops[0].Name != "Archive" || !plan.Ops[0].SpecialUse {
			t.Fatalf("ops = %+v, want CREATE Archive then move", plan.Ops)
		}
		if !plan.Undoable {
			t.Error("plan should be undoable")
		}
	})

	t.Run("cannot create", func(t *testing.T) {
		t.Parallel()
		folders := []mailbox.FolderInfo{{Name: "INBOX", Role: mailbox.RoleInbox}}
		_, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionArchive,
			Selection: convSelection(msg(1, "INBOX", mailbox.RoleInbox)),
			Folders:   folders,
			Caps:      mailbox.Caps{Move: true},
		})
		if err != mailbox.ErrCannotCreateArchive {
			t.Errorf("err = %v, want ErrCannotCreateArchive", err)
		}
	})
}

// TestPlanDelete pins delete-to-Trash and no-op suppression for messages
// already in the destination.
func TestPlanDelete(t *testing.T) {
	t.Parallel()

	plan, err := mailbox.Plan(mailbox.Request{
		Action: mailbox.ActionDelete,
		Selection: convSelection(
			msg(1, "INBOX", mailbox.RoleInbox),
			msg(2, "Sent", mailbox.RoleSent),
			msg(3, "Trash", mailbox.RoleTrash),
		),
		Folders: folderCatalog(),
		Caps:    mailbox.Caps{Move: true},
	})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Ops) != 2 {
		t.Fatalf("ops = %+v, want one per source folder", plan.Ops)
	}
	for _, op := range plan.Ops {
		if op.Dest != "Trash" {
			t.Errorf("dest = %q, want Trash", op.Dest)
		}
	}
	if plan.Ops[0].Folder != "INBOX" || plan.Ops[1].Folder != "Sent" {
		t.Errorf("folders = %q,%q want sorted INBOX,Sent", plan.Ops[0].Folder, plan.Ops[1].Folder)
	}
}

func TestPlanDeleteMissingTrash(t *testing.T) {
	t.Parallel()
	_, err := mailbox.Plan(mailbox.Request{
		Action:    mailbox.ActionDelete,
		Selection: convSelection(msg(1, "INBOX", mailbox.RoleInbox)),
		Folders:   []mailbox.FolderInfo{{Name: "INBOX", Role: mailbox.RoleInbox}},
	})
	if err != mailbox.ErrNoDestination {
		t.Errorf("err = %v, want ErrNoDestination", err)
	}
}

// TestPlanExpungeActions pins delete-forever and the two empties: STORE
// \Deleted then EXPUNGE exactly the supplied UIDs, no inverse, not undoable.
func TestPlanExpungeActions(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name string
		req  mailbox.Request
		uids []uint32
	}{
		{
			name: "delete forever",
			req: mailbox.Request{
				Action:    mailbox.ActionDeleteForever,
				Selection: convSelection(msg(5, "Trash", mailbox.RoleTrash), msg(9, "Trash", mailbox.RoleTrash)),
			},
			uids: []uint32{5, 9},
		},
		{
			name: "empty trash uses whole-folder set",
			req: mailbox.Request{
				Action:      mailbox.ActionEmptyTrash,
				Selection:   convSelection(msg(1, "Trash", mailbox.RoleTrash)),
				WholeFolder: []mailbox.Message{msg(4, "Trash", mailbox.RoleTrash), msg(2, "Trash", mailbox.RoleTrash)},
			},
			uids: []uint32{2, 4},
		},
		{
			name: "empty junk uses whole-folder set",
			req: mailbox.Request{
				Action:      mailbox.ActionEmptyJunk,
				WholeFolder: []mailbox.Message{msg(7, "Junk", mailbox.RoleJunk)},
			},
			uids: []uint32{7},
		},
	}

	for _, tc := range cases {
		tc := tc
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()
			plan, err := mailbox.Plan(tc.req)
			if err != nil {
				t.Fatal(err)
			}
			if plan.Undoable || len(plan.Inverse) != 0 {
				t.Errorf("plan undoable=%v inverse=%+v, want no undo", plan.Undoable, plan.Inverse)
			}
			if len(plan.Ops) != 2 {
				t.Fatalf("ops = %+v, want store then expunge", plan.Ops)
			}
			if plan.Ops[0].Kind != mailbox.OpStoreFlags || plan.Ops[0].FlagOp != mailbox.FlagAdd ||
				!reflect.DeepEqual(plan.Ops[0].Flags, []string{"\\Deleted"}) {
				t.Errorf("store op = %+v", plan.Ops[0])
			}
			if plan.Ops[1].Kind != mailbox.OpExpunge || !reflect.DeepEqual(plan.Ops[1].UIDs, tc.uids) {
				t.Errorf("expunge uids = %v, want %v", plan.Ops[1].UIDs, tc.uids)
			}
		})
	}
}

func TestPlanEmptySetIsNoOp(t *testing.T) {
	t.Parallel()
	plan, err := mailbox.Plan(mailbox.Request{Action: mailbox.ActionEmptyTrash})
	if err != nil {
		t.Fatal(err)
	}
	if len(plan.Ops) != 0 || plan.Undoable {
		t.Errorf("empty plan = %+v, want no ops and not undoable", plan)
	}
}

// TestPlanSpam pins report/not-spam: keyword ops precede moves, gated by the
// source folder's PERMANENTFLAGS, and the inverse restores prior membership.
func TestPlanSpam(t *testing.T) {
	t.Parallel()

	t.Run("report spam sets and clears keywords", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action: mailbox.ActionReportSpam,
			Selection: convSelection(
				msg(1, "INBOX", mailbox.RoleInbox, "$NotJunk"),
				msg(2, "INBOX", mailbox.RoleInbox),
				msg(3, "Sent", mailbox.RoleSent),
			),
			Folders: folderCatalog(),
			Caps:    mailbox.Caps{Move: true},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 3 {
			t.Fatalf("ops = %+v, want add, del, move", plan.Ops)
		}
		if plan.Ops[0].FlagOp != mailbox.FlagAdd || !reflect.DeepEqual(plan.Ops[0].Flags, []string{"$Junk"}) {
			t.Errorf("add op = %+v", plan.Ops[0])
		}
		if plan.Ops[1].FlagOp != mailbox.FlagDel || !reflect.DeepEqual(plan.Ops[1].Flags, []string{"$NotJunk"}) {
			t.Errorf("del op = %+v", plan.Ops[1])
		}
		if plan.Ops[2].Kind != mailbox.OpMove || plan.Ops[2].Dest != "Junk" {
			t.Errorf("move op = %+v", plan.Ops[2])
		}
		// Inverse moves back first, then restores keywords.
		if plan.Inverse[0].Dest != "INBOX" || plan.Inverse[1].Kind != mailbox.OpStoreFlags {
			t.Errorf("inverse = %+v", plan.Inverse)
		}
	})

	t.Run("not spam", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionNotSpam,
			Selection: convSelection(msg(1, "Junk", mailbox.RoleJunk, "$Junk")),
			Folders:   folderCatalog(),
		})
		if err != nil {
			t.Fatal(err)
		}
		if plan.Ops[len(plan.Ops)-1].Dest != "INBOX" {
			t.Errorf("ops = %+v, want move to INBOX", plan.Ops)
		}
	})

	t.Run("keywords disallowed omits flag ops", func(t *testing.T) {
		t.Parallel()
		folders := []mailbox.FolderInfo{
			{Name: "INBOX", Role: mailbox.RoleInbox, KeywordsAllowed: false},
			{Name: "Junk", Role: mailbox.RoleJunk, KeywordsAllowed: true},
		}
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionReportSpam,
			Selection: convSelection(msg(1, "INBOX", mailbox.RoleInbox)),
			Folders:   folders,
		})
		if err != nil {
			t.Fatal(err)
		}
		for _, op := range plan.Ops {
			if op.Kind == mailbox.OpStoreFlags {
				t.Errorf("unexpected keyword op %+v", op)
			}
		}
		if len(plan.Ops) != 1 || plan.Ops[0].Kind != mailbox.OpMove {
			t.Errorf("ops = %+v, want just the move", plan.Ops)
		}
	})
}

// TestPlanStar pins star (newest only) and unstar (all), with inverses.
func TestPlanStar(t *testing.T) {
	t.Parallel()

	conv := []mailbox.Message{
		msg(1, "INBOX", mailbox.RoleInbox),
		msg(2, "INBOX", mailbox.RoleInbox, "\\Flagged"),
		msg(3, "Sent", mailbox.RoleSent),
	}

	t.Run("star newest", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{Action: mailbox.ActionStar, Selection: convSelection(conv...)})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || plan.Ops[0].Folder != "Sent" || !reflect.DeepEqual(plan.Ops[0].UIDs, []uint32{3}) ||
			plan.Ops[0].FlagOp != mailbox.FlagAdd {
			t.Fatalf("ops = %+v", plan.Ops)
		}
		if len(plan.Inverse) != 1 || plan.Inverse[0].FlagOp != mailbox.FlagDel || !reflect.DeepEqual(plan.Inverse[0].UIDs, []uint32{3}) {
			t.Errorf("inverse = %+v", plan.Inverse)
		}
	})

	t.Run("star already starred is no-op", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{Action: mailbox.ActionStar, Selection: convSelection(conv[1])})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 0 || plan.Undoable {
			t.Errorf("plan = %+v, want no-op", plan)
		}
	})

	t.Run("unstar all", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{Action: mailbox.ActionUnstar, Selection: convSelection(conv...)})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || plan.Ops[0].Folder != "INBOX" || !reflect.DeepEqual(plan.Ops[0].UIDs, []uint32{2}) ||
			plan.Ops[0].FlagOp != mailbox.FlagDel {
			t.Fatalf("ops = %+v", plan.Ops)
		}
	})
}

// TestPlanRead pins mark-read on all unseen and mark-unread on the newest.
func TestPlanRead(t *testing.T) {
	t.Parallel()

	conv := []mailbox.Message{
		msg(1, "INBOX", mailbox.RoleInbox),
		msg(2, "INBOX", mailbox.RoleInbox, "\\Seen"),
		msg(3, "INBOX", mailbox.RoleInbox, "\\Seen"),
	}

	t.Run("mark read all unseen", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{Action: mailbox.ActionMarkRead, Selection: convSelection(conv...)})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || !reflect.DeepEqual(plan.Ops[0].UIDs, []uint32{1}) || plan.Ops[0].FlagOp != mailbox.FlagAdd {
			t.Errorf("ops = %+v", plan.Ops)
		}
	})

	t.Run("mark unread newest", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{Action: mailbox.ActionMarkUnread, Selection: convSelection(conv...)})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || !reflect.DeepEqual(plan.Ops[0].UIDs, []uint32{3}) || plan.Ops[0].FlagOp != mailbox.FlagDel {
			t.Errorf("ops = %+v", plan.Ops)
		}
	})
}

// TestPlanMoveScoping pins SPEC §8.4 Move-to scoping across views.
func TestPlanMoveScoping(t *testing.T) {
	t.Parallel()

	conv := []mailbox.Message{
		msg(1, "INBOX", mailbox.RoleInbox),
		msg(2, "Sent", mailbox.RoleSent),
		msg(3, "Projects", ""),
	}

	t.Run("folder view filters to its folder", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionMove,
			Target:    "Projects",
			Selection: convSelection(conv...),
			View:      mailbox.View{Kind: mailbox.ViewInbox, Folder: "INBOX", Role: mailbox.RoleInbox},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || plan.Ops[0].Folder != "INBOX" || len(plan.Ops[0].Messages) != 1 {
			t.Errorf("ops = %+v, want only the INBOX message", plan.Ops)
		}
	})

	t.Run("all mail groups by own folder", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionMove,
			Target:    "Archive",
			Selection: convSelection(conv...),
			View:      mailbox.View{Kind: mailbox.ViewAll},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 3 {
			t.Fatalf("ops = %+v, want one per source folder", plan.Ops)
		}
		want := []string{"INBOX", "Projects", "Sent"}
		for i, op := range plan.Ops {
			if op.Folder != want[i] {
				t.Errorf("op[%d].folder = %q, want %q", i, op.Folder, want[i])
			}
		}
	})

	// Starred and Search are non-folder views: each selected message acts from
	// its own folder (SPEC §8.4 Move-to scoping).
	for _, view := range []mailbox.ViewKind{mailbox.ViewStarred, mailbox.ViewSearch} {
		view := view
		t.Run(string(view)+" groups by own folder", func(t *testing.T) {
			t.Parallel()
			plan, err := mailbox.Plan(mailbox.Request{
				Action:    mailbox.ActionMove,
				Target:    "Archive",
				Selection: convSelection(conv...),
				View:      mailbox.View{Kind: view},
			})
			if err != nil {
				t.Fatal(err)
			}
			want := []string{"INBOX", "Projects", "Sent"}
			if len(plan.Ops) != len(want) {
				t.Fatalf("ops = %+v, want one per source folder", plan.Ops)
			}
			for i, op := range plan.Ops {
				if op.Folder != want[i] {
					t.Errorf("op[%d].folder = %q, want %q", i, op.Folder, want[i])
				}
			}
		})
	}

	t.Run("single narrows", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionMove,
			Target:    "Archive",
			Selection: mailbox.Selection{Messages: conv, Single: true},
			View:      mailbox.View{Kind: mailbox.ViewAll},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 1 || plan.Ops[0].Folder != "INBOX" || len(plan.Ops[0].Messages) != 1 {
			t.Errorf("ops = %+v, want just the first message", plan.Ops)
		}
	})

	t.Run("already in destination suppressed", func(t *testing.T) {
		t.Parallel()
		plan, err := mailbox.Plan(mailbox.Request{
			Action:    mailbox.ActionMove,
			Target:    "INBOX",
			Selection: convSelection(msg(1, "INBOX", mailbox.RoleInbox)),
			View:      mailbox.View{Kind: mailbox.ViewAll},
		})
		if err != nil {
			t.Fatal(err)
		}
		if len(plan.Ops) != 0 {
			t.Errorf("ops = %+v, want no-op", plan.Ops)
		}
	})
}

// TestPlanCapabilityInvariance pins that the logical plan is identical for a
// MOVE server and a UIDPLUS-only one: whether a move is MOVE or
// COPY+STORE+EXPUNGE is decided inside imapc, so capabilities do not shape the
// planner's move ops (SPEC §8.4). They only change the archive destination.
func TestPlanCapabilityInvariance(t *testing.T) {
	t.Parallel()

	for _, action := range []mailbox.ActionKind{mailbox.ActionArchive, mailbox.ActionReportSpam, mailbox.ActionDelete} {
		action := action
		t.Run(string(action), func(t *testing.T) {
			t.Parallel()
			req := func(caps mailbox.Caps) mailbox.Request {
				return mailbox.Request{
					Action:    action,
					Selection: convSelection(inboxConversation()...),
					Folders:   folderCatalog(),
					Caps:      caps,
				}
			}

			withMove, err := mailbox.Plan(req(mailbox.Caps{Move: true}))
			if err != nil {
				t.Fatal(err)
			}
			uidplusOnly, err := mailbox.Plan(req(mailbox.Caps{UIDPlus: true}))
			if err != nil {
				t.Fatal(err)
			}
			if !reflect.DeepEqual(withMove, uidplusOnly) {
				t.Errorf("plan differs by move capability:\n move=%+v\n uidplus=%+v", withMove, uidplusOnly)
			}
		})
	}
}

// TestPlanEmptySelection pins that an empty selection yields an empty plan.
func TestPlanEmptySelection(t *testing.T) {
	t.Parallel()
	for _, kind := range []mailbox.ActionKind{
		mailbox.ActionArchive, mailbox.ActionDelete, mailbox.ActionStar,
		mailbox.ActionUnstar, mailbox.ActionMarkRead, mailbox.ActionMarkUnread,
		mailbox.ActionReportSpam, mailbox.ActionMove,
	} {
		plan, err := mailbox.Plan(mailbox.Request{Action: kind, Target: "Projects", Folders: folderCatalog()})
		if err != nil {
			t.Fatalf("%s: %v", kind, err)
		}
		if len(plan.Ops) != 0 || plan.Undoable {
			t.Errorf("%s: plan = %+v, want empty", kind, plan)
		}
	}
}

// TestPlanDeterministic pins that repeated planning yields identical op order,
// grouped by folder with sorted UIDs.
func TestPlanDeterministic(t *testing.T) {
	t.Parallel()

	conv := []mailbox.Message{
		msg(9, "Sent", mailbox.RoleSent),
		msg(4, "INBOX", mailbox.RoleInbox),
		msg(2, "INBOX", mailbox.RoleInbox),
		msg(7, "Sent", mailbox.RoleSent),
	}
	req := mailbox.Request{Action: mailbox.ActionMarkRead, Selection: convSelection(conv...)}

	first, err := mailbox.Plan(req)
	if err != nil {
		t.Fatal(err)
	}
	for i := 0; i < 5; i++ {
		next, err := mailbox.Plan(req)
		if err != nil {
			t.Fatal(err)
		}
		if !reflect.DeepEqual(first, next) {
			t.Fatalf("run %d differs: %+v vs %+v", i, first, next)
		}
	}
	if first.Ops[0].Folder != "INBOX" || !reflect.DeepEqual(first.Ops[0].UIDs, []uint32{2, 4}) {
		t.Errorf("op[0] = %+v, want INBOX UIDs 2,4", first.Ops[0])
	}
	if first.Ops[1].Folder != "Sent" || !reflect.DeepEqual(first.Ops[1].UIDs, []uint32{7, 9}) {
		t.Errorf("op[1] = %+v, want Sent UIDs 7,9", first.Ops[1])
	}
}

// TestPlanMoveInverseCarriesMessageIDs pins the Message-ID fallback: inverse
// moves carry no invented UID but the forward MessageIDs and CopyOf index.
func TestPlanMoveInverseCarriesMessageIDs(t *testing.T) {
	t.Parallel()
	plan, err := mailbox.Plan(mailbox.Request{
		Action:    mailbox.ActionMove,
		Target:    "Projects",
		Selection: convSelection(msg(1, "INBOX", mailbox.RoleInbox)),
		View:      mailbox.View{Kind: mailbox.ViewAll},
	})
	if err != nil {
		t.Fatal(err)
	}
	inv := plan.Inverse[0]
	if inv.CopyOf != 0 || inv.Folder != "Projects" || inv.Dest != "INBOX" {
		t.Errorf("inverse = %+v", inv)
	}
	if len(inv.Messages) != 1 || inv.Messages[0].UID != 0 || inv.Messages[0].MessageID == "" {
		t.Errorf("inverse messages = %+v, want MessageID fallback", inv.Messages)
	}
	if plan.Ops[0].Messages[0].MessageID != inv.Messages[0].MessageID {
		t.Error("inverse MessageID must match forward op")
	}
}
