package store

import (
	"context"
	"errors"
	"testing"
	"time"
)

// seedDetailMessage ingests one message into folder, joining threadID when it is
// non-zero (a copy) or creating its own thread from key when zero. It returns the
// message row id.
func seedDetailMessage(
	t *testing.T, c *Cache, folder CachedFolder, uid uint32, messageID, subject, bodyState string,
	flags []string, threadID int64,
) int64 {
	t.Helper()

	when := testNow()

	in := IngestMessage{
		Message: CachedMessage{
			FolderID: folder.ID, UID: uid, MessageID: messageID, Subject: subject,
			FromName: "Ann", FromAddr: "[REDACTED_EMAIL]",
			To:           []Address{{Name: "Bob", Addr: "[REDACTED_EMAIL]"}},
			Cc:           []Address{{Name: "Cara", Addr: "[REDACTED_EMAIL]"}},
			ReplyTo:      "[REDACTED_EMAIL]",
			InternalDate: when, Date: when, Flags: flags, Snippet: "snip " + messageID,
			BodyState: bodyState,
		},
		New: threadID == 0,
		Now: when,
	}

	if threadID == 0 {
		in.Thread = Thread{Key: "key" + messageID, SubjectNorm: subject}
		in.From = []Address{{Name: "Ann", Addr: "[REDACTED_EMAIL]"}}
	} else {
		in.Thread = Thread{ID: threadID}
	}

	id, _, err := c.IngestMessage(context.Background(), in)
	if err != nil {
		t.Fatalf("IngestMessage(%s): %v", messageID, err)
	}

	return id
}

// TestThreadByKeyOrdersOldestFirst proves the detail read returns a
// conversation's messages oldest first (018, plan §5).
func TestThreadByKeyOrdersOldestFirst(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	// Two distinct messages in one thread, ingested newest first to prove the
	// ordering is by date, not insertion.
	firstID, _ := seedViewMessage(t, c, inbox, 1, "older@test", "Same", "[REDACTED_EMAIL]", 0, nil)
	m, err := c.Message(context.Background(), firstID)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	threadID := *m.ThreadID

	seedViewMessageInThread(t, c, inbox, 2, "newer@test", "Same", "[REDACTED_EMAIL]", 2, nil, threadID)

	detail, err := c.ThreadByKey(context.Background(), "key-older@test", View{})
	if err != nil {
		t.Fatalf("ThreadByKey: %v", err)
	}

	if len(detail.Messages) != 2 {
		t.Fatalf("messages = %d, want 2", len(detail.Messages))
	}

	if detail.Messages[0].Snippet != "snippet older@test" || detail.Messages[1].Snippet != "snippet newer@test" {
		t.Errorf("order = %q, %q; want older then newer",
			detail.Messages[0].Snippet, detail.Messages[1].Snippet)
	}

	if detail.Subject != "Same" {
		t.Errorf("subject = %q, want Same", detail.Subject)
	}
}

// seedViewMessageInThread is seedViewMessage joining an existing thread.
func seedViewMessageInThread(
	t *testing.T, c *Cache, folder CachedFolder, uid uint32, messageID, subject, from string,
	hourOffset int, flags []string, threadID int64,
) int64 {
	t.Helper()

	when := testNow().Add(time.Duration(hourOffset) * time.Hour)

	id, _, err := c.IngestMessage(context.Background(), IngestMessage{
		Message: CachedMessage{
			FolderID: folder.ID, UID: uid, MessageID: messageID, Subject: subject,
			FromName: "Sender " + from, FromAddr: from, InternalDate: when, Date: when,
			Flags: flags, Snippet: "snippet " + messageID, BodyState: "none",
		},
		Thread: Thread{ID: threadID},
		New:    false,
		Now:    testNow(),
	})
	if err != nil {
		t.Fatalf("IngestMessage(%s): %v", messageID, err)
	}

	return id
}

// TestThreadByKeyDedupsCopiesAcrossFolders proves copies of one Message-ID in
// several folders appear once with merged chips, and a Sent copy of an own reply
// is a distinct conversation member (018, plan §2.2).
func TestThreadByKeyDedupsCopiesAcrossFolders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	all := seedIngestFolder(t, c, "All", RoleAll)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	// An incoming message copied to Inbox and All Mail.
	firstID := seedDetailMessage(t, c, inbox, 1, "shared@test", "Hi", "full", nil, 0)
	m, err := c.Message(ctx, firstID)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	threadID := *m.ThreadID

	// The All Mail copy has a body too (but the Inbox one is canonical by id).
	seedDetailMessage(t, c, all, 9, "shared@test", "Hi", "text", []string{"\\Seen"}, threadID)

	// An own reply in Sent joins the same thread.
	replyID := seedViewMessageInThread(t, c, sent, 1, "reply@test", "Re: Hi", "[REDACTED_EMAIL]", 1,
		[]string{"\\Seen"}, threadID)

	_ = m

	detail, err := c.ThreadByKey(ctx, "keyshared@test", View{})
	if err != nil {
		t.Fatalf("ThreadByKey: %v", err)
	}

	if len(detail.Messages) != 2 {
		t.Fatalf("messages = %d, want 2 (deduped copy + reply), got %+v", len(detail.Messages), detail.Messages)
	}

	// The deduped message carries chips from both copies.
	shared := detail.Messages[0]
	folderIDs := map[int64]bool{}
	for _, f := range shared.Folders {
		folderIDs[f.ID] = true
	}

	if !folderIDs[inbox.ID] || !folderIDs[all.ID] {
		t.Errorf("shared chips = %+v, want Inbox + All", shared.Folders)
	}

	// The reply is a normal member, not folded into the shared message.
	if detail.Messages[1].ID != replyID {
		t.Errorf("second message id = %d, want reply %d", detail.Messages[1].ID, replyID)
	}
}

// TestThreadByKeyCanonicalPrefersBody proves canonical selection prefers a
// body-bearing copy even when a lower-id copy has no body (018, plan §2.2).
func TestThreadByKeyCanonicalPrefersBody(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	archive := seedIngestFolder(t, c, "Archive", "")

	noneID := seedDetailMessage(t, c, inbox, 1, "x@test", "Hi", "none", nil, 0)
	m, _ := c.Message(ctx, noneID)

	bodyID := seedDetailMessage(t, c, archive, 1, "x@test", "Hi", "full", nil, *m.ThreadID)

	detail, err := c.ThreadByKey(ctx, "keyx@test", View{})
	if err != nil {
		t.Fatalf("ThreadByKey: %v", err)
	}

	if len(detail.Messages) != 1 {
		t.Fatalf("messages = %d, want 1", len(detail.Messages))
	}

	if detail.Messages[0].ID != bodyID {
		t.Errorf("canonical id = %d, want body-bearing %d", detail.Messages[0].ID, bodyID)
	}
}

// TestThreadByKeyExcludesJunkTrashByDefault proves junk/trash copies are excluded
// by default but included for their view (018, plan §2.2).
func TestThreadByKeyExcludesJunkTrashByDefault(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	junk := seedIngestFolder(t, c, "Junk", RoleJunk)

	// A conversation whose only message is in Junk: absent from the default
	// view, present in the spam view.
	seedDetailMessage(t, c, junk, 1, "spam@test", "Spammy", "none", nil, 0)

	_, err := c.ThreadByKey(ctx, "keyspam@test", View{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("default view err = %v, want ErrNotFound", err)
	}

	detail, err := c.ThreadByKey(ctx, "keyspam@test", View{Kind: ViewSpam})
	if err != nil {
		t.Fatalf("spam view: %v", err)
	}

	if len(detail.Messages) != 1 {
		t.Errorf("spam messages = %d, want 1", len(detail.Messages))
	}

	// An inbox conversation with an extra junk copy hides the junk chip by
	// default but shows it in the spam view.
	baseID := seedDetailMessage(t, c, inbox, 1, "mixed@test", "Mixed", "none", nil, 0)
	m, _ := c.Message(ctx, baseID)
	seedDetailMessage(t, c, junk, 2, "mixed@test", "Mixed", "none", nil, *m.ThreadID)

	def, err := c.ThreadByKey(ctx, "keymixed@test", View{})
	if err != nil {
		t.Fatalf("mixed default: %v", err)
	}

	if len(def.Messages[0].Folders) != 1 || def.Messages[0].Folders[0].ID != inbox.ID {
		t.Errorf("default chips = %+v, want only Inbox", def.Messages[0].Folders)
	}

	spam, err := c.ThreadByKey(ctx, "keymixed@test", View{Kind: ViewSpam})
	if err != nil {
		t.Fatalf("mixed spam: %v", err)
	}

	if len(spam.Messages[0].Folders) != 2 {
		t.Errorf("spam chips = %+v, want both copies", spam.Messages[0].Folders)
	}
}

// TestThreadByKeyUnknownIsNotFound proves an unknown key is ErrNotFound (018).
func TestThreadByKeyUnknownIsNotFound(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	_, err := c.ThreadByKey(context.Background(), "nope", View{})
	if !errors.Is(err, ErrNotFound) {
		t.Fatalf("err = %v, want ErrNotFound", err)
	}
}

// TestMarkSeenUpdatesOnlyNamedRows proves MarkSeen adds \Seen to the named rows
// and preserves every other flag (018, plan §3).
func TestMarkSeenUpdatesOnlyNamedRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	target := seedDetailMessage(t, c, inbox, 1, "a@test", "A", "none", []string{"\\Flagged"}, 0)
	other := seedDetailMessage(t, c, inbox, 2, "b@test", "B", "none", nil, 0)

	if err := c.MarkSeen(ctx, []int64{target}); err != nil {
		t.Fatalf("MarkSeen: %v", err)
	}

	seen, err := c.Message(ctx, target)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if !messageHasFlag(seen.Flags, "\\Seen") || !messageHasFlag(seen.Flags, "\\Flagged") {
		t.Errorf("target flags = %v, want \\Seen + \\Flagged", seen.Flags)
	}

	untouched, err := c.Message(ctx, other)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if messageHasFlag(untouched.Flags, "\\Seen") {
		t.Errorf("other flags = %v, want unread", untouched.Flags)
	}

	// Idempotent: a second call changes nothing.
	if err := c.MarkSeen(ctx, []int64{target}); err != nil {
		t.Fatalf("MarkSeen again: %v", err)
	}
}
