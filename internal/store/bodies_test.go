package store

import (
	"context"
	"strings"
	"testing"
)

// seedBodyMessage caches one message row (in INBOX) and returns its row id, so a
// body test has something to attach a body to.
func seedBodyMessage(t *testing.T, c *Cache) int64 {
	t.Helper()

	ctx := context.Background()
	now := testNow()

	fid, err := c.SaveFolder(ctx, CachedFolder{Name: "INBOX", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	id, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{
			FolderID: fid, UID: 1, MessageID: "m@test", Subject: "Hi",
			InternalDate: now, Date: now, BodyState: BodyStateNone,
		},
		Thread: Thread{Key: "t1", SubjectNorm: "hi"},
		New:    true,
		Now:    now,
	})
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	return id
}

// TestRawMessageRoundTrip proves PutRawMessage deflates, RawMessage inflates,
// and the state becomes full (plan 016 §5).
func TestRawMessageRoundTrip(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	id := seedBodyMessage(t, c)

	raw := []byte("Subject: Hi\r\n\r\n" + strings.Repeat("body text ", 500))

	if err := c.PutRawMessage(context.Background(), id, raw); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	got, ok, err := c.RawMessage(context.Background(), id)
	if err != nil {
		t.Fatalf("RawMessage: %v", err)
	}

	if !ok {
		t.Fatal("RawMessage ok = false after a write")
	}

	if string(got) != string(raw) {
		t.Errorf("raw round-trip mismatch: %d bytes back, want %d", len(got), len(raw))
	}

	msg, err := c.Message(context.Background(), id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if msg.BodyState != BodyStateFull {
		t.Errorf("body_state = %q, want %q", msg.BodyState, BodyStateFull)
	}

	// The stored mime is smaller than the raw bytes for repetitive input.
	if b, ok, err := c.Body(context.Background(), id); err != nil || !ok {
		t.Fatalf("Body = %v, ok %v", err, ok)
	} else if len(b.Mime) >= len(raw) {
		t.Errorf("stored mime %d bytes, want deflated below %d", len(b.Mime), len(raw))
	}
}

// TestRawMessageMissing proves an absent body is (nil, false, nil).
func TestRawMessageMissing(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	id := seedBodyMessage(t, c)

	got, ok, err := c.RawMessage(context.Background(), id)
	if err != nil || ok || got != nil {
		t.Errorf("RawMessage with no body = (%v, %v, %v), want (nil, false, nil)", got, ok, err)
	}
}

// TestPutRawMessagePreservesText proves a later open does not clobber 029's body
// text (plan 016 §2.5).
func TestPutRawMessagePreservesText(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	id := seedBodyMessage(t, c)

	ctx := context.Background()

	if err := c.PutBody(ctx, id, Body{Text: "searchable words"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	if err := c.PutRawMessage(ctx, id, []byte("Subject: x\r\n\r\nraw")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	b, ok, err := c.Body(ctx, id)
	if err != nil || !ok {
		t.Fatalf("Body = %v, ok %v", err, ok)
	}

	if b.Text != "searchable words" {
		t.Errorf("text = %q, want preserved %q", b.Text, "searchable words")
	}
}

// TestRawMessageCorrupt proves a body that cannot inflate is an error, which the
// caller treats as uncached (never a 500 path).
func TestRawMessageCorrupt(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	id := seedBodyMessage(t, c)

	ctx := context.Background()

	// PutBody writes raw bytes byte-transparently, so a non-DEFLATE value here
	// stands in for a corrupt row.
	if err := c.PutBody(ctx, id, Body{Mime: []byte("not deflate at all")}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	if _, _, err := c.RawMessage(ctx, id); err == nil {
		t.Error("RawMessage on corrupt bytes = nil error, want an inflate error")
	}
}

// TestSetMessageBodyState proves the state transition and the unknown-id error.
func TestSetMessageBodyState(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	id := seedBodyMessage(t, c)

	ctx := context.Background()

	if err := c.SetMessageBodyState(ctx, id, BodyStateText); err != nil {
		t.Fatalf("SetMessageBodyState: %v", err)
	}

	msg, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if msg.BodyState != BodyStateText {
		t.Errorf("body_state = %q, want text", msg.BodyState)
	}

	if err := c.SetMessageBodyState(ctx, 9999, BodyStateFull); err == nil {
		t.Error("SetMessageBodyState(unknown) = nil error, want ErrNotFound")
	}
}

// TestPutTextBodyRoundTrip proves PutTextBody deflates a reduced message, sets
// body_state text, preserves bodies.text and round-trips through RawMessage
// (017, plan §2.4, §5).
func TestPutTextBodyRoundTrip(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	id := seedBodyMessage(t, c)
	ctx := context.Background()

	if err := c.PutBody(ctx, id, Body{Text: "searchable words"}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	raw := []byte("Subject: Hi\r\n\r\n" + strings.Repeat("reduced text ", 100))
	if err := c.PutTextBody(ctx, id, raw); err != nil {
		t.Fatalf("PutTextBody: %v", err)
	}

	got, ok, err := c.RawMessage(ctx, id)
	if err != nil || !ok || string(got) != string(raw) {
		t.Errorf("RawMessage = (%q, %v, %v), want the reduced bytes", got, ok, err)
	}

	msg, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	if msg.BodyState != BodyStateText {
		t.Errorf("body_state = %q, want text", msg.BodyState)
	}

	b, ok, err := c.Body(ctx, id)
	if err != nil || !ok {
		t.Fatalf("Body = %v, ok %v", err, ok)
	}

	if b.Text != "searchable words" {
		t.Errorf("bodies.text = %q, want preserved", b.Text)
	}

	if len(b.Mime) >= len(raw) {
		t.Errorf("stored mime %d bytes, want deflated below %d", len(b.Mime), len(raw))
	}

	if err := c.PutTextBody(ctx, 9999, raw); err == nil {
		t.Error("PutTextBody(unknown) = nil, want ErrNotFound")
	}
}
