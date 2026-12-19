package store

import (
	"context"
	"testing"
)

// TestRebaseRowIDsKeepsFTSIndex proves shifting a cache's row ids leaves the
// contentless FTS index pointing at the same messages. messages.id is the FTS
// rowid but not a column the messages_au trigger watches, so a bare UPDATE
// would leave the old rowids indexed and the new ones missing (035 review B1).
func TestRebaseRowIDsKeepsFTSIndex(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)

	inbox := seedIngestFolder(t, c, "INBOX", RoleInbox)
	id, _ := seedViewMessage(t, c, inbox, 1, "needle@test", "needleword", "[REDACTED_EMAIL]", 0, nil)

	if err := c.PutSearchText(ctx, id, "quokka sighting", "quokka"); err != nil {
		t.Fatalf("PutSearchText: %v", err)
	}

	// searchFor is the shipped goldens' predicate shape: a message is a text hit
	// when its id is an FTS rowid matching the query (029, internal/search/sql.go).
	searchFor := func(match string) []int64 {
		t.Helper()

		rows, err := c.db.QueryContext(ctx,
			`SELECT m.id FROM messages m
			 WHERE m.id IN (SELECT rowid FROM message_fts WHERE message_fts MATCH ?)
			 ORDER BY m.id`, match)
		if err != nil {
			t.Fatalf("search %q: %v", match, err)
		}

		defer func() { _ = rows.Close() }()

		var ids []int64

		for rows.Next() {
			var got int64
			if err := rows.Scan(&got); err != nil {
				t.Fatalf("scan %q: %v", match, err)
			}

			ids = append(ids, got)
		}

		if err := rows.Err(); err != nil {
			t.Fatalf("rows %q: %v", match, err)
		}

		return ids
	}

	const delta = int64(10000)

	for _, match := range []string{"needleword", "quokka"} {
		if got := ftsCount(t, c, match); got != 1 {
			t.Fatalf("before rebase, FTS %q count = %d, want 1", match, got)
		}

		if got := searchFor(match); len(got) != 1 || got[0] != id {
			t.Fatalf("before rebase, search %q = %v, want [%d]", match, got, id)
		}
	}

	if err := c.RebaseRowIDs(ctx, delta); err != nil {
		t.Fatalf("RebaseRowIDs: %v", err)
	}

	for _, match := range []string{"needleword", "quokka"} {
		if got := ftsCount(t, c, match); got != 1 {
			t.Errorf("after rebase, FTS %q count = %d, want 1", match, got)
		}

		if got := searchFor(match); len(got) != 1 || got[0] != id+delta {
			t.Errorf("after rebase, search %q = %v, want [%d]", match, got, id+delta)
		}
	}

	// The index has no stale row for the old id, and every message is indexed
	// exactly once.
	if got, want := ftsRows(t, c), 1; got != want {
		t.Errorf("FTS rows after rebase = %d, want %d", got, want)
	}
}
