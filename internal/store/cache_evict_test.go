package store

import (
	"context"
	"testing"
	"time"
)

// bodySizes sums the text and MIME bytes of every cached body.
func bodySizes(t *testing.T, c *Cache) int64 {
	t.Helper()

	var total int64
	if err := c.db.QueryRow(`
		SELECT COALESCE(SUM(COALESCE(length(CAST(text AS BLOB)), 0) + COALESCE(length(mime), 0)), 0)
		FROM bodies`).Scan(&total); err != nil {
		t.Fatalf("sum body sizes: %v", err)
	}

	return total
}

// TestEvictBodiesOldestFirst proves bodies are evicted oldest-first until the
// byte cap holds, while headers, threads and parts survive.
func TestEvictBodiesOldestFirst(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	// Three messages with increasing internal_date, each with a body of 100
	// bytes. Order: oldest (uid 1), middle (uid 2), newest (uid 3).
	var ids []int64

	for i, day := range []int{1, 2, 3} {
		msgID, err := c.SaveMessage(ctx, CachedMessage{
			FolderID:     folderID,
			UID:          uint32(i + 1),
			Subject:      "Message",
			InternalDate: testNow().Add(time.Duration(day) * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("SaveMessage %d: %v", i, err)
		}

		if err := c.PutBody(ctx, msgID, Body{Text: string(make([]byte, 100)), Mime: make([]byte, 0)}); err != nil {
			t.Fatalf("PutBody %d: %v", i, err)
		}

		if err := c.PutPart(ctx, Part{MessageRowID: msgID, Part: "1", Filename: "keep.txt"}); err != nil {
			t.Fatalf("PutPart %d: %v", i, err)
		}

		ids = append(ids, msgID)
	}

	if total := bodySizes(t, c); total != 300 {
		t.Fatalf("body bytes = %d, want 300", total)
	}

	// Cap at 150: evict the two oldest, keep the newest.
	evicted, err := c.EvictBodies(ctx, 150)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if evicted != 2 {
		t.Errorf("evicted = %d, want 2", evicted)
	}

	if total := bodySizes(t, c); total > 150 {
		t.Errorf("body bytes after eviction = %d, want <= 150", total)
	}

	// The oldest bodies are gone, the newest survives.
	if _, ok, _ := c.Body(ctx, ids[0]); ok {
		t.Error("oldest body survived eviction")
	}

	if _, ok, _ := c.Body(ctx, ids[1]); ok {
		t.Error("middle body survived eviction")
	}

	if _, ok, _ := c.Body(ctx, ids[2]); !ok {
		t.Error("newest body was evicted")
	}

	// Headers, threads and parts are untouched.
	if _, err := c.Message(ctx, ids[0]); err != nil {
		t.Errorf("header evicted with body: %v", err)
	}

	parts, err := c.Parts(ctx, ids[0])
	if err != nil || len(parts) != 1 {
		t.Errorf("parts evicted with body: (%+v, %v)", parts, err)
	}
}

// TestEvictBodiesCountsMime proves the cap counts raw MIME as well as text.
func TestEvictBodiesCountsMime(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	msgID, err := c.SaveMessage(ctx, CachedMessage{FolderID: folderID, UID: 1, InternalDate: testNow()})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	// Text is tiny but MIME is large; a cap between them must evict.
	if err := c.PutBody(ctx, msgID, Body{Text: "tiny", Mime: make([]byte, 1000)}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	evicted, err := c.EvictBodies(ctx, 500)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if evicted != 1 {
		t.Errorf("evicted = %d, want 1 (MIME counted)", evicted)
	}
}

// TestEvictBodiesUnderCapIsNoOp proves a cap already satisfied evicts nothing.
func TestEvictBodiesUnderCapIsNoOp(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	msgID, err := c.SaveMessage(ctx, CachedMessage{FolderID: folderID, UID: 1, InternalDate: testNow()})
	if err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	if err := c.PutBody(ctx, msgID, Body{Text: "small"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	evicted, err := c.EvictBodies(ctx, 1<<20)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if evicted != 0 {
		t.Errorf("evicted = %d, want 0 under cap", evicted)
	}

	if _, ok, _ := c.Body(ctx, msgID); !ok {
		t.Error("body evicted while under cap")
	}
}
