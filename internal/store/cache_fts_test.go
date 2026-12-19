package store

import (
	"context"
	"testing"
	"time"
)

// ftsCount returns how many rows match the FTS query.
func ftsCount(t *testing.T, c *Cache, match string) int {
	t.Helper()

	var n int
	if err := c.db.QueryRow(`SELECT count(*) FROM message_fts WHERE message_fts MATCH ?`, match).Scan(&n); err != nil {
		t.Fatalf("fts match %q: %v", match, err)
	}

	return n
}

// ftsRows returns the total number of indexed rows.
func ftsRows(t *testing.T, c *Cache) int {
	t.Helper()

	var n int
	if err := c.db.QueryRow(`SELECT count(*) FROM message_fts`).Scan(&n); err != nil {
		t.Fatalf("count fts rows: %v", err)
	}

	return n
}

// seedFolderAndMessage saves one folder and one message and returns their ids.
func seedFolderAndMessage(t *testing.T, c *Cache, subject string) (int64, int64) {
	t.Helper()

	ctx := context.Background()

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	msgID, err := c.SaveMessage(ctx, CachedMessage{
		FolderID:     folderID,
		UID:          1,
		Subject:      subject,
		FromName:     "Ann Example",
		FromAddr:     "ann@example.com",
		To:           []Address{{Name: "Bob", Addr: "bob@example.com"}},
		InternalDate: testNow(),
	})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	return folderID, msgID
}

// TestFTSHeadersSearchable proves a message's subject, sender and recipients are
// indexed on insert, with diacritic folding.
func TestFTSHeadersSearchable(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	seedFolderAndMessage(t, c, "Hello café")

	if n := ftsCount(t, c, "cafe"); n != 1 {
		t.Errorf("MATCH cafe = %d, want 1 (diacritic folding)", n)
	}

	if n := ftsCount(t, c, "ann"); n != 1 {
		t.Errorf("MATCH ann (sender) = %d, want 1", n)
	}

	if n := ftsCount(t, c, "bob"); n != 1 {
		t.Errorf("MATCH bob (recipient) = %d, want 1", n)
	}
}

// TestFTSBodyAddRemove proves body text is searchable when added, old terms
// vanish on replace, and removing a body keeps the header terms.
func TestFTSBodyAddRemove(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	_, msgID := seedFolderAndMessage(t, c, "Quarterly report")

	if err := c.PutBody(ctx, msgID, Body{Text: "the quick brown fox"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	if n := ftsCount(t, c, "quick"); n != 1 {
		t.Errorf("MATCH quick = %d, want 1", n)
	}

	if err := c.PutBody(ctx, msgID, Body{Text: "slow green turtle"}); err != nil {
		t.Fatalf("PutBody replace: %v", err)
	}

	if n := ftsCount(t, c, "quick"); n != 0 {
		t.Errorf("MATCH quick after replace = %d, want 0", n)
	}

	if n := ftsCount(t, c, "turtle"); n != 1 {
		t.Errorf("MATCH turtle = %d, want 1", n)
	}

	if err := c.DeleteBody(ctx, msgID); err != nil {
		t.Fatalf("DeleteBody: %v", err)
	}

	if n := ftsCount(t, c, "turtle"); n != 0 {
		t.Errorf("MATCH turtle after delete = %d, want 0", n)
	}

	// Headers survive the body removal.
	if n := ftsCount(t, c, "quarterly"); n != 1 {
		t.Errorf("MATCH quarterly after body delete = %d, want 1", n)
	}
}

// TestFTSResubjectRemovesStaleTerm proves changing the subject drops the old
// subject term and adds the new one.
func TestFTSResubjectRemovesStaleTerm(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, msgID := seedFolderAndMessage(t, c, "Original subject")

	if n := ftsCount(t, c, "original"); n != 1 {
		t.Fatalf("MATCH original = %d, want 1", n)
	}

	if _, err := c.SaveMessage(ctx, CachedMessage{
		ID:           msgID,
		FolderID:     folderID,
		UID:          1,
		Subject:      "Updated subject",
		FromName:     "Ann Example",
		FromAddr:     "ann@example.com",
		InternalDate: testNow(),
	}); err != nil {
		t.Fatalf("SaveMessage update: %v", err)
	}

	if n := ftsCount(t, c, "original"); n != 0 {
		t.Errorf("MATCH original after resubject = %d, want 0", n)
	}

	if n := ftsCount(t, c, "updated"); n != 1 {
		t.Errorf("MATCH updated = %d, want 1", n)
	}
}

// TestFTSMessageDeleteRemovesRows proves deleting a message removes its FTS
// row, for both a body-bearing and a bodyless message (the latter pins the
// messages_ad trigger, which the bodies cascade would otherwise mask).
func TestFTSMessageDeleteRemovesRows(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, msgID := seedFolderAndMessage(t, c, "Delete me")

	if err := c.PutBody(ctx, msgID, Body{Text: "ephemeral body"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	if n := ftsCount(t, c, "delete"); n != 1 {
		t.Fatalf("MATCH delete = %d, want 1", n)
	}

	if err := c.DeleteMessage(ctx, msgID); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}

	if n := ftsCount(t, c, "delete"); n != 0 {
		t.Errorf("MATCH delete after message delete = %d, want 0", n)
	}

	if n := ftsCount(t, c, "ephemeral"); n != 0 {
		t.Errorf("MATCH ephemeral after message delete = %d, want 0", n)
	}

	// A bodyless message must also lose its header FTS row on delete; the
	// bodies delete trigger cannot be what removes it.
	bodylessID, err := c.SaveMessage(ctx, CachedMessage{
		FolderID: folderID, UID: 2, Subject: "Bodyless victim", InternalDate: testNow(),
	})
	if err != nil {
		t.Fatalf("SaveMessage bodyless: %v", err)
	}

	if n := ftsCount(t, c, "bodyless"); n != 1 {
		t.Fatalf("MATCH bodyless = %d, want 1 before delete", n)
	}

	if err := c.DeleteMessage(ctx, bodylessID); err != nil {
		t.Fatalf("DeleteMessage bodyless: %v", err)
	}

	if n := ftsRows(t, c); n != 0 {
		t.Errorf("fts rows after bodyless message delete = %d, want 0", n)
	}
}

// TestFTSFolderDeleteCascades proves deleting a folder removes its messages'
// FTS rows through the cascade and row triggers.
func TestFTSFolderDeleteCascades(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, msgID := seedFolderAndMessage(t, c, "Cascade victim")

	if err := c.PutBody(ctx, msgID, Body{Text: "bodywords"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	if err := c.DeleteFolder(ctx, folderID); err != nil {
		t.Fatalf("DeleteFolder: %v", err)
	}

	if n := ftsRows(t, c); n != 0 {
		t.Errorf("fts rows after folder delete = %d, want 0", n)
	}

	// The body and messages are gone too.
	var bodies int
	if err := c.db.QueryRow(`SELECT count(*) FROM bodies`).Scan(&bodies); err != nil {
		t.Fatalf("count bodies: %v", err)
	}

	if bodies != 0 {
		t.Errorf("bodies after folder delete = %d, want 0", bodies)
	}
}

// TestFTSRebuildFromSource proves a full rebuild restores exactly the source
// rows.
func TestFTSRebuildFromSource(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	_, msgID := seedFolderAndMessage(t, c, "Rebuildable")
	if err := c.PutBody(ctx, msgID, Body{Text: "reindexable body"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	// Wipe the index, then rebuild from source rows.
	if _, err := c.db.Exec(`DELETE FROM message_fts`); err != nil {
		t.Fatalf("wipe fts: %v", err)
	}

	if n := ftsRows(t, c); n != 0 {
		t.Fatalf("fts rows after wipe = %d, want 0", n)
	}

	if _, err := c.db.Exec(`
		INSERT INTO message_fts(rowid, subject, from_text, to_text, body)
		SELECT m.id,
			COALESCE(m.subject, ''),
			COALESCE(m.from_name, '') || ' ' || COALESCE(m.from_addr, ''),
			COALESCE((SELECT group_concat(
				COALESCE(json_extract(j.value, '$.name'), '') || ' ' ||
				COALESCE(json_extract(j.value, '$.addr'), ''), ' ')
				FROM json_each(CASE WHEN json_valid(m.to_json) THEN m.to_json ELSE '[]' END) AS j), ''),
			COALESCE((SELECT text FROM bodies WHERE message_rowid = m.id), '')
		FROM messages m`); err != nil {
		t.Fatalf("rebuild fts: %v", err)
	}

	if n := ftsCount(t, c, "rebuildable"); n != 1 {
		t.Errorf("MATCH rebuildable after rebuild = %d, want 1", n)
	}

	if n := ftsCount(t, c, "reindexable"); n != 1 {
		t.Errorf("MATCH reindexable after rebuild = %d, want 1", n)
	}
}

// TestFTSMalformedRecipientsTolerated proves NULL and malformed to_json do not
// abort the insert (the json_valid guard).
func TestFTSMalformedRecipientsTolerated(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	// A message with no recipients.
	if _, err := c.SaveMessage(ctx, CachedMessage{FolderID: folderID, UID: 1, Subject: "No recipients"}); err != nil {
		t.Fatalf("SaveMessage no recipients: %v", err)
	}

	// A malformed to_json written directly must not break the trigger.
	if _, err := c.db.Exec(`
		INSERT INTO messages(folder_id, uid, subject, to_json) VALUES (?, 2, 'Bad json', '{not json')`,
		folderID); err != nil {
		t.Fatalf("insert malformed to_json: %v", err)
	}

	if n := ftsCount(t, c, "recipients"); n != 1 {
		t.Errorf("MATCH recipients = %d, want 1", n)
	}

	if n := ftsCount(t, c, "json"); n != 1 {
		t.Errorf("MATCH json = %d, want 1", n)
	}
}

// TestAccessorsRoundTrip proves folders, messages, threads, refs, bodies, parts
// and addresses persist and read back.
func TestAccessorsRoundTrip(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	parent, err := c.SaveFolder(ctx, CachedFolder{Name: "Archive", Delim: "/", Subscribed: true})
	if err != nil {
		t.Fatalf("SaveFolder parent: %v", err)
	}

	role := RoleSent
	child, err := c.SaveFolder(ctx, CachedFolder{Name: "Sent", ParentID: &parent, Role: &role})
	if err != nil {
		t.Fatalf("SaveFolder child: %v", err)
	}

	folders, err := c.Folders(ctx)
	if err != nil {
		t.Fatalf("Folders: %v", err)
	}

	if len(folders) != 2 {
		t.Fatalf("Folders = %d, want 2", len(folders))
	}

	threadID, err := c.SaveThread(ctx, Thread{
		Key: "thread-key", SubjectNorm: "subject", LastDate: testNow(), MessageCount: 1,
	})
	if err != nil {
		t.Fatalf("SaveThread: %v", err)
	}

	if err := c.SetThreadRef(ctx, "<msgid@example>", threadID); err != nil {
		t.Fatalf("SetThreadRef: %v", err)
	}

	gotThread, ok, err := c.ThreadRef(ctx, "<msgid@example>")
	if err != nil || !ok || gotThread != threadID {
		t.Fatalf("ThreadRef = (%d, %v, %v), want (%d, true, nil)", gotThread, ok, err, threadID)
	}

	msgID, err := c.SaveMessage(ctx, CachedMessage{
		FolderID:      child,
		UID:           42,
		ModSeq:        7,
		Flags:         []string{"\\Seen"},
		Keywords:      []string{"$Work"},
		MessageID:     "<msgid@example>",
		ThreadID:      &threadID,
		InternalDate:  testNow(),
		Date:          testNow(),
		FromName:      "Ann",
		FromAddr:      "ann@example.com",
		To:            []Address{{Name: "Bob", Addr: "bob@example.com"}},
		Cc:            []Address{{Name: "Cat", Addr: "cat@example.com"}},
		Subject:       "Hi",
		Snippet:       "the first words",
		Size:          1234,
		HasAttachment: true,
		BodyState:     "text",
		Pending:       "read",
	})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	got, err := c.Message(ctx, msgID)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if got.UID != 42 || got.Subject != "Hi" || !got.HasAttachment || got.BodyState != "text" ||
		got.Pending != "read" {
		t.Errorf("Message round-trip mismatch: %+v", got)
	}

	if len(got.Flags) != 1 || got.Flags[0] != "\\Seen" {
		t.Errorf("flags = %v, want [\\Seen]", got.Flags)
	}

	if len(got.To) != 1 || got.To[0].Addr != "bob@example.com" {
		t.Errorf("to = %v, want bob", got.To)
	}

	if len(got.Cc) != 1 || got.Cc[0].Addr != "cat@example.com" {
		t.Errorf("cc = %v, want cat", got.Cc)
	}

	if got.ThreadID == nil || *got.ThreadID != threadID {
		t.Errorf("thread id = %v, want %d", got.ThreadID, threadID)
	}

	listed, err := c.Messages(ctx, child)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}

	if len(listed) != 1 || listed[0].UID != 42 {
		t.Fatalf("Messages = %+v, want one message uid 42", listed)
	}

	// Bodies.
	if err := c.PutBody(ctx, msgID, Body{Text: "hello body", Mime: []byte("raw mime")}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	body, ok, err := c.Body(ctx, msgID)
	if err != nil || !ok {
		t.Fatalf("Body = (%+v, %v, %v), want present", body, ok, err)
	}

	if body.Text != "hello body" || string(body.Mime) != "raw mime" {
		t.Errorf("Body round-trip mismatch: %+v", body)
	}

	// Parts.
	if err := c.PutPart(ctx, Part{
		MessageRowID: msgID, Part: "1.2", Filename: "a.pdf", ContentType: "application/pdf",
		Size: 9, ContentID: "cid1", Inline: true,
	}); err != nil {
		t.Fatalf("PutPart: %v", err)
	}

	parts, err := c.Parts(ctx, msgID)
	if err != nil || len(parts) != 1 {
		t.Fatalf("Parts = (%+v, %v), want one part", parts, err)
	}

	if parts[0].Filename != "a.pdf" || !parts[0].Inline {
		t.Errorf("part round-trip mismatch: %+v", parts[0])
	}

	// Address counters.
	if err := c.RecordAddresses(ctx, []Address{{Name: "Bob", Addr: "bob@example.com"}}, false, testNow()); err != nil {
		t.Fatalf("RecordAddresses recv: %v", err)
	}

	if err := c.RecordAddresses(ctx, []Address{{Name: "Bob", Addr: "bob@example.com"}}, true, testNow()); err != nil {
		t.Fatalf("RecordAddresses sent: %v", err)
	}

	addr, ok, sent, recv, _, err := c.Address(ctx, "bob@example.com")
	if err != nil || !ok {
		t.Fatalf("Address = (%+v, %v, %v), want present", addr, ok, err)
	}

	if sent != 1 || recv != 1 {
		t.Errorf("address counters = (sent %d, recv %d), want (1,1)", sent, recv)
	}
}

// TestAccessorsNotFoundPaths proves unknown ids return ErrNotFound or ok=false.
func TestAccessorsNotFoundPaths(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	if _, err := c.Message(ctx, 999); err == nil {
		t.Error("Message(unknown) = nil error, want ErrNotFound")
	}

	if _, err := c.Thread(ctx, 999); err == nil {
		t.Error("Thread(unknown) = nil error, want ErrNotFound")
	}

	if _, ok, err := c.Body(ctx, 999); err != nil || ok {
		t.Errorf("Body(unknown) = (ok %v, err %v), want (false, nil)", ok, err)
	}

	if _, ok, _, _, _, err := c.Address(ctx, "nobody@example.com"); err != nil || ok {
		t.Errorf("Address(unknown) = (ok %v, err %v), want (false, nil)", ok, err)
	}

	if _, ok, err := c.ThreadRef(ctx, "nope"); err != nil || ok {
		t.Errorf("ThreadRef(unknown) = (ok %v, err %v), want (false, nil)", ok, err)
	}
}

// TestTouchAndLastUsed proves the marker round-trips through the caller's clock.
func TestTouchAndLastUsed(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	now := time.Unix(1_700_000_000, 0).UTC()
	c := openTestCacheAt(t, now)

	got, ok, err := c.LastUsed(ctx)
	if err != nil || !ok {
		t.Fatalf("LastUsed = (%v, %v, %v), want present", got, ok, err)
	}

	if !got.Equal(now) {
		t.Errorf("LastUsed = %v, want %v", got, now)
	}

	later := now.Add(72 * time.Hour)
	if err := c.Touch(ctx, later); err != nil {
		t.Fatalf("Touch: %v", err)
	}

	got, _, err = c.LastUsed(ctx)
	if err != nil {
		t.Fatalf("LastUsed after Touch: %v", err)
	}

	if !got.Equal(later) {
		t.Errorf("LastUsed = %v, want %v", got, later)
	}
}
