package store

import (
	"context"
	"crypto/sha256"
	"strings"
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
	evicted, err := c.EvictBodies(ctx, 150, 0)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if evicted.Count != 2 {
		t.Errorf("evicted = %d, want 2", evicted.Count)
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

	evicted, err := c.EvictBodies(ctx, 500, 0)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if evicted.Count != 1 {
		t.Errorf("evicted = %d, want 1 (MIME counted)", evicted.Count)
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

	evicted, err := c.EvictBodies(ctx, 1<<20, 0)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if evicted.Count != 0 {
		t.Errorf("evicted = %d, want 0 under cap", evicted.Count)
	}

	if _, ok, _ := c.Body(ctx, msgID); !ok {
		t.Error("body evicted while under cap")
	}
}

// seedBodies stores one 100-byte body per day given, oldest first, each with the
// word "payload" in its text and "header" in its subject.
func seedBodies(t *testing.T, c *Cache, days int) []int64 {
	t.Helper()

	ctx := context.Background()

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	ids := make([]int64, 0, days)

	for i := range days {
		id, err := c.SaveMessage(ctx, CachedMessage{
			FolderID:     folderID,
			UID:          uint32(i + 1),
			Subject:      "header",
			BodyState:    BodyStateNone,
			InternalDate: testNow().Add(time.Duration(i) * 24 * time.Hour),
		})
		if err != nil {
			t.Fatalf("SaveMessage: %v", err)
		}

		putBody100(t, c, id)

		ids = append(ids, id)
	}

	return ids
}

func putBody100(t *testing.T, c *Cache, id int64) {
	t.Helper()

	ctx := context.Background()

	text := "payload" + strings.Repeat(" ", 93)
	if err := c.PutBody(ctx, id, Body{Text: text}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	if err := c.SetMessageBodyState(ctx, id, BodyStateFull); err != nil {
		t.Fatalf("SetMessageBodyState: %v", err)
	}
}

// bodyStates reports which of ids still have a body, failing when a message's
// body_state disagrees with its bodies row.
func bodyStates(t *testing.T, c *Cache, ids []int64) []bool {
	t.Helper()

	out := make([]bool, len(ids))

	for i, id := range ids {
		_, ok, err := c.Body(context.Background(), id)
		if err != nil {
			t.Fatalf("Body: %v", err)
		}

		msg, err := c.Message(context.Background(), id)
		if err != nil {
			t.Fatalf("Message: %v", err)
		}

		want := BodyStateNone
		if ok {
			want = BodyStateFull
		}

		if msg.BodyState != want {
			t.Errorf("message %d body_state = %q, want %q", i, msg.BodyState, want)
		}

		out[i] = ok
	}

	return out
}

func ftsMatches(t *testing.T, c *Cache, query string) int {
	t.Helper()

	var n int
	if err := c.db.QueryRow(sqlFTSCount, query).Scan(&n); err != nil {
		t.Fatalf("fts count: %v", err)
	}

	return n
}

// TestEvictBodiesGoesToNineTenthsOfTheCap proves an overflow evicts past the
// cap, so the next write does not have to scan again, and keeps the search index
// in step: the evicted bodies' words go, their headers stay.
func TestEvictBodiesGoesToNineTenthsOfTheCap(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	ids := seedBodies(t, c, 11)

	evicted, err := c.EvictBodies(ctx, 1000, 0)
	if err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	newest := testNow().Add(24 * time.Hour).Truncate(time.Second).UTC()
	if evicted.Count != 2 || !evicted.Newest.Equal(newest) {
		t.Errorf("evicted = %+v, want 2 up to %v", evicted, newest)
	}

	if got := bodyStates(t, c, ids); got[0] || got[1] || !got[2] {
		t.Errorf("bodies held = %v, want all but the two oldest", got)
	}

	if body, header := ftsMatches(t, c, "payload"), ftsMatches(t, c, "header"); body != 9 || header != 11 {
		t.Errorf("index matches body %d header %d, want 9 and 11", body, header)
	}
}

// TestEvictBodiesSparesTheNamedMessage proves the body just stored for a reader
// survives even when it is the oldest.
func TestEvictBodiesSparesTheNamedMessage(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ids := seedBodies(t, c, 3)

	if _, err := c.EvictBodies(context.Background(), 150, ids[0]); err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	if got := bodyStates(t, c, ids); !got[0] || got[1] || got[2] {
		t.Errorf("bodies held = %v, want only the spared one", got)
	}
}

// TestEvictBodiesNoticesLaterWrites proves the running size bound counts writes
// made after a scan, and that a bound left high by a delete evicts nothing.
func TestEvictBodiesNoticesLaterWrites(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	ids := seedBodies(t, c, 4)

	trim := func() int {
		t.Helper()

		evicted, err := c.EvictBodies(ctx, 400, 0)
		if err != nil {
			t.Fatalf("EvictBodies: %v", err)
		}

		return evicted.Count
	}

	if n := trim(); n != 0 {
		t.Fatalf("evicted %d at the cap, want 0", n)
	}

	if err := c.DeleteMessage(ctx, ids[3]); err != nil {
		t.Fatalf("DeleteMessage: %v", err)
	}

	putBody100(t, c, ids[2])

	if n := trim(); n != 0 {
		t.Errorf("evicted %d with room left by a delete, want 0", n)
	}

	if err := c.PutRawMessage(ctx, ids[0], incompressible(120)); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	if err := c.PutTextBody(ctx, ids[1], incompressible(120)); err != nil {
		t.Fatalf("PutTextBody: %v", err)
	}

	for range 2 {
		putBody100(t, c, ids[2])
	}

	if n := trim(); n == 0 {
		t.Error("writes past the cap evicted nothing")
	}

	if total := bodySizes(t, c); total > 400 {
		t.Errorf("body bytes = %d, want <= 400", total)
	}
}

// incompressible returns n bytes no compressor shrinks, so stored sizes do not
// depend on the Go release's deflate.
func incompressible(n int) []byte {
	var out []byte

	for block := sha256.Sum256(nil); len(out) < n; block = sha256.Sum256(block[:]) {
		out = append(out, block[:]...)
	}

	return out[:n]
}

// TestEvictBodiesBefore proves body_days removes only the bodies of older mail.
func TestEvictBodiesBefore(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)
	ids := seedBodies(t, c, 3)

	n, err := c.EvictBodiesBefore(context.Background(), testNow().Add(2*24*time.Hour))
	if err != nil {
		t.Fatalf("EvictBodiesBefore: %v", err)
	}

	if n != 2 {
		t.Errorf("expired = %d, want 2", n)
	}

	if got := bodyStates(t, c, ids); got[0] || got[1] || !got[2] {
		t.Errorf("bodies held = %v, want only the newest", got)
	}

	if body, header := ftsMatches(t, c, "payload"), ftsMatches(t, c, "header"); body != 1 || header != 3 {
		t.Errorf("index matches body %d header %d, want 1 and 3", body, header)
	}
}
