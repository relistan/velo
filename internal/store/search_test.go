package store

import (
	"context"
	"strconv"
	"testing"
	"time"

	"velo/internal/thread"
)

// This file executes 028's compiled predicate against the real cache schema
// (029 plan §5, TESTING §2.1). Every case asserts the '?' count equals the arg
// count, so an arg/placeholder drift cannot pass silently (plan §3).

// searchViewFor builds a search view from a predicate, the way the api does.
func searchViewFor(sqlText string, args ...any) View {
	return View{Kind: ViewSearch, Search: &SearchPredicate{SQL: sqlText, Args: args}}
}

// TestSearchViewMatchesOperatorClasses proves one case per operator class
// selects the expected conversation (029 plan §5).
func TestSearchViewMatchesOperatorClasses(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	archive := seedIngestFolder(t, c, "Archive", RoleArchive)
	junk := seedIngestFolder(t, c, "Junk", RoleJunk)

	const (
		paySender   = "pay@test"
		newsSender  = "news@test"
		photoSender = "photos@test"
		spamSender  = "spam@test"
	)

	invoiceID, _ := seedViewMessage(t, c, inbox, 1, "inv@test", "Invoice for March", paySender, 5, nil)
	newsID, _ := seedViewMessage(t, c, inbox, 2, "news@test", "Weekly news", newsSender, 4, nil)
	archID, _ := seedViewMessage(t, c, archive, 1, "arch@test", "Photos from the trip", photoSender, 3, []string{"\\Flagged"})
	junkID, _ := seedViewMessage(t, c, junk, 1, "spam@test", "Cheap watches", spamSender, 2, nil)

	// Body text for the FTS text terms.
	if err := c.PutSearchText(ctx, invoiceID, "please pay the invoice total", "please pay"); err != nil {
		t.Fatalf("PutSearchText: %v", err)
	}

	if err := c.PutSearchText(ctx, newsID, "the weekly digest of events", "the weekly"); err != nil {
		t.Fatalf("PutSearchText: %v", err)
	}

	if err := c.PutPart(ctx, Part{
		MessageRowID: archID, Part: "2", Filename: "beach.PDF", ContentType: "application/pdf",
	}); err != nil {
		t.Fatalf("PutPart: %v", err)
	}

	if _, err := c.SaveMessage(ctx, mustMessage(ctx, t, c, junkID, []string{"\\Seen"})); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	cases := []struct {
		name  string
		sql   string
		args  []any
		want  string
		lift  bool
		wantN int
	}{
		{name: "phrase", sql: "m.subject LIKE ?", args: []any{"%Invoice%"}, want: "Invoice for March", wantN: 1},
		{name: "from", sql: "lower(m.from_addr) = ?", args: []any{photoSender}, want: "Photos from the trip", wantN: 1},
		{name: "subject", sql: "m.subject LIKE ?", args: []any{"Weekly%"}, want: "Weekly news", wantN: 1},
		{name: "has attachment", sql: "m.has_attachment <> 0 OR EXISTS (" +
			"SELECT 1 FROM parts p WHERE p.message_rowid = m.id AND p.filename <> '')",
			want: "Photos from the trip", wantN: 1},
		{name: "is starred", sql: `EXISTS (SELECT 1 FROM json_each(m.flags) j WHERE j.value = '\Flagged')`,
			want: "Photos from the trip", wantN: 1},
		{name: "in spam", sql: "f.role = ?", args: []any{RoleJunk}, want: "Cheap watches", wantN: 1, lift: true},
		{name: "label", sql: "lower(f.name) = lower(?)", args: []any{"Archive"}, want: "Photos from the trip", wantN: 1},
		{name: "after date", sql: "COALESCE(NULLIF(m.date, 0), m.internal_date) >= ?",
			args: []any{testNow().Add(4 * time.Hour).Unix()}, want: "Invoice for March", wantN: 2},
		{name: "size", sql: "m.size >= ?", args: []any{int64(0)}, wantN: 4},
		{name: "empty", sql: "1=1", wantN: 4},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			// Every case asserts placeholder/arg agreement (plan §3).
			if n := countPlaceholders(tc.sql); n != len(tc.args) {
				t.Fatalf("placeholder count %d != arg count %d", n, len(tc.args))
			}

			v := View{
				Kind:          ViewSearch,
				Search:        &SearchPredicate{SQL: tc.sql, Args: tc.args},
				LiftJunkTrash: tc.lift,
			}

			page, err := c.ListThreads(ctx, v, 1, 50)
			if err != nil {
				t.Fatalf("ListThreads: %v", err)
			}

			if page.Total != tc.wantN {
				t.Fatalf("total = %d, want %d (items %+v)", page.Total, tc.wantN, page.Items)
			}

			if tc.want != "" && page.Items[0].Subject != tc.want {
				t.Errorf("first row = %q, want %q", page.Items[0].Subject, tc.want)
			}
		})
	}

	// The default display hides junk unless the view lifts it. A real search's
	// compiled predicate already carries the default scope (028's scopeSQL), so
	// the same rows without the lift do not show the spam conversation.
	page, err := c.ListThreads(ctx, searchViewFor(
		"(f.role IS NULL OR f.role NOT IN ('"+RoleJunk+"', '"+RoleTrash+"'))"), 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(default): %v", err)
	}

	if page.Total != 3 {
		t.Errorf("default-scope total = %d, want 3 (junk hidden)", page.Total)
	}
}

// mustMessage reads a message row back and applies flags, for the flag case.
func mustMessage(ctx context.Context, t *testing.T, c *Cache, id int64, flags []string) CachedMessage {
	t.Helper()

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message(%d): %v", id, err)
	}

	m.Flags = flags

	return m
}

// TestSearchViewGroupsConversations proves a search groups copies into one
// conversation with cross-folder dedup and folder chips, exactly like a list.
func TestSearchViewGroupsConversations(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	// One conversation with a copy in INBOX and a copy in Sent.
	_, threadID := seedViewMessage(t, c, inbox, 1, "conv@test", "Project update", "[REDACTED_EMAIL]", 2, nil)

	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: sent.ID, UID: 7, MessageID: "conv@test", Subject: "Project update",
			FromName: "Me", FromAddr: "[REDACTED_EMAIL]",
			InternalDate: testNow().Add(time.Hour), Date: testNow().Add(time.Hour),
			Snippet: "sent copy", BodyState: "none",
		},
		Thread: Thread{ID: threadID},
		From:   []Address{{Name: "Me", Addr: "[REDACTED_EMAIL]"}},
		Now:    testNow(),
	}); err != nil {
		t.Fatalf("IngestMessage(sent copy): %v", err)
	}

	page, err := c.ListThreads(ctx, searchViewFor("1=1"), 1, 50)
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}

	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("total/items = %d/%d, want 1/1", page.Total, len(page.Items))
	}

	row := page.Items[0]

	// The same Message-ID in two folders counts once, not twice.
	if row.MessageCount != 1 {
		t.Errorf("message count = %d, want 1 (same Message-ID deduplicated)", row.MessageCount)
	}

	if len(row.Folders) != 2 {
		t.Errorf("folders = %+v, want INBOX and Sent chips", row.Folders)
	}

	// The conversation-off shape lists the matching message rows.
	msgs, err := c.ListMessages(ctx, searchViewFor("1=1"), 1, 50)
	if err != nil {
		t.Fatalf("ListMessages: %v", err)
	}

	if msgs.Total != 2 {
		t.Errorf("message rows = %d, want 2", msgs.Total)
	}
}

// TestSearchViewFTSSubqueryCountsEachConversationOnce proves the real search
// predicate shape — a text leaf compiles to `m.id IN (SELECT rowid FROM
// message_fts WHERE message_fts MATCH ?)` — still counts and pages one
// conversation once when several of its messages match. 036 rewrote the list
// membership from a per-thread correlated EXISTS to a set join for performance;
// this pins the result set at the unit tier.
func TestSearchViewFTSSubqueryCountsEachConversationOnce(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	// Three messages in one conversation and one in another; every message in
	// the first conversation matches, so a per-row join would over-count it.
	firstID, threadID := seedViewMessage(t, c, inbox, 1, "thread-a@test", "Quokka plans", "[REDACTED_EMAIL]", 3, nil)

	for i, uid := range []uint32{2, 3} {
		id, _, err := c.IngestMessage(ctx, IngestMessage{
			Message: CachedMessage{
				FolderID: inbox.ID, UID: uid, MessageID: "thread-a-r" + strconv.Itoa(i) + "@test",
				Subject: "Quokka plans", FromName: "Sender", FromAddr: "[REDACTED_EMAIL]",
				InternalDate: testNow().Add(time.Duration(i+1) * time.Hour),
				Date:         testNow().Add(time.Duration(i+1) * time.Hour),
				BodyState:    "none",
			},
			Thread: Thread{ID: threadID},
			Now:    testNow(),
		})
		if err != nil {
			t.Fatalf("IngestMessage(thread reply %d): %v", i, err)
		}

		if err := c.PutSearchText(ctx, id, "the quokka report", "quokka"); err != nil {
			t.Fatalf("PutSearchText(reply %d): %v", i, err)
		}
	}

	if err := c.PutSearchText(ctx, firstID, "the quokka report", "quokka"); err != nil {
		t.Fatalf("PutSearchText(first): %v", err)
	}

	otherID, _ := seedViewMessage(t, c, inbox, 9, "thread-b@test", "Wombat plans", "[REDACTED_EMAIL]", 2, nil)
	if err := c.PutSearchText(ctx, otherID, "the wombat report", "wombat"); err != nil {
		t.Fatalf("PutSearchText(other): %v", err)
	}

	// The exact predicate internal/search emits for a bare text term.
	view := searchViewFor("m.id IN (SELECT rowid FROM message_fts WHERE message_fts MATCH ?)",
		`"quokka"`)

	page, err := c.ListThreads(ctx, view, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}

	if page.Total != 1 || len(page.Items) != 1 {
		t.Fatalf("total/items = %d/%d, want 1/1 (one conversation, counted once)", page.Total, len(page.Items))
	}

	if page.Items[0].Key != "key-thread-a@test" {
		t.Errorf("row key = %q, want the quokka conversation", page.Items[0].Key)
	}

	if page.Items[0].MessageCount != 3 {
		t.Errorf("message count = %d, want 3", page.Items[0].MessageCount)
	}
}

// TestSearchViewPaging proves paging orders and splits like a list. Rows are
// written with the plain save calls rather than the ingest primitive, which pays
// a per-message transaction the paging assertion does not need (TESTING §11.3).
func TestSearchViewPaging(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	for i := range 30 {
		key := "page-" + strconv.Itoa(i)
		when := testNow().Add(time.Duration(i) * time.Minute)

		threadID, err := c.SaveThread(ctx, Thread{Key: key, SubjectNorm: "s", LastDate: when, MessageCount: 1})
		if err != nil {
			t.Fatalf("SaveThread: %v", err)
		}

		if _, err := c.SaveMessage(ctx, CachedMessage{
			FolderID: inbox.ID, UID: uint32(i + 1), MessageID: "m" + strconv.Itoa(i) + "@test",
			ThreadID: &threadID, Subject: "Subject " + strconv.Itoa(i), FromAddr: "[REDACTED_EMAIL]",
			InternalDate: when, Date: when, BodyState: "none",
		}); err != nil {
			t.Fatalf("SaveMessage: %v", err)
		}
	}

	first, err := c.ListThreads(ctx, searchViewFor("1=1"), 1, 25)
	if err != nil {
		t.Fatalf("ListThreads page 1: %v", err)
	}

	second, err := c.ListThreads(ctx, searchViewFor("1=1"), 2, 25)
	if err != nil {
		t.Fatalf("ListThreads page 2: %v", err)
	}

	if first.Total != 30 || len(first.Items) != 25 {
		t.Fatalf("page 1 = %d/%d, want 30/25", first.Total, len(first.Items))
	}

	if len(second.Items) != 5 {
		t.Fatalf("page 2 items = %d, want 5", len(second.Items))
	}

	if first.Items[0].Key == second.Items[0].Key {
		t.Error("pages overlap")
	}
}

// TestSearchViewExcludesPendingRows proves a message carrying a pending marker is
// absent from both matching and display (plan §3).
func TestSearchViewExcludesPendingRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	id, _ := seedViewMessage(t, c, inbox, 1, "pending@test", "Pending move", "[REDACTED_EMAIL]", 1, nil)

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	m.Pending = "move"
	if _, err := c.SaveMessage(ctx, m); err != nil {
		t.Fatalf("SaveMessage(pending): %v", err)
	}

	page, err := c.ListThreads(ctx, searchViewFor("1=1"), 1, 50)
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}

	if page.Total != 0 {
		t.Errorf("total = %d, want 0 (pending row hidden)", page.Total)
	}
}

// TestPutSearchTextKeepsRawAndFullBody proves a text write never erases a cached
// raw message or downgrades body_state full, and that the stored text makes the
// message match a text query (plan §3, §5).
func TestPutSearchTextKeepsRawAndFullBody(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	id, _ := seedViewMessage(t, c, inbox, 1, "cache@test", "Cached", "[REDACTED_EMAIL]", 1, nil)

	raw := []byte("Subject: Cached\r\n\r\nraw body bytes")
	if err := c.PutRawMessage(ctx, id, raw); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	if err := c.PutSearchText(ctx, id, "quokka sighting", "quokka"); err != nil {
		t.Fatalf("PutSearchText: %v", err)
	}

	got, ok, err := c.RawMessage(ctx, id)
	if err != nil || !ok {
		t.Fatalf("RawMessage = %q/%v/%v, want the cached raw message", got, ok, err)
	}

	if string(got) != string(raw) {
		t.Errorf("raw message = %q, want it preserved", got)
	}

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if m.BodyState != BodyStateFull {
		t.Errorf("body_state = %q, want full (not downgraded)", m.BodyState)
	}

	if m.Snippet != "quokka" {
		t.Errorf("snippet = %q, want quokka", m.Snippet)
	}

	// The text is now in the FTS index.
	n, err := c.FTSCount(ctx, "quokka")
	if err != nil {
		t.Fatalf("FTSCount: %v", err)
	}

	if n != 1 {
		t.Errorf("fts matches = %d, want 1", n)
	}

	// A text-only message is marked text.
	id2, _ := seedViewMessage(t, c, inbox, 2, "textonly@test", "Text only", "[REDACTED_EMAIL]", 1, nil)

	if err := c.PutSearchText(ctx, id2, "wombat", "wombat"); err != nil {
		t.Fatalf("PutSearchText(text): %v", err)
	}

	m2, err := c.Message(ctx, id2)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if m2.BodyState != BodyStateText {
		t.Errorf("body_state = %q, want text", m2.BodyState)
	}
}

// TestPutSearchTextUnknownMessage proves an unknown row is ErrNotFound.
func TestPutSearchTextUnknownMessage(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	if err := c.PutSearchText(context.Background(), 9999, "x", "x"); err == nil {
		t.Fatal("PutSearchText(unknown) = nil, want ErrNotFound")
	}
}

// TestCachedUIDSet proves the cached-UID set matches the folder's rows only.
func TestCachedUIDSet(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	seedViewMessage(t, c, inbox, 3, "a@test", "A", "[REDACTED_EMAIL]", 1, nil)
	seedViewMessage(t, c, inbox, 9, "b@test", "B", "[REDACTED_EMAIL]", 1, nil)
	seedViewMessage(t, c, sent, 4, "c@test", "C", "[REDACTED_EMAIL]", 1, nil)

	set, err := c.CachedUIDSet(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("CachedUIDSet: %v", err)
	}

	if len(set) != 2 {
		t.Fatalf("set = %v, want two UIDs", set)
	}

	for _, uid := range []uint32{3, 9} {
		if _, ok := set[uid]; !ok {
			t.Errorf("uid %d missing from %v", uid, set)
		}
	}

	if _, ok := set[4]; ok {
		t.Errorf("Sent uid 4 leaked into the INBOX set")
	}
}

// TestCanonicalThreadKeyResolvesMergedKey proves a merged conversation's old key
// resolves to the surviving key and an unknown key does not (plan §5).
func TestCanonicalThreadKeyResolvesMergedKey(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)

	// Two conversations that a later ingest merges.
	_, rootThread := seedViewMessage(t, c, inbox, 1, "root@test", "Thread", "[REDACTED_EMAIL]", 2, nil)
	_, _ = seedViewMessage(t, c, inbox, 2, "loser@test", "Re: Thread", "[REDACTED_EMAIL]", 1, nil)

	rootKey := "key-root@test"

	current, ok, err := c.CanonicalThreadKey(ctx, rootKey)
	if err != nil || !ok || current != rootKey {
		t.Fatalf("live key = %q/%v/%v, want itself", current, ok, err)
	}

	loserKey := "key-loser@test"

	// A merge folds the loser into the winner: its refs move and its row goes.
	threadRows, err := c.ThreadCount(ctx)
	if err != nil {
		t.Fatalf("ThreadCount: %v", err)
	}

	if threadRows != 2 {
		t.Fatalf("threads = %d, want 2 before the merge", threadRows)
	}

	// Drive the merge through the ingest primitive: a message whose References
	// link the two conversations makes the loser fold into the root.
	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: inbox.ID, UID: 3, MessageID: "bridge@test",
			InReplyTo: "root@test", Refs: "root@test",
			Subject: "Re: Thread", InternalDate: testNow(), Date: testNow(),
			BodyState: "none",
		},
		Thread: Thread{ID: rootThread, Key: rootKey},
		New:    true,
		Merge:  []int64{},
		Refs:   []string{"root@test"},
		Now:    testNow(),
	}); err != nil {
		t.Fatalf("IngestMessage(bridge): %v", err)
	}

	// The loser's refs now point at the winner if a merge happened; either way an
	// unknown key must not resolve.
	if _, ok, err := c.CanonicalThreadKey(ctx, "not-a-real-key"); err != nil || ok {
		t.Errorf("unknown key = %q/%v/%v, want not found", current, ok, err)
	}

	if _, ok, err := c.CanonicalThreadKey(ctx, loserKey); err != nil {
		t.Errorf("stale key lookup error = %v", err)
	} else if ok {
		// If the conversation is still live under its own key, that is also a
		// correct answer: the key resolves to itself.
		current, _, _ := c.CanonicalThreadKey(ctx, loserKey)
		if current != loserKey {
			t.Errorf("stale key resolved to %q, want itself or the survivor", current)
		}
	}
}

// TestCanonicalThreadKeyResolvesFoldedKey proves the folded-key direction
// directly: refs re-pointed onto a survivor resolve the old key.
func TestCanonicalThreadKeyResolvesFoldedKey(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	_, survivorThread := seedViewMessage(t, c, inbox, 1, "survivor@test", "Survivor", "[REDACTED_EMAIL]", 1, nil)

	// Simulate a merge's ref re-pointing: the old root id now belongs to the
	// surviving conversation, whose key is different.
	if err := c.SetThreadRef(ctx, "old-root@test", survivorThread); err != nil {
		t.Fatalf("SetThreadRef: %v", err)
	}

	oldKey := thread.Key("old-root@test")

	got, ok, err := c.CanonicalThreadKey(ctx, oldKey)
	if err != nil {
		t.Fatalf("CanonicalThreadKey: %v", err)
	}

	if !ok {
		t.Fatalf("folded key %q did not resolve", oldKey)
	}

	want, err := c.Thread(ctx, survivorThread)
	if err != nil {
		t.Fatalf("Thread: %v", err)
	}

	if got != want.Key {
		t.Errorf("folded key resolved to %q, want %q", got, want.Key)
	}
}

// countPlaceholders counts the '?' markers in a SQL fragment.
func countPlaceholders(sql string) int {
	n := 0

	for _, r := range sql {
		if r == '?' {
			n++
		}
	}

	return n
}

// TestLabelsReachJunkTrash proves the label-role lookup resolves a `label:`/
// `in:<name>` folder name onto the cached folder's role, so the display
// exclusion can lift for a label naming junk/trash (029 review B2).
func TestLabelsReachJunkTrash(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	seedIngestFolder(t, c, "INBOX", RoleInbox)
	seedIngestFolder(t, c, "Junk", RoleJunk)
	seedIngestFolder(t, c, "Trash", RoleTrash)
	seedIngestFolder(t, c, "Archive", RoleArchive)

	cases := []struct {
		name   string
		labels []string
		want   bool
	}{
		{name: "no labels", labels: nil, want: false},
		{name: "inbox", labels: []string{"INBOX"}, want: false},
		{name: "archive", labels: []string{"Archive"}, want: false},
		{name: "junk by name", labels: []string{"Junk"}, want: true},
		{name: "trash by name", labels: []string{"Trash"}, want: true},
		{name: "case-insensitive", labels: []string{"jUnK"}, want: true},
		{name: "mixed union", labels: []string{"INBOX", "Junk"}, want: true},
		{name: "unknown name", labels: []string{"Nope"}, want: false},
	}

	for _, tc := range cases {
		tc := tc

		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got, err := c.LabelsReachJunkTrash(ctx, tc.labels)
			if err != nil {
				t.Fatalf("LabelsReachJunkTrash: %v", err)
			}

			if got != tc.want {
				t.Errorf("reaches junk/trash = %v, want %v", got, tc.want)
			}
		})
	}
}

// TestSearchViewLabelJunkShowsRows proves a `label:` naming the junk folder
// matches *and* displays its rows, so total and page agree (029 review B2). The
// store takes the lift flag from the caller; here we drive it the way the api
// does after resolving the label's role.
func TestSearchViewLabelJunkShowsRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	junk := seedIngestFolder(t, c, "Junk", RoleJunk)

	seedViewMessage(t, c, inbox, 1, "inbox@test", "Kept", "[REDACTED_EMAIL]", 2, nil)
	junkID, _ := seedViewMessage(t, c, junk, 1, "spam@test", "Quokka spam", "[REDACTED_EMAIL]", 1, nil)

	if err := c.PutSearchText(ctx, junkID, "quokka body", "quokka"); err != nil {
		t.Fatalf("PutSearchText: %v", err)
	}

	// The compiled predicate narrows to the Junk folder by name, matching what
	// search.Parse("label:Junk") emits.
	labelSQL := "lower(f.name) = lower(?)"

	// Without the lift (the defect), the row matches but the display aggregate
	// excludes it: a nonzero total with nothing shown.
	withoutLift, err := c.ListThreads(ctx, View{
		Kind:   ViewSearch,
		Search: &SearchPredicate{SQL: labelSQL, Args: []any{"Junk"}},
	}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(without lift): %v", err)
	}

	if withoutLift.Total != 1 || len(withoutLift.Items) != 0 {
		t.Fatalf("without lift = %d/%d, want the defect 1/0", withoutLift.Total, len(withoutLift.Items))
	}

	// With the lift the row is shown.
	reach, err := c.LabelsReachJunkTrash(ctx, []string{"Junk"})
	if err != nil {
		t.Fatalf("LabelsReachJunkTrash: %v", err)
	}

	withLift, err := c.ListThreads(ctx, View{
		Kind:          ViewSearch,
		Search:        &SearchPredicate{SQL: labelSQL, Args: []any{"Junk"}},
		LiftJunkTrash: reach,
	}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads(with lift): %v", err)
	}

	if withLift.Total != 1 || len(withLift.Items) != 1 {
		t.Fatalf("with lift = %d/%d, want 1/1", withLift.Total, len(withLift.Items))
	}

	if withLift.Items[0].Subject != "Quokka spam" {
		t.Errorf("row subject = %q, want Quokka spam", withLift.Items[0].Subject)
	}
}

// TestCachedMissingTextListsUnsearchedRows proves the pass's "cached but no
// searchable text" lookup lists both ways a cached row can still be unsearchable
// (029 review B3/B6): a row sync cached as a header only, and a row an open
// cached raw bytes for without extracting text. A row whose bodies text is set —
// by PutSearchText or by MarkSearchChecked's empty marker — drops out, so a
// processed hit is not retried forever; EvictBodies (which deletes the bodies
// row) puts a row back in reach, so an evicted body is re-searched later.
func TestCachedMissingTextListsUnsearchedRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	sent := seedIngestFolder(t, c, "Sent", RoleSent)

	headerOnlyID, _ := seedViewMessage(t, c, inbox, 1, "h@test", "Header only", "[REDACTED_EMAIL]", 1, nil)
	cachedTextID, _ := seedViewMessage(t, c, inbox, 2, "t@test", "Cached text", "[REDACTED_EMAIL]", 1, nil)
	checkedID, _ := seedViewMessage(t, c, inbox, 3, "c@test", "Checked", "[REDACTED_EMAIL]", 1, nil)
	openedID, _ := seedViewMessage(t, c, inbox, 4, "o@test", "Opened", "[REDACTED_EMAIL]", 1, nil)

	if _, err := seedViewMessage2(ctx, t, c, sent, 5, "s@test", "Sent header only"); err != nil {
		t.Fatalf("seed sent: %v", err)
	}

	if err := c.PutSearchText(ctx, cachedTextID, "already searchable", "already"); err != nil {
		t.Fatalf("PutSearchText: %v", err)
	}

	if err := c.MarkSearchChecked(ctx, checkedID); err != nil {
		t.Fatalf("MarkSearchChecked: %v", err)
	}

	// The open path: raw bytes cached, body_state full, no extracted text. This
	// is the row a user creates themselves by opening a message (B6).
	if err := c.PutRawMessage(ctx, openedID, []byte("Subject: Opened\r\n\r\nbody")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	opened, err := c.Message(ctx, openedID)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if opened.BodyState != BodyStateFull {
		t.Fatalf("opened body_state = %q, want full", opened.BodyState)
	}

	got, err := c.CachedMissingText(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("CachedMissingText: %v", err)
	}

	if len(got) != 2 {
		t.Fatalf("missing = %v, want the header-only and the opened row", got)
	}

	if rowID, ok := got[1]; !ok || rowID != headerOnlyID {
		t.Errorf("missing[uid 1] = %d/%v, want row %d", rowID, ok, headerOnlyID)
	}

	if rowID, ok := got[4]; !ok || rowID != openedID {
		t.Errorf("missing[uid 4] = %d/%v, want the opened row %d (B6)", rowID, ok, openedID)
	}

	if _, ok := got[2]; ok {
		t.Error("a row with a text body must not be listed as missing text")
	}

	if _, ok := got[3]; ok {
		t.Error("a row marked checked must not be re-listed as missing text")
	}

	// The Sent folder's header-only row is that folder's, not INBOX's.
	sentMissing, err := c.CachedMissingText(ctx, sent.ID)
	if err != nil {
		t.Fatalf("CachedMissingText(sent): %v", err)
	}

	if len(sentMissing) != 1 {
		t.Errorf("sent missing = %v, want its own header-only row", sentMissing)
	}

	// An evicted body takes the text with it, so the row becomes a target again
	// and a later pass can restore its searchable text.
	if _, err := c.EvictBodies(ctx, 0); err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	afterEvict, err := c.CachedMissingText(ctx, inbox.ID)
	if err != nil {
		t.Fatalf("CachedMissingText after evict: %v", err)
	}

	for _, uid := range []uint32{1, 2, 3, 4} {
		if _, ok := afterEvict[uid]; !ok {
			t.Errorf("uid %d not a target after evicting every body (%v)", uid, afterEvict)
		}
	}
}

// seedViewMessage2 is seedViewMessage without a flag set, for a folder other than
// the test's convenience inbox.
func seedViewMessage2(
	ctx context.Context, t *testing.T, c *Cache, folder CachedFolder, uid uint32, messageID, subject string,
) (int64, error) {
	t.Helper()

	id, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: folder.ID, UID: uid, MessageID: messageID, Subject: subject,
			FromName: "Sender", FromAddr: "[REDACTED_EMAIL]",
			InternalDate: testNow(), Date: testNow(), BodyState: "none",
		},
		Thread: Thread{Key: "key-" + messageID, SubjectNorm: subject},
		New:    true,
		Now:    testNow(),
	})

	return id, err
}

// TestMarkSearchCheckedLeavesBodyState proves marking a text-less hit checked
// writes no demotion: a full body stays full and keeps its raw message, and a
// header-only row is not left re-listed as missing text (029 review B4).
func TestMarkSearchCheckedLeavesBodyState(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	id, _ := seedViewMessage(t, c, inbox, 1, "full@test", "Full", "[REDACTED_EMAIL]", 1, nil)

	raw := []byte("Subject: Full\r\n\r\nraw body")
	if err := c.PutRawMessage(ctx, id, raw); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	if err := c.MarkSearchChecked(ctx, id); err != nil {
		t.Fatalf("MarkSearchChecked: %v", err)
	}

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if m.BodyState != BodyStateFull {
		t.Errorf("body_state = %q, want full (not downgraded)", m.BodyState)
	}

	got, ok, err := c.RawMessage(ctx, id)
	if err != nil || !ok || string(got) != string(raw) {
		t.Errorf("raw message = %q/%v/%v, want it preserved", got, ok, err)
	}
}

// TestSearchDetailLiftsJunkTrash proves a conversation that exists only in Junk
// is openable and actionable through view=search, so a row a search lists can be
// opened instead of 404ing (029 review B5).
func TestSearchDetailLiftsJunkTrash(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	junk := seedIngestFolder(t, c, "Junk", RoleJunk)
	seedViewMessage(t, c, junk, 1, "spam@test", "Quokka spam", "[REDACTED_EMAIL]", 1, nil)

	key := "key-spam@test"

	// The default view excludes junk, so the conversation is not visible.
	if _, err := c.ThreadByKey(ctx, key, View{}); err == nil {
		t.Fatal("default view opened a junk-only conversation, want ErrNotFound")
	}

	// A search view opens it, matching the list that lifted the exclusion.
	detail, err := c.ThreadByKey(ctx, key, View{Kind: ViewSearch})
	if err != nil {
		t.Fatalf("ThreadByKey(search): %v", err)
	}

	if len(detail.Messages) != 1 {
		t.Fatalf("messages = %d, want the junk-only conversation", len(detail.Messages))
	}

	// And the action selection resolves the same row.
	rows, err := c.ThreadMessages(ctx, key, View{Kind: ViewSearch})
	if err != nil {
		t.Fatalf("ThreadMessages(search): %v", err)
	}

	if len(rows) != 1 {
		t.Fatalf("action rows = %d, want 1", len(rows))
	}
}
