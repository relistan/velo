package store

import (
	"context"
	"testing"
	"time"
)

func TestCacheStatsEmpty(t *testing.T) {
	t.Parallel()

	c := openTestCache(t)

	got, err := c.Stats(context.Background())
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	if len(got.Folders) != 0 || got.Conversations != 0 || got.MailBytes != 0 || !got.Oldest.IsZero() || !got.Newest.IsZero() {
		t.Errorf("empty cache stats = %+v", got)
	}

	if got.DiskBytes <= 0 {
		t.Errorf("DiskBytes = %d, want > 0", got.DiskBytes)
	}
}

func TestCacheStatsCountsCachedAgainstServer(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox, err := c.SaveFolder(ctx, CachedFolder{Name: "INBOX", Total: 3, Unread: 1})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if _, err := c.SaveFolder(ctx, CachedFolder{Name: "Empty"}); err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	first := testNow()
	second := first.Add(time.Hour)

	var rowid int64

	for i, when := range []time.Time{first, second} {
		id, _, err := c.IngestMessage(ctx, IngestMessage{
			Message: CachedMessage{
				FolderID: inbox, UID: uint32(i + 1), MessageID: when.String(),
				InternalDate: when, Size: 100, BodyState: "none",
			},
			Thread: Thread{Key: "thread"},
			Parts: []Part{
				{Part: "2", Size: 40},
				{Part: "3", Size: 7, Inline: true},
			},
			From: []Address{{Addr: "ann@example.com"}},
			New:  true,
			Now:  when,
		})
		if err != nil {
			t.Fatalf("IngestMessage: %v", err)
		}

		rowid = id
	}

	if err := c.PutBody(ctx, rowid, Body{Text: "héllo", Mime: []byte("abc")}); err != nil {
		t.Fatalf("PutBody: %v", err)
	}

	got, err := c.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	in, empty := got.Folders[0], got.Folders[1]
	if in.Cached != 2 || in.Total != 3 || in.Unread != 1 || in.Complete {
		t.Errorf("inbox = %+v, want 2 of 3, 1 unread, incomplete", in)
	}

	if !empty.Complete {
		t.Errorf("empty folder = %+v, want complete", empty)
	}

	if got.Conversations != 1 || got.Contacts != 1 || got.MailBytes != 200 {
		t.Errorf("conversations/contacts/mail = %d/%d/%d", got.Conversations, got.Contacts, got.MailBytes)
	}

	if got.Attachments != 2 || got.AttachmentBytes != 80 {
		t.Errorf("attachments = %d, %d bytes; inline parts must not count", got.Attachments, got.AttachmentBytes)
	}

	// "héllo" is six bytes, not five characters.
	if got.Bodies != 1 || got.BodyBytes != 9 {
		t.Errorf("bodies = %d, %d bytes", got.Bodies, got.BodyBytes)
	}

	if !got.Oldest.Equal(first) || !got.Newest.Equal(second) {
		t.Errorf("range = %v to %v", got.Oldest, got.Newest)
	}

	if err := c.SetOldestSyncedUID(ctx, inbox, 1); err != nil {
		t.Fatalf("SetOldestSyncedUID: %v", err)
	}

	done, err := c.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	if !done.Folders[0].Complete {
		t.Errorf("inbox after backfill = %+v, want complete", done.Folders[0])
	}
}

// A failed STATUS leaves zeros on the folder row, which must not read as done.
func TestCacheStatsZeroTotalOverCachedMailIsUnknown(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox, err := c.SaveFolder(ctx, CachedFolder{Name: "INBOX"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	if _, _, err := c.IngestMessage(ctx, IngestMessage{
		Message: CachedMessage{FolderID: inbox, UID: 9, MessageID: "m", BodyState: "none"},
		Thread:  Thread{Key: "thread"},
		New:     true,
		Now:     testNow(),
	}); err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	got, err := c.Stats(ctx)
	if err != nil {
		t.Fatalf("Stats: %v", err)
	}

	if f := got.Folders[0]; f.Total != 1 || f.Complete {
		t.Errorf("folder = %+v, want total 1 and incomplete", f)
	}
}
