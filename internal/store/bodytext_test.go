package store

import (
	"context"
	"slices"
	"strings"
	"testing"
	"time"
)

// putUnindexed stores a raw body with no search text, as an open does.
func putUnindexed(t *testing.T, c *Cache, id int64) {
	t.Helper()

	if err := c.PutRawMessage(context.Background(), id, []byte("Subject: s\r\n\r\nzebra\r\n")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}
}

func setText(t *testing.T, c *Cache, id int64, text string) {
	t.Helper()

	if err := c.SetBodyText(context.Background(), id, text); err != nil {
		t.Fatalf("SetBodyText: %v", err)
	}
}

func TestSetBodyTextIndexesBesideHeaders(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	_, id := seedFolderAndMessage(t, c, "header")
	putUnindexed(t, c, id)

	raw, ok, err := c.UnindexedBody(ctx, id)
	if err != nil || !ok || string(raw) != "Subject: s\r\n\r\nzebra\r\n" {
		t.Fatalf("UnindexedBody = %q, %v, %v, want the stored message", raw, ok, err)
	}

	setText(t, c, id, "zebra")

	if body, header := ftsCount(t, c, "zebra"), ftsCount(t, c, "header"); body != 1 || header != 1 {
		t.Errorf("matches body %d header %d, want 1 and 1", body, header)
	}

	// Storing the same body again keeps its text.
	putUnindexed(t, c, id)

	if n := ftsCount(t, c, "zebra"); n != 1 {
		t.Errorf("matches after a second store = %d, want 1", n)
	}

	if _, ok, err := c.UnindexedBody(ctx, id); ok || err != nil {
		t.Errorf("UnindexedBody after indexing = %v, %v, want nothing to do", ok, err)
	}
}

func TestSetBodyTextAfterTheBodyWentDoesNothing(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	_, id := seedFolderAndMessage(t, c, "header")

	setText(t, c, id, "zebra")

	if n := ftsCount(t, c, "zebra"); n != 0 {
		t.Errorf("matches = %d, want 0", n)
	}
}

func TestUnindexedBodiesNewestFirst(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	folderID, first := seedFolderAndMessage(t, c, "one")

	newer, err := c.SaveMessage(ctx, CachedMessage{FolderID: folderID, UID: 2, InternalDate: testNow().Add(time.Hour)})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	empty, err := c.SaveMessage(ctx, CachedMessage{FolderID: folderID, UID: 3, InternalDate: testNow()})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	for _, id := range []int64{first, newer, empty} {
		putUnindexed(t, c, id)
	}

	// A body with no words is done, not pending.
	setText(t, c, empty, "")

	ids, err := c.UnindexedBodies(ctx)
	if err != nil {
		t.Fatalf("UnindexedBodies: %v", err)
	}

	if want := []int64{newer, first}; !slices.Equal(ids, want) {
		t.Errorf("UnindexedBodies = %v, want %v", ids, want)
	}
}

// TestBodyTextCountsAgainstTheCap proves text stored after a scan moves the
// running size bound, and that evicting it drops its terms and keeps headers.
func TestBodyTextCountsAgainstTheCap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	_, id := seedFolderAndMessage(t, c, "header")
	putUnindexed(t, c, id)

	const capBytes = 200

	if got, err := c.EvictBodies(ctx, capBytes, 0); err != nil || got.Count != 0 {
		t.Fatalf("EvictBodies before indexing = %+v, %v, want nothing", got, err)
	}

	setText(t, c, id, "zebra "+strings.Repeat("a", capBytes))

	if got, err := c.EvictBodies(ctx, capBytes, 0); err != nil || got.Count != 1 {
		t.Fatalf("EvictBodies = %+v, %v, want the body", got, err)
	}

	if body, header := ftsCount(t, c, "zebra"), ftsCount(t, c, "header"); body != 0 || header != 1 {
		t.Errorf("matches body %d header %d, want 0 and 1", body, header)
	}
}

// TestDroppedFolderLeavesNoBodyTerms covers a UIDVALIDITY reset: nothing of
// the old messages may match, even when their row ids are used again.
func TestDroppedFolderLeavesNoBodyTerms(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	folderID, id := seedFolderAndMessage(t, c, "header")
	putUnindexed(t, c, id)
	setText(t, c, id, "zebra")

	if err := c.DropFolderMessages(ctx, folderID); err != nil {
		t.Fatalf("DropFolderMessages: %v", err)
	}

	if n := ftsRows(t, c); n != 0 {
		t.Errorf("fts rows after the drop = %d, want 0", n)
	}

	again, err := c.SaveMessage(ctx, CachedMessage{FolderID: folderID, UID: 1, InternalDate: testNow()})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	if n := ftsCount(t, c, "zebra"); n != 0 {
		t.Errorf("row %d reuses %d and matches %d old terms, want 0", again, id, n)
	}
}

func TestDeleteMessagesLeavesNoBodyTerms(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	_, id := seedFolderAndMessage(t, c, "header")
	putUnindexed(t, c, id)
	setText(t, c, id, "zebra")

	if err := c.DeleteMessages(ctx, []int64{id}); err != nil {
		t.Fatalf("DeleteMessages: %v", err)
	}

	if n := ftsRows(t, c); n != 0 {
		t.Errorf("fts rows after the delete = %d, want 0", n)
	}
}
