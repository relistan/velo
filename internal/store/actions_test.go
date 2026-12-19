package store

import (
	"context"
	"testing"
)

// seedActionRow saves a folder and one message, returning the folder id and
// message row id.
func seedActionRow(t *testing.T, c *Cache, folderName, role string, uid uint32, flags, keywords []string) (int64, int64) {
	t.Helper()

	var rolePtr *string
	if role != "" {
		rolePtr = &role
	}

	folderID, err := c.SaveFolder(context.Background(), CachedFolder{Name: folderName, Delim: "/", Role: rolePtr})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	id, err := c.SaveMessage(context.Background(), CachedMessage{
		FolderID: folderID, UID: uid, Subject: "subject", Flags: flags, Keywords: keywords,
		InternalDate: testNow(), Date: testNow(),
	})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	return folderID, id
}

// TestPendingRoundTrip proves the pending marker sets and clears.
func TestPendingRoundTrip(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	_, id := seedActionRow(t, c, "INBOX", RoleInbox, 1, []string{"\\Seen"}, nil)

	ctx := context.Background()

	if err := c.SetPending(ctx, []int64{id}, PendingMove); err != nil {
		t.Fatalf("SetPending: %v", err)
	}

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if m.Pending != PendingMove {
		t.Errorf("pending = %q, want %q", m.Pending, PendingMove)
	}

	if err := c.ClearPending(ctx, []int64{id}); err != nil {
		t.Fatalf("ClearPending: %v", err)
	}

	m, err = c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if m.Pending != "" {
		t.Errorf("pending = %q, want empty after clear", m.Pending)
	}
}

// TestRelocateMessagesRepoints proves a relocate changes folder_id and uid so
// the old location stops being returned.
func TestRelocateMessagesRepoints(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	srcID, msgID := seedActionRow(t, c, "INBOX", RoleInbox, 7, nil, nil)

	destID, err := c.SaveFolder(context.Background(), CachedFolder{Name: "Archive", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if err := c.RelocateMessages(context.Background(), []ActionMove{{ID: msgID, FolderID: destID, UID: 99}}); err != nil {
		t.Fatalf("RelocateMessages: %v", err)
	}

	srcMsgs, err := c.Messages(context.Background(), srcID)
	if err != nil {
		t.Fatalf("Messages src: %v", err)
	}

	if len(srcMsgs) != 0 {
		t.Errorf("source folder still has %d rows, want 0", len(srcMsgs))
	}

	destMsgs, err := c.Messages(context.Background(), destID)
	if err != nil {
		t.Fatalf("Messages dest: %v", err)
	}

	if len(destMsgs) != 1 || destMsgs[0].UID != 99 {
		t.Errorf("destination rows = %+v, want one with uid 99", destMsgs)
	}
}

// TestUpdateFlagsPreservesOthers proves flag add/del keeps unrelated flags and
// routes keywords to the keyword column.
func TestUpdateFlagsPreservesOthers(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	_, id := seedActionRow(t, c, "INBOX", RoleInbox, 1, []string{"\\Seen", "\\Answered"}, nil)

	ctx := context.Background()

	if err := c.UpdateFlags(ctx, []int64{id}, true, []string{"\\Flagged"}); err != nil {
		t.Fatalf("UpdateFlags add: %v", err)
	}

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	for _, want := range []string{"\\Seen", "\\Answered", "\\Flagged"} {
		if !flagListHas(m.Flags, want) {
			t.Errorf("flags = %v, want %s preserved/added", m.Flags, want)
		}
	}

	if err := c.UpdateFlags(ctx, []int64{id}, true, []string{"$Junk"}); err != nil {
		t.Fatalf("UpdateFlags keyword: %v", err)
	}

	m, err = c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if !flagListHas(m.Keywords, "$Junk") {
		t.Errorf("keywords = %v, want $Junk in the keyword column", m.Keywords)
	}

	if err := c.UpdateFlags(ctx, []int64{id}, false, []string{"\\Flagged"}); err != nil {
		t.Fatalf("UpdateFlags del: %v", err)
	}

	m, err = c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if flagListHas(m.Flags, "\\Flagged") {
		t.Errorf("flags = %v, want \\Flagged removed", m.Flags)
	}
}

// TestThreadMessagesMergesFlags proves the action read merges system flags and
// keywords into one slice.
func TestThreadMessagesMergesFlags(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	when := testNow()

	in := IngestMessage{
		Message: CachedMessage{
			FolderID: 0, UID: 1, Subject: "s", Flags: []string{"\\Seen"}, Keywords: []string{"$Junk"},
			InternalDate: when, Date: when,
		},
		Thread: Thread{Key: "k", SubjectNorm: "s"},
		New:    true,
		Now:    when,
	}

	folderID, err := c.SaveFolder(context.Background(), CachedFolder{Name: "INBOX", Delim: "/", Role: strPtr(RoleInbox)})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	in.Message.FolderID = folderID

	if _, _, err := c.IngestMessage(context.Background(), in); err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	rows, err := c.ThreadMessages(context.Background(), "k", View{Kind: ViewInbox})
	if err != nil {
		t.Fatalf("ThreadMessages: %v", err)
	}

	if len(rows) != 1 {
		t.Fatalf("rows = %d, want 1", len(rows))
	}

	for _, want := range []string{"\\Seen", "$Junk"} {
		if !flagListHas(rows[0].Flags, want) {
			t.Errorf("merged flags = %v, want %s", rows[0].Flags, want)
		}
	}
}

// strPtr returns a pointer to s.
func strPtr(s string) *string { return &s }

// TestPendingHidesFromDetailAndByID proves the pending marker also hides a row
// from the conversation detail read and the id-based action resolution, not only
// the list (021, plan §2/§5).
func TestPendingHidesFromDetailAndByID(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	when := testNow()
	folderID, err := c.SaveFolder(context.Background(), CachedFolder{Name: "INBOX", Delim: "/", Role: strPtr(RoleInbox)})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	id, _, err := c.IngestMessage(context.Background(), IngestMessage{
		Message: CachedMessage{
			FolderID: folderID, UID: 1, Subject: "s", BodyState: "full",
			InternalDate: when, Date: when,
		},
		Thread: Thread{Key: "kpend", SubjectNorm: "s"},
		New:    true,
		Now:    when,
	})
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	ctx := context.Background()

	if err := c.SetPending(ctx, []int64{id}, PendingExpunge); err != nil {
		t.Fatalf("SetPending: %v", err)
	}

	if _, err := c.ThreadByKey(ctx, "kpend", View{}); err == nil {
		t.Error("ThreadByKey returned a pending row, want ErrNotFound")
	}

	rows, err := c.MessagesByID(ctx, []int64{id})
	if err != nil {
		t.Fatalf("MessagesByID: %v", err)
	}

	if len(rows) != 0 {
		t.Errorf("MessagesByID returned %d pending rows, want 0", len(rows))
	}

	if err := c.ClearPending(ctx, []int64{id}); err != nil {
		t.Fatalf("ClearPending: %v", err)
	}

	if _, err := c.ThreadByKey(ctx, "kpend", View{}); err != nil {
		t.Errorf("ThreadByKey after clear: %v", err)
	}

	rows, err = c.MessagesByID(ctx, []int64{id})
	if err != nil {
		t.Fatalf("MessagesByID after clear: %v", err)
	}

	if len(rows) != 1 {
		t.Errorf("MessagesByID after clear returned %d rows, want 1", len(rows))
	}
}
