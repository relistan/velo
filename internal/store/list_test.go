package store

import (
	"context"
	"strings"
	"testing"
	"time"
)

// seedViewMessage ingests one message into folder at uid with the given id,
// subject, date offset (in hours) and flags, creating a fresh thread. It returns
// the message row id and the thread id.
func seedViewMessage(
	t *testing.T, c *Cache, folder CachedFolder, uid uint32, messageID, subject, from string,
	hourOffset int, flags []string,
) (int64, int64) {
	t.Helper()

	when := testNow().Add(time.Duration(hourOffset) * 3600 * 1e9)

	id, _, err := c.IngestMessage(context.Background(), IngestMessage{
		Message: CachedMessage{
			FolderID:     folder.ID,
			UID:          uid,
			MessageID:    messageID,
			Subject:      subject,
			FromName:     "Sender " + from,
			FromAddr:     from,
			InternalDate: when,
			Date:         when,
			Flags:        flags,
			Snippet:      "snippet " + messageID,
			BodyState:    "none",
		},
		Thread: Thread{Key: "key-" + messageID, SubjectNorm: subject},
		New:    true,
		From:   []Address{{Name: "Sender " + from, Addr: from}},
		Now:    testNow(),
	})
	if err != nil {
		t.Fatalf("IngestMessage(%s): %v", messageID, err)
	}

	m, err := c.Message(context.Background(), id)
	if err != nil {
		t.Fatalf("Message(%d): %v", id, err)
	}

	if m.ThreadID == nil {
		t.Fatalf("message %s has no thread id", messageID)
	}

	return id, *m.ThreadID
}

// TestListThreadsViewsSelectTheRightConversations proves each view's matching
// predicate selects the right conversations and that spam/trash are excluded
// from aggregates (013, SPEC §8.3).
func TestListThreadsViewsSelectTheRightConversations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)
	junk := seedIngestFolder(t, c, "Junk", RoleJunk)
	trash := seedIngestFolder(t, c, "Trash", RoleTrash)
	archive := seedIngestFolder(t, c, "Archive", RoleArchive)

	// Inbox conversation, newest.
	_, inboxThread := seedViewMessage(t, c, inbox, 1, "inbox@test", "Inbox thread", "[REDACTED_EMAIL]", 3, nil)

	// Sent conversation.
	_, sentThread := seedViewMessage(t, c, sent, 1, "sent@test", "Sent thread", "[REDACTED_EMAIL]", 2, []string{"\\Seen"})

	// Junk conversation.
	_, junkThread := seedViewMessage(t, c, junk, 1, "junk@test", "Junk thread", "[REDACTED_EMAIL]", 1, nil)

	// Trash conversation.
	_, trashThread := seedViewMessage(t, c, trash, 1, "trash@test", "Trash thread", "[REDACTED_EMAIL]", 1, nil)

	// Archive conversation, starred.
	_, archiveThread := seedViewMessage(t, c, archive, 1, "arch@test", "Archived", "[REDACTED_EMAIL]", 0, []string{"\\Flagged"})

	// Inbox view: only the inbox conversation.
	inboxPage, err := c.ListThreads(ctx, View{Kind: ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(inbox): %v", err)
	}

	if inboxPage.Total != 1 || len(inboxPage.Items) != 1 {
		t.Fatalf("inbox total/items = %d/%d, want 1/1", inboxPage.Total, len(inboxPage.Items))
	}

	if inboxPage.Items[0].Subject != "Inbox thread" {
		t.Errorf("inbox row = %q, want newest-message subject", inboxPage.Items[0].Subject)
	}

	// Sent view.
	sentPage, err := c.ListThreads(ctx, View{Kind: ViewSent}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(sent): %v", err)
	}

	if sentPage.Total != 1 || sentPage.Items[0].MessageCount != 1 {
		t.Errorf("sent page = %+v", sentPage)
	}

	// Starred view: only the archived \Flagged conversation, excluding junk/trash.
	starredPage, err := c.ListThreads(ctx, View{Kind: ViewStarred}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(starred): %v", err)
	}

	if starredPage.Total != 1 || len(starredPage.Items) != 1 {
		t.Fatalf("starred total/items = %d/%d, want 1/1", starredPage.Total, len(starredPage.Items))
	}

	if starredPage.Items[0].Subject != "Archived" {
		t.Errorf("starred row = %q, want Archived", starredPage.Items[0].Subject)
	}

	// Spam view: the junk conversation, and its aggregates include its own copy.
	spamPage, err := c.ListThreads(ctx, View{Kind: ViewSpam}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(spam): %v", err)
	}

	if spamPage.Total != 1 || spamPage.Items[0].Key == "" {
		t.Errorf("spam page = %+v", spamPage)
	}

	// Trash view.
	trashPage, err := c.ListThreads(ctx, View{Kind: ViewTrash}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(trash): %v", err)
	}

	if trashPage.Total != 1 {
		t.Errorf("trash total = %d, want 1", trashPage.Total)
	}

	// All view (no dedicated all folder): every folder except junk and trash.
	allPage, err := c.ListThreads(ctx, View{Kind: ViewAll}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(all): %v", err)
	}

	if allPage.Total != 3 {
		t.Errorf("all total = %d, want 3 (inbox, sent, archive; junk/trash excluded)", allPage.Total)
	}

	// Folder view: the archive folder alone.
	archivePage, err := c.ListThreads(ctx, View{Kind: ViewFolder, FolderID: archive.ID}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(folder): %v", err)
	}

	if archivePage.Total != 1 || archivePage.Items[0].Key == "" {
		t.Errorf("folder page = %+v", archivePage)
	}

	// Ordering is newest-first by display date: the inbox conversation (hour 4
	// reply) is newest in the all view.
	if allPage.Items[0].Date.Before(allPage.Items[len(allPage.Items)-1].Date) {
		t.Error("all view is not newest-first")
	}

	// Ids referenced above are the threads; keep the compiler honest about that.
	_ = []int64{inboxThread, sentThread, junkThread, trashThread, archiveThread}
}

// TestListThreadsDisplaySetExcludesSpamTrash proves a conversation matched in the
// inbox view does not count its spam/trash copies in the row aggregate (013).
func TestListThreadsDisplaySetExcludesSpamTrash(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	spam := seedIngestFolder(t, c, "Spam", RoleJunk)

	// Same thread (join), one message in Inbox and one copy in Spam.
	firstID, threadID := seedViewMessage(t, c, inbox, 1, "dup@test", "Dup", "[REDACTED_EMAIL]", 1, nil)

	when := testNow().Add(2 * 3600 * 1e9)

	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: spam.ID, UID: 1, MessageID: "dup@test", Subject: "Dup",
			FromAddr: "[REDACTED_EMAIL]", InternalDate: when, Date: when, BodyState: "none",
		},
		Thread: Thread{ID: threadID},
		New:    false,
		Now:    testNow(),
	}); err != nil {
		t.Fatalf("ingest spam copy: %v", err)
	}

	_ = firstID

	page, err := c.ListThreads(ctx, View{Kind: ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(inbox): %v", err)
	}

	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("page = %+v, want one conversation", page)
	}

	if page.Items[0].MessageCount != 1 {
		t.Errorf("message count = %d, want 1 (spam copy excluded)", page.Items[0].MessageCount)
	}

	if len(page.Items[0].Folders) != 1 || page.Items[0].Folders[0].Name != "INBOX" {
		t.Errorf("folder chips = %+v, want only INBOX", page.Items[0].Folders)
	}
}

// TestListMessagesConversationOff proves the conversation-off path returns
// individual matching rows (013, SPEC §8.3).
func TestListMessagesConversationOff(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	seedViewMessage(t, c, inbox, 1, "m1@test", "One", "[REDACTED_EMAIL]", 2, nil)
	seedViewMessage(t, c, inbox, 2, "m2@test", "Two", "[REDACTED_EMAIL]", 1, []string{"\\Seen"})
	seedViewMessage(t, c, sent, 1, "m3@test", "Three", "[REDACTED_EMAIL]", 0, nil)

	page, err := c.ListMessages(ctx, View{Kind: ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListMessages(inbox): %v", err)
	}

	if page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("total/items = %d/%d, want 2/2", page.Total, len(page.Items))
	}

	// Newest first.
	if page.Items[0].Subject != "One" {
		t.Errorf("first row = %q, want One", page.Items[0].Subject)
	}

	if page.Items[1].Unread {
		t.Errorf("second row unread = true, want false (\\Seen)")
	}
}

// TestListThreadsPagination proves total counts all matches while a page returns
// only its slice (013).
func TestListThreadsPagination(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	for i := 1; i <= 3; i++ {
		seedViewMessage(t, c, inbox, uint32(i), "p"+string(rune('a'+i))+"@test", "T", "[REDACTED_EMAIL]", i, nil)
	}

	first, err := c.ListThreads(ctx, View{Kind: ViewInbox}, 1, 25)
	if err != nil {
		t.Fatalf("ListThreads(page1): %v", err)
	}

	if first.Total != 3 || len(first.Items) != 3 {
		t.Errorf("page1 total/items = %d/%d, want 3/3", first.Total, len(first.Items))
	}

	// The second page of 25 is empty, but total still reports all matches.
	second, err := c.ListThreads(ctx, View{Kind: ViewInbox}, 2, 25)
	if err != nil {
		t.Fatalf("ListThreads(page2): %v", err)
	}

	if second.Total != 3 || len(second.Items) != 0 {
		t.Errorf("page2 total/items = %d/%d, want 3/0", second.Total, len(second.Items))
	}
}

// TestListThreadsFolderViewMissing proves an unknown folder id is ErrNotFound.
func TestListThreadsFolderViewMissing(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	_, err := c.ListThreads(ctx, View{Kind: ViewFolder, FolderID: 9999}, 1, 50)
	if err == nil {
		t.Fatal("ListThreads(unknown folder) = nil, want an error")
	}
}

// TestClampPage proves the pagination defaults (013, plan §2.8).
func TestClampPage(t *testing.T) {
	t.Parallel()

	cases := []struct {
		page, size, wantPage, wantSize int
	}{
		{0, 0, 1, 50},
		{-3, 25, 1, 25},
		{2, 100, 2, 100},
		{1, 7, 1, 50},
		{1, 50, 1, 50},
	}

	for _, tc := range cases {
		p, s := clampPage(tc.page, tc.size)
		if p != tc.wantPage || s != tc.wantSize {
			t.Errorf("clampPage(%d,%d) = %d,%d, want %d,%d", tc.page, tc.size, p, s, tc.wantPage, tc.wantSize)
		}
	}
}

// TestListThreadsOrdersOnDisplayDate proves a conversation's row order follows
// its displayed newest date, not the matching folder's date: a reply that lives
// in Sent raises its Inbox conversation to the top even though the inbox copy is
// older (013, review B1; SPEC §8.3 "replying brings it to the top").
func TestListThreadsOrdersOnDisplayDate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	// Conversation A: inbox copy at hour 1, sent reply at hour 5.
	_, aThread := seedViewMessage(t, c, inbox, 1, "a@test", "A", "[REDACTED_EMAIL]", 1, nil)

	when := testNow().Add(5 * 3600 * 1e9)

	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: sent.ID, UID: 1, MessageID: "a-reply@test", Subject: "Re: A",
			FromAddr: "[REDACTED_EMAIL]", InternalDate: when, Date: when, BodyState: "none",
		},
		Thread: Thread{ID: aThread},
		New:    false,
		Now:    testNow(),
	}); err != nil {
		t.Fatalf("ingest sent reply: %v", err)
	}

	// Conversation B: inbox copy at hour 3 (between A's inbox and A's reply).
	_, bThread := seedViewMessage(t, c, inbox, 2, "b@test", "B", "[REDACTED_EMAIL]", 3, nil)

	page, err := c.ListThreads(ctx, View{Kind: ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(inbox): %v", err)
	}

	if page.Total != 2 || len(page.Items) != 2 {
		t.Fatalf("total/items = %d/%d, want 2/2", page.Total, len(page.Items))
	}

	// A displays hour 5 (its sent reply) and must sort ahead of B at hour 3.
	if page.Items[0].Key != "key-a@test" {
		t.Errorf("first row = %q, want key-a@test (display date h5); order = %v",
			page.Items[0].Key, keysOf(page.Items))
	}

	if page.Items[1].Key != "key-b@test" {
		t.Errorf("second row = %q, want key-b@test", page.Items[1].Key)
	}

	_ = bThread
}

// TestListThreadsPaginationOnDisplayDate proves pagination follows the displayed
// order: a conversation raised to the top by a cross-folder reply lands on the
// first page (and is absent from the next), not pushed to the back by its
// inbox-only date (013, review B1).
//
// It asserts at the paging seam (threadPage) rather than through ListThreads
// because ListThreads clamps size to {25,50,100}: a real two-page boundary
// through it needs >=26 conversations, which made this test the tier's slowest
// under contention. threadPage owns exactly the ordering + LIMIT/OFFSET logic
// B1 is about, so this still bites (a matching-only order moves the raised
// conversation across the boundary); clampPage/countThreads/aggregateThread are
// covered by TestClampPage, TestListThreadsPagination and the display-set tests.
func TestListThreadsPaginationOnDisplayDate(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	// Conversation A: inbox copy at hour 1, sent reply at hour 5, so it displays
	// at hour 5. Conversations B (hour 3) and C (hour 2) sit between A's own two
	// dates, so a matching-only (inbox date) order would put B and C ahead of A.
	_, aThread := seedViewMessage(t, c, inbox, 1, "a@test", "A", "[REDACTED_EMAIL]", 1, nil)

	when := testNow().Add(5 * 3600 * 1e9)

	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: sent.ID, UID: 1, MessageID: "a-reply@test", Subject: "Re: A",
			FromAddr: "[REDACTED_EMAIL]", InternalDate: when, Date: when, BodyState: "none",
		},
		Thread: Thread{ID: aThread},
		New:    false,
		Now:    testNow(),
	}); err != nil {
		t.Fatalf("ingest sent reply: %v", err)
	}

	seedViewMessage(t, c, inbox, 2, "b@test", "B", "[REDACTED_EMAIL]", 3, nil)

	_, cThread := seedViewMessage(t, c, inbox, 3, "c@test", "C", "[REDACTED_EMAIL]", 2, nil)

	// Real predicates from production, at size 2 for a genuine page boundary.
	match, display, err := c.viewPredicates(ctx, View{Kind: ViewInbox})
	if err != nil {
		t.Fatalf("viewPredicates: %v", err)
	}

	first, err := c.threadPage(ctx, match, display, 1, 2)
	if err != nil {
		t.Fatalf("threadPage(page1): %v", err)
	}

	if len(first) != 2 {
		t.Fatalf("page1 len = %d, want 2", len(first))
	}

	// The raised conversation heads page 1: its display date (hour 5) outranks B
	// (hour 3), even though its inbox copy (hour 1) is older than both B and C.
	if first[0].key != "key-a@test" {
		t.Errorf("page1 first row = %q, want key-a@test (the raised conversation)",
			first[0].key)
	}

	second, err := c.threadPage(ctx, match, display, 2, 2)
	if err != nil {
		t.Fatalf("threadPage(page2): %v", err)
	}

	// The boundary follows the display order: page 2 holds the remaining oldest
	// conversation and not the raised one.
	if len(second) != 1 {
		t.Fatalf("page2 len = %d, want 1", len(second))
	}

	if second[0].id != cThread {
		t.Errorf("page2 row id = %d, want %d (key-c@test)", second[0].id, cThread)
	}

	for _, ref := range second {
		if ref.key == "key-a@test" {
			t.Errorf("page2 still holds the raised conversation; pagination ignored the display date")
		}
	}
}

// TestThreadPagePlanIsIndexDriven guards the §15.10 list-page cost (036): the
// page statement must reach the display messages through an index. A plain
// "SCAN m" over messages re-reads the whole 100k-message mailbox for a 50-row
// page, which is how the budget was missed before the query and indexes
// changed; this asserts the plan shape directly so a future edit that drops an
// index or reintroduces a full scan fails fast in the unit tier.
func TestThreadPagePlanIsIndexDriven(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	seedViewMessage(t, c, inbox, 1, "a@test", "A", "[REDACTED_EMAIL]", 1, nil)

	match, display, err := c.viewPredicates(ctx, View{Kind: ViewInbox})
	if err != nil {
		t.Fatalf("viewPredicates: %v", err)
	}

	query := "EXPLAIN QUERY PLAN " + threadPageSQL(match, display)
	args := append(append([]any{}, match.args...), display.args...)
	args = append(args, 50, 0)

	rows, err := c.db.QueryContext(ctx, query, args...)
	if err != nil {
		t.Fatalf("EXPLAIN QUERY PLAN: %v", err)
	}

	defer func() { _ = rows.Close() }()

	var steps []string

	for rows.Next() {
		var (
			id, parent, notUsed int
			detail              string
		)

		if err := rows.Scan(&id, &parent, &notUsed, &detail); err != nil {
			t.Fatalf("scan plan row: %v", err)
		}

		steps = append(steps, detail)
	}

	if err := rows.Err(); err != nil {
		t.Fatalf("plan rows: %v", err)
	}

	if len(steps) == 0 {
		t.Fatal("empty query plan")
	}

	for _, step := range steps {
		// Exact "SCAN m", not "SCAN mt": mt is the membership subquery, which is
		// meant to materialize. "SCAN m" is a full messages-table scan.
		if step == "SCAN m" || strings.HasPrefix(step, "SCAN m USING") {
			t.Fatalf("page query scans the whole messages table (%q); plan=%v", step, steps)
		}
	}

	// The display-message access must be the covering (thread_id, pending, …)
	// index, and the membership set must use the folder/pending/thread index,
	// so both halves stay index lookups at 100k messages.
	if !planHasPrefix(steps, "SEARCH m USING COVERING INDEX messages_thread_pending_cover") {
		t.Errorf("display messages are not read through the covering index; plan=%v", steps)
	}

	if !planHasPrefix(steps, "SEARCH m USING COVERING INDEX messages_folder_pending_thread") {
		t.Errorf("membership set is not read through messages_folder_pending_thread; plan=%v", steps)
	}
}

// planHasPrefix reports whether any step starts with prefix.
func planHasPrefix(steps []string, prefix string) bool {
	for _, s := range steps {
		if strings.HasPrefix(s, prefix) {
			return true
		}
	}

	return false
}

// keysOf returns the row keys, for a failure message.
func keysOf(rows []ThreadRow) []string {
	out := make([]string, 0, len(rows))
	for _, r := range rows {
		out = append(out, r.Key)
	}

	return out
}

// TestListExposesBodyStatesForPrefetch proves the conversation view's
// ThreadRow.Messages and the conversation-off MessageRow both carry each
// display-set message's body state, newest-first, so the API can schedule
// first-page prefetches for every view (velo-39k).
func TestListExposesBodyStatesForPrefetch(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	ingest := func(uid uint32, messageID string, hour int, bodyState string, threadID int64) int64 {
		when := testNow().Add(time.Duration(hour) * time.Hour)
		in := IngestMessage{
			Message: CachedMessage{
				FolderID: inbox.ID, UID: uid, MessageID: messageID, Subject: "Conversation",
				FromAddr: "[REDACTED_EMAIL]", InternalDate: when, Date: when, BodyState: bodyState,
			},
			Now: testNow(),
		}

		if threadID == 0 {
			in.Thread = Thread{Key: "key-" + messageID, SubjectNorm: "conversation"}
			in.New = true
		} else {
			in.Thread = Thread{ID: threadID}
		}

		id, _, err := c.IngestMessage(ctx, in)
		if err != nil {
			t.Fatalf("IngestMessage(%s): %v", messageID, err)
		}

		return id
	}

	rootID := ingest(1, "root@test", 0, BodyStateNone, 0)

	root, err := c.Message(ctx, rootID)
	if err != nil {
		t.Fatalf("Message(root): %v", err)
	}

	if root.ThreadID == nil {
		t.Fatal("root has no thread id")
	}

	fullID := ingest(2, "full@test", 2, BodyStateFull, *root.ThreadID)
	textID := ingest(3, "text@test", 4, BodyStateText, *root.ThreadID)

	threads, err := c.ListThreads(ctx, View{Kind: ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}

	if len(threads.Items) != 1 {
		t.Fatalf("threads = %d, want 1", len(threads.Items))
	}

	want := []MessageRef{
		{ID: textID, BodyState: BodyStateText},
		{ID: fullID, BodyState: BodyStateFull},
		{ID: rootID, BodyState: BodyStateNone},
	}

	got := threads.Items[0].Messages
	if len(got) != len(want) {
		t.Fatalf("ThreadRow.Messages = %+v, want %+v", got, want)
	}

	for i := range want {
		if got[i] != want[i] {
			t.Errorf("ThreadRow.Messages[%d] = %+v, want %+v (all: %+v)", i, got[i], want[i], got)
		}
	}

	msgs, err := c.ListMessages(ctx, View{Kind: ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}

	wantRows := []struct {
		id    int64
		state string
	}{
		{textID, BodyStateText},
		{fullID, BodyStateFull},
		{rootID, BodyStateNone},
	}

	if len(msgs.Items) != len(wantRows) {
		t.Fatalf("ListMessages items = %d, want %d", len(msgs.Items), len(wantRows))
	}

	for i, w := range wantRows {
		if msgs.Items[i].ID != w.id || msgs.Items[i].BodyState != w.state {
			t.Errorf("MessageRow[%d] = (id %d, %q), want (id %d, %q)",
				i, msgs.Items[i].ID, msgs.Items[i].BodyState, w.id, w.state)
		}
	}
}
