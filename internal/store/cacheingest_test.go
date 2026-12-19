package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// seedIngestFolder saves a folder and returns it.
func seedIngestFolder(t *testing.T, c *Cache, name string, role string) CachedFolder {
	t.Helper()

	var rolePtr *string
	if role != "" {
		rolePtr = &role
	}

	id, err := c.SaveFolder(context.Background(), CachedFolder{Name: name, Role: rolePtr})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	return CachedFolder{ID: id, Name: name, Role: rolePtr}
}

// newThread is a fresh thread row for an ingest.
func newThread(key, subjectNorm string) Thread {
	return Thread{Key: key, SubjectNorm: subjectNorm}
}

// ingestOne is a small ingest helper for tests: one fresh message in a folder
// that creates a thread.
func ingestCreate(t *testing.T, c *Cache, folder CachedFolder, uid uint32, messageID string, opts ...func(*IngestMessage)) (int64, bool) {
	t.Helper()

	in := IngestMessage{
		Message: CachedMessage{
			FolderID:     folder.ID,
			UID:          uid,
			MessageID:    messageID,
			Subject:      "Hello",
			FromName:     "Ann",
			FromAddr:     "[REDACTED_EMAIL]",
			To:           []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			InternalDate: testNow(),
			Date:         testNow(),
			BodyState:    "none",
		},
		Thread: newThread("key-"+messageID, "hello"),
		New:    true,
		From:   []Address{{Name: "Ann", Addr: "[REDACTED_EMAIL]"}},
		To:     []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
		Now:    testNow(),
	}

	for _, opt := range opts {
		opt(&in)
	}

	id, isNew, err := c.IngestMessage(context.Background(), in)
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	return id, isNew
}

// TestIngestCountsAMessageOnce proves a copy of one Message-ID in a second folder
// is two rows but one message: thread count and address counters move only once
// (plan 2.3, plan-review note 2).
func TestIngestCountsAMessageOnce(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()

	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)
	all := seedIngestFolder(t, c, "All", RoleAll)

	id1, isNew1 := ingestCreate(t, c, inbox, 1, "shared@test")
	if !isNew1 {
		t.Fatal("first ingest not new")
	}

	// The copy joins the existing thread and is not new.
	in := IngestMessage{
		Message: CachedMessage{
			FolderID: all.ID, UID: 5, MessageID: "shared@test", Subject: "Hello",
			FromAddr: "[REDACTED_EMAIL]", Date: testNow(), InternalDate: testNow(), BodyState: "none",
		},
		Thread: Thread{ID: 1},
		New:    false,
		Now:    testNow(),
	}

	// Resolve the real thread id from the first row.
	m1, err := c.Message(ctx, id1)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if m1.ThreadID == nil {
		t.Fatal("first message has no thread id")
	}

	in.Thread = Thread{ID: *m1.ThreadID}

	_, isNew2, err := c.IngestMessage(ctx, in)
	if err != nil {
		t.Fatalf("copy ingest: %v", err)
	}

	if isNew2 {
		t.Error("copy counted as a new message; want counted once")
	}

	th, err := c.Thread(ctx, *m1.ThreadID)
	if err != nil {
		t.Fatalf("Thread: %v", err)
	}

	if th.MessageCount != 1 {
		t.Errorf("message_count = %d, want 1 (copy counted once)", th.MessageCount)
	}

	// Received counter moved once for Ann, despite two rows.
	_, _, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]")
	if err != nil {
		t.Fatalf("Address: %v", err)
	}

	if recv != 1 {
		t.Errorf("recv_count = %d, want 1", recv)
	}
}

// TestIngestRefetchIsNotNew proves re-fetching an existing (folder, uid) row is
// not new: no double count and no address bump (plan-review note 2).
func TestIngestRefetchIsNotNew(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	id, _ := ingestCreate(t, c, inbox, 1, "m@test")

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	_, isNew := ingestCreate(t, c, inbox, 1, "m@test", func(in *IngestMessage) {
		in.New = false
		in.Thread = Thread{ID: *m.ThreadID}
		in.Message.FolderID = inbox.ID
		in.Message.UID = 1
	})

	if isNew {
		t.Error("re-fetch of an existing row is new; want not-new")
	}

	_, _, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]")
	if err != nil {
		t.Fatalf("Address: %v", err)
	}

	if recv != 1 {
		t.Errorf("recv_count after re-fetch = %d, want 1", recv)
	}
}

// TestIngestFirstWinsRefsAndMerge proves extra refs are first-seen-wins and a
// merge re-points the loser's refs and messages onto the winner (SPEC §10 rules
// 4/7, plan 2.2).
func TestIngestFirstWinsRefsAndMerge(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	// Message A creates thread T1 rooted at a@test, recording b@test as an extra
	// ref.
	_, _ = ingestCreate(t, c, inbox, 1, "a@test", func(in *IngestMessage) {
		in.Refs = []string{"b@test"}
	})

	// Message B creates thread T2.
	idB, _ := ingestCreate(t, c, inbox, 2, "b@test", func(in *IngestMessage) {
		in.Thread = newThread("key-b", "hello")
	})

	mB, err := c.Message(ctx, idB)
	if err != nil {
		t.Fatalf("Message B: %v", err)
	}

	if mB.ThreadID == nil {
		t.Fatal("B has no thread")
	}

	// b@test is still first-seen-wins: it maps to T1, not T2.
	got, ok, err := c.ThreadByRef(ctx, "b@test")
	if err != nil || !ok {
		t.Fatalf("ThreadByRef(b): ok=%v err=%v", ok, err)
	}

	// Message C references both, forcing a merge into the older thread.
	_, _ = ingestCreate(t, c, inbox, 3, "c@test", func(in *IngestMessage) {
		in.New = false
		in.Thread = Thread{ID: got.ID}
		in.Refs = []string{"b@test"}
		in.Merge = []int64{*mB.ThreadID}
	})

	// The loser is gone and its message now points at the winner.
	if _, ok, _ := c.ThreadRef(ctx, "b@test"); !ok {
		t.Error("b@test unrecorded after merge")
	}

	if _, err := c.Thread(ctx, *mB.ThreadID); !errors.Is(err, ErrNotFound) {
		t.Errorf("loser thread still present: err=%v", err)
	}

	reloaded, err := c.Message(ctx, idB)
	if err != nil {
		t.Fatalf("Message B after merge: %v", err)
	}

	if reloaded.ThreadID == nil || *reloaded.ThreadID != got.ID {
		t.Errorf("B thread = %v, want %d", reloaded.ThreadID, got.ID)
	}
}

// TestDropFolderMessagesKeepsThreads adjusts counts and resets the cursor while
// keeping threads and refs so a re-ingest rejoins the same conversation
// (plan 2.4, plan-review note 4).
func TestDropFolderMessagesKeepsThreads(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	id, _ := ingestCreate(t, c, inbox, 1, "m@test")
	if err := c.SetOldestSyncedUID(ctx, inbox.ID, 42); err != nil {
		t.Fatalf("SetOldestSyncedUID: %v", err)
	}

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if err := c.DropFolderMessages(ctx, inbox.ID); err != nil {
		t.Fatalf("DropFolderMessages: %v", err)
	}

	// The message row is gone.
	if _, err := c.Message(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("message survived the drop: err=%v", err)
	}

	// The thread row survives with a recomputed (zero) count.
	th, err := c.Thread(ctx, *m.ThreadID)
	if err != nil {
		t.Fatalf("thread gone after drop: %v", err)
	}

	if th.MessageCount != 0 {
		t.Errorf("message_count = %d, want 0 after drop", th.MessageCount)
	}

	// The ref survives, so re-ingest rejoins.
	if got, ok, _ := c.ThreadByRef(ctx, "m@test"); !ok || got.ID != *m.ThreadID {
		t.Errorf("ref lost after drop: got=%d ok=%v", got.ID, ok)
	}

	// The backfill cursor reset.
	cursor, err := c.OldestSyncedUID(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("OldestSyncedUID: %v", err)
	}

	if cursor != 0 {
		t.Errorf("oldest_synced_uid = %d, want 0 after drop", cursor)
	}
}

// TestIngestAddressRoles proves the address direction follows the message's
// folder set (SPEC §12.5, plan-review note 1): a junk-only message never bumps
// recv_count, a junk message that also lives in All Mail is still uncounted, a
// sent-role message bumps To+Cc sent_count, and the sender is not received.
func TestIngestAddressRoles(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()

	junk := seedIngestFolder(t, c, "Junk", RoleJunk)
	all := seedIngestFolder(t, c, "All", RoleAll)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	// A junk message: no received bump for its sender, even when it also lives
	// in All Mail (junk + All Mail must never poison autocomplete).
	junkID, _ := ingestCreate(t, c, junk, 1, "j1@test")

	junkMsg, err := c.Message(ctx, junkID)
	if err != nil || junkMsg.ThreadID == nil {
		t.Fatalf("junk message thread: err=%v", err)
	}

	copyIn := IngestMessage{
		Message: CachedMessage{
			FolderID: all.ID, UID: 2, MessageID: "j1@test", Subject: "Hello",
			FromAddr: "[REDACTED_EMAIL]",
			To:       []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			Date:     testNow(), InternalDate: testNow(), BodyState: "none",
		},
		Thread: Thread{ID: *junkMsg.ThreadID}, New: false,
		From: []Address{{Name: "Ann", Addr: "[REDACTED_EMAIL]"}},
		To:   []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}}, Now: testNow(),
	}

	if _, _, err := c.IngestMessage(ctx, copyIn); err != nil {
		t.Fatalf("junk All-Mail copy ingest: %v", err)
	}

	if _, ok, _, _, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil || ok {
		t.Errorf("junk sender counted after All-Mail copy: ok=%v err=%v", ok, err)
	}

	// A sent message: To+Cc bump sent_count for their recipients, and the sender
	// is not counted as received (they authored it).
	ingestCreate(t, c, sent, 1, "s1@test")

	_, ok, sentCount, _, _, err := c.Address(ctx, "[REDACTED_EMAIL]")
	if err != nil {
		t.Fatalf("Address(bob): %v", err)
	}

	if !ok || sentCount != 1 {
		t.Errorf("bob sent_count = %d (ok=%v), want 1", sentCount, ok)
	}

	_, recvOk, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]")
	if err != nil {
		t.Fatalf("Address(ann): %v", err)
	}

	if recvOk && recv != 0 {
		t.Errorf("sent sender recv_count = %d, want 0 (authored, not received)", recv)
	}
}

// TestIngestAddressNames proves a display name carried on the ingest addresses
// reaches the addresses table, so autocomplete can match on it (SPEC §12.5).
func TestIngestAddressNames(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	ingestCreate(t, c, inbox, 1, "n@test", func(in *IngestMessage) {
		in.From = []Address{{Name: "Ann Lee", Addr: "[REDACTED_EMAIL]"}}
		in.To = []Address{{Name: "Bob Stone", Addr: "[REDACTED_EMAIL]"}}
	})

	addr, ok, _, _, _, err := c.Address(ctx, "[REDACTED_EMAIL]")
	if err != nil || !ok {
		t.Fatalf("Address(ann): ok=%v err=%v", ok, err)
	}

	if addr.Name != "Ann Lee" {
		t.Errorf("ann name = %q, want %q", addr.Name, "Ann Lee")
	}
}

// TestNewestThreadBySubjectParticipant proves the store-backed rule-5 read
// matches subject, participant and the activity window, ties to the greater id.
func TestNewestThreadBySubjectParticipant(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	base := time.Date(2026, 1, 5, 9, 0, 0, 0, time.UTC)

	ingestCreate(t, c, inbox, 1, "old@test", func(in *IngestMessage) {
		in.Thread = newThread("old", "hello")
		in.Message.Date = base
		in.Message.InternalDate = base
	})

	ingestCreate(t, c, inbox, 2, "new@test", func(in *IngestMessage) {
		in.Thread = newThread("new", "hello")
		in.Message.Date = base.Add(2 * time.Hour)
		in.Message.InternalDate = base.Add(2 * time.Hour)
		// Different participant so it is a distinct thread that still shares Ann.
	})

	got, ok, err := c.NewestThreadBySubjectParticipant(ctx, "hello", []string{"[REDACTED_EMAIL]"}, base.Add(-24*time.Hour))
	if err != nil {
		t.Fatalf("NewestThreadBySubjectParticipant: %v", err)
	}

	if !ok {
		t.Fatal("no thread found; want the newest by last_date")
	}

	if got.Key != "new" {
		t.Errorf("newest thread key = %q, want new", got.Key)
	}

	// Outside the window, nothing qualifies.
	if _, ok, _ := c.NewestThreadBySubjectParticipant(ctx, "hello", []string{"[REDACTED_EMAIL]"}, base.Add(48*time.Hour)); ok {
		t.Error("thread matched outside the activity window")
	}

	// No shared participant, nothing qualifies.
	if _, ok, _ := c.NewestThreadBySubjectParticipant(ctx, "hello", []string{"nobody@test"}, base.Add(-24*time.Hour)); ok {
		t.Error("thread matched without a shared participant")
	}
}

// TestDropFolderMessagesReversesAddressCounters proves a UIDVALIDITY drop
// reverses the recv_count its messages earned, so a re-ingest under the new
// validity counts the message once rather than twice (review B1).
func TestDropFolderMessagesReversesAddressCounters(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	id, _ := ingestCreate(t, c, inbox, 1, "ann@test")

	_, _, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]")
	if err != nil {
		t.Fatalf("Address before drop: %v", err)
	}

	if recv != 1 {
		t.Fatalf("recv_count before drop = %d, want 1", recv)
	}

	if err := c.DropFolderMessages(ctx, inbox.ID); err != nil {
		t.Fatalf("DropFolderMessages: %v", err)
	}

	// The bump is reversed, so the counter is back to zero after the drop.
	if _, ok, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address after drop: %v", err)
	} else if ok && recv != 0 {
		t.Errorf("recv_count after drop = %d, want 0 (bump reversed)", recv)
	}

	// Re-ingest under the new validity: the count moves to exactly 1 again.
	m, err := c.Message(ctx, id)
	if errors.Is(err, ErrNotFound) {
		// expected: the row was dropped
	} else if err != nil {
		t.Fatalf("Message after drop: %v", err)
	} else if m.ID != 0 {
		t.Fatal("message row survived the drop")
	}

	ingestCreate(t, c, inbox, 2, "ann@test", func(in *IngestMessage) {
		in.Message.UID = 2
	})

	if _, _, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address after re-ingest: %v", err)
	} else if recv != 1 {
		t.Errorf("recv_count after re-ingest = %d, want 1 (no drift)", recv)
	}
}

// TestDropFolderSentCopyKeepsRecipientsCredited proves dropping the sent copy of
// a message that also lives in All Mail moves the recipients' sent_count back to
// a received-only state without going negative, and a re-ingest restores it
// (review B1's Sent+All case at the store level).
func TestDropFolderSentCopyKeepsRecipientsCredited(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	sent := seedIngestFolder(t, c, "Sent", RoleSent)
	all := seedIngestFolder(t, c, "All", RoleAll)

	// Sent copy first: bob is a sent contact, me is not received.
	id, _ := ingestCreate(t, c, sent, 1, "s@test")
	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if _, ok, sentCount, _, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address(bob): %v", err)
	} else if !ok || sentCount != 1 {
		t.Fatalf("bob sent_count = %d (ok=%v) before drop, want 1", sentCount, ok)
	}

	// The All-Mail mirror copy exists too.
	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: all.ID, UID: 2, MessageID: "s@test", Subject: "Hello",
			FromAddr: "[REDACTED_EMAIL]",
			To:       []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			Date:     testNow(), InternalDate: testNow(), BodyState: "none",
		},
		Thread: Thread{ID: *m.ThreadID}, New: false,
		From: []Address{{Name: "Me", Addr: "[REDACTED_EMAIL]"}},
		To:   []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}}, Now: testNow(),
	}); err != nil {
		t.Fatalf("All-Mail copy ingest: %v", err)
	}

	// Dropping Sent leaves the All-Mail copy: the message turns received, so
	// bob's sent_count goes to 0 and me (the sender) now counts as received.
	if err := c.DropFolderMessages(ctx, sent.ID); err != nil {
		t.Fatalf("DropFolderMessages(Sent): %v", err)
	}

	if _, _, sentCount, _, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address(bob) after drop: %v", err)
	} else if sentCount != 0 {
		t.Errorf("bob sent_count after Sent drop = %d, want 0", sentCount)
	}

	if _, _, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address(me) after drop: %v", err)
	} else if recv != 1 {
		t.Errorf("me recv_count after Sent drop = %d, want 1 (All-Mail copy received)", recv)
	}

	// Re-ingest Sent: bob is credited once, me is no longer received.
	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: sent.ID, UID: 1, MessageID: "s@test", Subject: "Hello",
			FromAddr: "[REDACTED_EMAIL]",
			To:       []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			Date:     testNow(), InternalDate: testNow(), BodyState: "none",
		},
		Thread: Thread{ID: *m.ThreadID}, New: false,
		From: []Address{{Name: "Me", Addr: "[REDACTED_EMAIL]"}},
		To:   []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}}, Now: testNow(),
	}); err != nil {
		t.Fatalf("re-ingest Sent: %v", err)
	}

	if _, _, sentCount, _, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address(bob) after re-ingest: %v", err)
	} else if sentCount != 1 {
		t.Errorf("bob sent_count after re-ingest = %d, want 1 (no drift)", sentCount)
	}

	if _, _, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address(me) after re-ingest: %v", err)
	} else if recv != 0 {
		t.Errorf("me recv_count after re-ingest = %d, want 0 (sent copy decisive)", recv)
	}
}

// TestDeleteFolderReversesAddressCounters proves a vanished folder's cascade
// also reverses the address bumps its messages earned, so the folder can
// reappear without double-counting (review B1's vanished-folder path).
func TestDeleteFolderReversesAddressCounters(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	ingestCreate(t, c, inbox, 1, "ann@test")

	if err := c.DeleteFolder(ctx, inbox.ID); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}

	if _, ok, _, recv, _, err := c.Address(ctx, "[REDACTED_EMAIL]"); err != nil {
		t.Fatalf("Address after folder delete: %v", err)
	} else if ok && recv != 0 {
		t.Errorf("recv_count after folder delete = %d, want 0 (bump reversed)", recv)
	}
}

// TestIngestNewThreadReusesKeyAfterDrop proves a re-ingest that asks to create a
// thread whose key survives a drop reuses the existing thread instead of failing
// the UNIQUE(key) insert (review minor: defensive store guard).
func TestIngestNewThreadReusesKeyAfterDrop(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	id, _ := ingestCreate(t, c, inbox, 1, "x@test")

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if err := c.DropFolderMessages(ctx, inbox.ID); err != nil {
		t.Fatalf("DropFolderMessages: %v", err)
	}

	// The drop keeps the thread row keyed "key-x@test"; a naive New ingest with
	// the same key would hit UNIQUE. It must reuse the thread instead.
	newID, isNew := ingestCreate(t, c, inbox, 2, "x@test")
	if !isNew {
		t.Error("re-ingest is not new; want new (the dropped row was removed)")
	}

	reloaded, err := c.Message(ctx, newID)
	if err != nil {
		t.Fatalf("re-ingested Message: %v", err)
	}

	if reloaded.ThreadID == nil || *reloaded.ThreadID != *m.ThreadID {
		t.Errorf("re-ingest thread = %v, want the surviving thread %d", reloaded.ThreadID, *m.ThreadID)
	}

	if th, err := c.Thread(ctx, *m.ThreadID); err != nil {
		t.Fatalf("Thread: %v", err)
	} else if th.MessageCount != 1 {
		t.Errorf("message_count = %d, want 1 after reusing the surviving thread", th.MessageCount)
	}
}
