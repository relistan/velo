package store

import (
	"context"
	"sync"
	"testing"
)

// TestCacheConcurrentReadsDuringWrites proves WAL plus busy_timeout let readers
// proceed while one writer writes, with no "database is locked" (TESTING.md
// §11.2). It runs under -race.
func TestCacheConcurrentReadsDuringWrites(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "Inbox"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	const writers = 20

	var wg sync.WaitGroup

	errCh := make(chan error, writers*2)

	// Writer: insert messages.
	wg.Add(1)

	go func() {
		defer wg.Done()

		for i := 0; i < writers; i++ {
			if _, err := c.SaveMessage(ctx, CachedMessage{
				FolderID: folderID, UID: uint32(i + 1), Subject: "message", InternalDate: testNow(),
			}); err != nil {
				errCh <- err

				return
			}
		}
	}()

	// Readers: list folders and messages concurrently.
	for r := 0; r < 4; r++ {
		wg.Add(1)

		go func() {
			defer wg.Done()

			for i := 0; i < writers; i++ {
				if _, err := c.Folders(ctx); err != nil {
					errCh <- err

					return
				}

				if _, err := c.Messages(ctx, folderID); err != nil {
					errCh <- err

					return
				}
			}
		}()
	}

	wg.Wait()
	close(errCh)

	for err := range errCh {
		t.Errorf("concurrent access error: %v", err)
	}

	msgs, err := c.Messages(ctx, folderID)
	if err != nil {
		t.Fatalf("Messages: %v", err)
	}

	if len(msgs) != writers {
		t.Errorf("messages = %d, want %d", len(msgs), writers)
	}
}
