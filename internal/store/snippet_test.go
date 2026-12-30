package store

import (
	"testing"
)

func TestSnippetSurvivesResyncAndEvictionAndGoesWithItsRow(t *testing.T) {
	t.Parallel()

	ctx := t.Context()
	c := openTestCache(t)

	folderID, err := c.SaveFolder(ctx, CachedFolder{Name: "INBOX", Delim: "/"})
	if err != nil {
		t.Fatalf("SaveFolder: %v", err)
	}

	header := CachedMessage{FolderID: folderID, UID: 7, MessageID: "<s@test>", Subject: "s", BodyState: BodyStateNone}
	in := IngestMessage{Message: header, New: true, Thread: Thread{Key: "k"}}

	id, _, err := c.IngestMessage(ctx, in)
	if err != nil {
		t.Fatalf("IngestMessage: %v", err)
	}

	written, keys, err := c.SetSnippets(ctx, folderID, map[uint32]string{7: "first words", 8: "no such message"})
	if err != nil || written != 1 || len(keys) != 1 || keys[0] != "k" {
		t.Fatalf("SetSnippets = %d %v %v, want one write in thread k", written, keys, err)
	}

	if written, _, err = c.SetSnippets(ctx, folderID, map[uint32]string{7: "other"}); err != nil || written != 0 {
		t.Fatalf("second SetSnippets = %d, %v, want nothing replaced", written, err)
	}

	want := func(after string) {
		t.Helper()

		m, err := c.Message(ctx, id)
		if err != nil || m.Snippet != "first words" {
			t.Fatalf("snippet after %s = %q, %v", after, m.Snippet, err)
		}
	}

	if _, _, err := c.IngestMessage(ctx, in); err != nil {
		t.Fatalf("re-ingest: %v", err)
	}

	want("header re-ingest")

	m, err := c.Message(ctx, id)
	if err != nil {
		t.Fatalf("Message: %v", err)
	}

	m.Snippet = ""
	if _, err := c.SaveMessage(ctx, m); err != nil {
		t.Fatalf("SaveMessage: %v", err)
	}

	want("saving the header without one")

	if err := c.PutRawMessage(ctx, id, []byte("Subject: s\r\n\r\nbody")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	if _, err := c.EvictBodies(ctx, 0, 0); err != nil {
		t.Fatalf("EvictBodies: %v", err)
	}

	want("body eviction")

	if err := c.DropFolderMessages(ctx, folderID); err != nil {
		t.Fatalf("DropFolderMessages: %v", err)
	}

	if _, _, err := c.IngestMessage(ctx, in); err != nil {
		t.Fatalf("ingest after drop: %v", err)
	}

	msgs, err := c.Messages(ctx, folderID)
	if err != nil || len(msgs) != 1 || msgs[0].Snippet != "" {
		t.Fatalf("after a folder drop = %+v, %v, want no snippet", msgs, err)
	}
}
