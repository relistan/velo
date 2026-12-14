package store

import (
	"context"
	"errors"
	"testing"
)

// senderAddr is the From address ingestCreate stamps, so this test can assert its
// received counter.
func senderAddr() string { return "[REDACTED_EMAIL]" }

// TestApplyMessageFlagsUpdatesColumnsAndModSeq proves step-3 flag resync writes
// the split flag/keyword columns and the MODSEQ, and that an empty update list is
// a no-op (022, plan §5).
func TestApplyMessageFlagsUpdatesColumnsAndModSeq(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)

	id, _ := ingestCreate(t, c, inbox, 7, "flag@test")

	// An empty list does nothing (and opens no transaction).
	if err := c.ApplyMessageFlags(ctx, nil); err != nil {
		t.Fatalf("ApplyMessageFlags(nil) = %v, want a no-op", err)
	}

	if err := c.ApplyMessageFlags(ctx, []MessageFlags{
		{ID: id, Flags: []string{`\Seen`, "$Junk"}, ModSeq: 9},
	}); err != nil {
		t.Fatalf("ApplyMessageFlags: %v", err)
	}

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if len(m.Flags) != 1 || m.Flags[0] != `\Seen` {
		t.Errorf("flags = %v, want [\\Seen]", m.Flags)
	}

	if len(m.Keywords) != 1 || m.Keywords[0] != "$Junk" {
		t.Errorf("keywords = %v, want [$Junk]", m.Keywords)
	}

	if m.ModSeq != 9 {
		t.Errorf("modseq = %d, want 9", m.ModSeq)
	}

	// A missing row is skipped without failing the whole batch.
	if err := c.ApplyMessageFlags(ctx, []MessageFlags{
		{ID: 999999, Flags: []string{`\Flagged`}, ModSeq: 1},
	}); err != nil {
		t.Errorf("ApplyMessageFlags(unknown row) = %v, want it skipped", err)
	}
}

// TestDropMessagesReconcilesThreadAndAddresses proves an explicit-row expunge
// drop reconciles the thread count and the address counters exactly as a folder
// drop does (P1), and that dropping one folder's copy of a message another folder
// still holds leaves the counters earned by the survivor in place (022, plan §5).
func TestDropMessagesReconcilesThreadAndAddresses(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ctx := context.Background()
	inbox := seedIngestFolder(t, c, "Inbox", RoleInbox)
	all := seedIngestFolder(t, c, "All", RoleAll)

	id, _ := ingestCreate(t, c, inbox, 1, "drop@test")

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	threadID := *m.ThreadID

	if _, _, _, recv, _, err := c.Address(ctx, senderAddr()); err != nil {
		t.Fatalf("Address(ann) before drop: %v", err)
	} else if recv != 1 {
		t.Fatalf("ann recv_count before drop = %d, want 1", recv)
	}

	// An All-Mail mirror keeps the message's evidence for the first drop's
	// assertion below: adding it means the sender stays a received contact.
	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: all.ID, UID: 2, MessageID: "drop@test", Subject: "Hello",
			FromName: "Ann", FromAddr: senderAddr(),
			To:   []Address{{Name: "Bob", Addr: senderAddr()}},
			Date: testNow(), InternalDate: testNow(), BodyState: "none",
		},
		Thread: Thread{ID: threadID}, New: false,
		From: []Address{{Name: "Ann", Addr: senderAddr()}},
		To:   []Address{{Name: "Bob", Addr: senderAddr()}}, Now: testNow(),
	}); err != nil {
		t.Fatalf("All-Mail copy ingest: %v", err)
	}

	// Drop the Inbox copy only: the message is gone from that folder, and (the
	// All-Mail mirror surviving) the counters and thread count are unchanged.
	if err := c.DropMessages(ctx, []int64{id}); err != nil {
		t.Fatalf("DropMessages: %v", err)
	}

	if _, err := c.Message(ctx, id); !errors.Is(err, ErrNotFound) {
		t.Errorf("dropped row survived: err=%v", err)
	}

	if th, err := c.Thread(ctx, threadID); err != nil {
		t.Fatalf("Thread: %v", err)
	} else if th.MessageCount != 1 {
		t.Errorf("message_count = %d after dropping one of two copies, want 1", th.MessageCount)
	}

	if _, _, _, recv, _, err := c.Address(ctx, senderAddr()); err != nil {
		t.Fatalf("Address(ann) after drop: %v", err)
	} else if recv != 1 {
		t.Errorf("ann recv_count after dropping the Inbox copy = %d, want 1 (All-Mail copy keeps it)", recv)
	}

	// Drop the last copy: the counters reverse and the thread recomputes to zero.
	var allID int64

	if rows, err := c.Messages(ctx, all.ID); err != nil {
		t.Fatalf("Messages(All): %v", err)
	} else if len(rows) != 1 {
		t.Fatalf("All folder has %d rows, want 1", len(rows))
	} else {
		allID = rows[0].ID
	}

	if err := c.DropMessages(ctx, []int64{allID}); err != nil {
		t.Fatalf("DropMessages(All): %v", err)
	}

	if th, err := c.Thread(ctx, threadID); err != nil {
		t.Fatalf("Thread after last drop: %v", err)
	} else if th.MessageCount != 0 {
		t.Errorf("message_count = %d after the last copy dropped, want 0", th.MessageCount)
	}

	if _, ok, _, recv, _, err := c.Address(ctx, senderAddr()); err != nil {
		t.Fatalf("Address(ann) after last drop: %v", err)
	} else if ok && recv != 0 {
		t.Errorf("ann recv_count after last drop = %d, want 0 (bump reversed)", recv)
	}
}
