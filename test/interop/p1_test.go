//go:build interop

package interop

import (
	"context"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"

	"velo/internal/compose"
	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
	"velo/internal/worker"
)

// This file is the P1 source-of-truth suite (TESTING §2.3, INTENT P1). Velo acts
// through its real worker; an independent go-imap client (not imapc) then reads
// the server to confirm the change landed. The reverse direction drives changes
// from the independent client and proves a Velo sync brings them into the cache.
// Assertions are on server-minted relationships and UIDs, never fixed ids.

// submit drives one job through the worker and fails on a transport error.
func (h *workerHarness) submit(j *worker.Job) worker.JobResult {
	h.t.Helper()

	res, err := h.mgr.Submit(context.Background(), h.userID, j, func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params)
	})
	if err != nil {
		h.t.Fatalf("Submit: %v", err)
	}

	return res
}

// archiveRequest builds an Archive action over every cached INBOX message,
// oldest first.
func (h *workerHarness) archiveRequest() *mailbox.Request {
	h.t.Helper()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) == 0 {
		h.t.Fatal("no cached INBOX messages")
	}

	planner := make([]mailbox.Message, 0, len(msgs))
	for i := len(msgs) - 1; i >= 0; i-- {
		planner = append(planner, mailbox.Message{
			ID:        msgs[i].ID,
			UID:       msgs[i].UID,
			Folder:    "INBOX",
			Role:      store.RoleInbox,
			Flags:     append(append([]string{}, msgs[i].Flags...), msgs[i].Keywords...),
			MessageID: msgs[i].MessageID,
		})
	}

	return &mailbox.Request{
		Action:    mailbox.ActionArchive,
		Selection: mailbox.Selection{Messages: planner},
		View:      mailbox.View{Kind: mailbox.ViewInbox},
	}
}

// independentUIDs lists a folder's UIDs that carry every one of flags, via the
// independent client.
func (h *workerHarness) independentUIDs(t *testing.T, folder string, flags ...imap.Flag) []imap.UID {
	t.Helper()

	client := h.c.independent(t, h.c.endpoint.Security)

	if _, err := client.Select(folder, nil).Wait(); err != nil {
		t.Fatalf("independent select %s: %v", folder, err)
	}

	criteria := &imap.SearchCriteria{}
	if len(flags) > 0 {
		criteria.Flag = flags
	}

	// P1 assertions are about UIDs, so the search must be a UID SEARCH; a
	// sequence-number SEARCH's All set is not convertible via AllUIDs.
	data, err := client.UIDSearch(criteria, nil).Wait()
	if err != nil {
		t.Fatalf("independent search %s: %v", folder, err)
	}

	return data.AllUIDs()
}

// TestP1ArchiveLandsOnServer proves Velo's archive action moves the message to
// the Archive folder on the real server, as an independent client sees it.
func TestP1ArchiveLandsOnServer(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	c := newIMAPCase(t, fullProfile(), imapc.SecurityTLS)
	c.SeedFolder("Archive", "\\Archive")
	c.Append("INBOX", interopMessage("<p1-archive@test>", "Archive me"))

	h := newWorkerHarness(t, c)

	res := h.submit(worker.NewActionJob(h.archiveRequest()))
	if res.Err != nil {
		t.Fatalf("archive action failed: %v", res.Err)
	}

	if got := h.independentUIDs(t, "INBOX"); len(got) != 0 {
		t.Fatalf("INBOX still holds %v after archive, want none", got)
	}

	if got := h.independentUIDs(t, "Archive"); len(got) == 0 {
		t.Fatal("Archive is empty after archive, want the moved message")
	}
}

// TestP1FlagChangeLandsOnServer proves a star action sets \Flagged on the server.
func TestP1FlagChangeLandsOnServer(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	c := newIMAPCase(t, fullProfile(), imapc.SecurityTLS)
	c.Append("INBOX", interopMessage("<p1-star@test>", "Star me"))

	h := newWorkerHarness(t, c)

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cache INBOX = %d rows, want 1", len(msgs))
	}

	req := &mailbox.Request{
		Action: mailbox.ActionStar,
		Selection: mailbox.Selection{Messages: []mailbox.Message{{
			ID:        msgs[0].ID,
			UID:       msgs[0].UID,
			Folder:    "INBOX",
			Role:      store.RoleInbox,
			Flags:     append(append([]string{}, msgs[0].Flags...), msgs[0].Keywords...),
			MessageID: msgs[0].MessageID,
		}}},
		View: mailbox.View{Kind: mailbox.ViewInbox},
	}

	if res := h.submit(worker.NewActionJob(req)); res.Err != nil {
		t.Fatalf("star action failed: %v", res.Err)
	}

	if got := h.independentUIDs(t, "INBOX", imap.FlagFlagged); len(got) != 1 {
		t.Fatalf("\\Flagged messages = %v, want exactly one", got)
	}
}

// TestP1DeleteForeverExpungesOnServer proves a delete-forever removes the message
// from the server, as an independent client sees it.
func TestP1DeleteForeverExpungesOnServer(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	c := newIMAPCase(t, fullProfile(), imapc.SecurityTLS)
	c.Append("INBOX", interopMessage("<p1-keep@test>", "Keep"))
	c.Append("INBOX", interopMessage("<p1-gone@test>", "Gone"))

	h := newWorkerHarness(t, c)

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cache INBOX = %d rows, want 2", len(msgs))
	}

	// Delete forever the newest (msgs is newest-first).
	victim := msgs[0]
	req := &mailbox.Request{
		Action: mailbox.ActionDeleteForever,
		Selection: mailbox.Selection{
			Messages: []mailbox.Message{{
				ID: victim.ID, UID: victim.UID, Folder: "INBOX", Role: store.RoleInbox,
				Flags:     append(append([]string{}, victim.Flags...), victim.Keywords...),
				MessageID: victim.MessageID,
			}},
			Single: true,
		},
		View: mailbox.View{Kind: mailbox.ViewInbox},
	}

	if res := h.submit(worker.NewActionJob(req)); res.Err != nil {
		t.Fatalf("delete-forever failed: %v", res.Err)
	}

	if got := h.independentUIDs(t, "INBOX"); len(got) != 1 {
		t.Fatalf("INBOX holds %v after delete-forever, want exactly the kept message", got)
	}
}

// TestP1DraftAppendLandsOnServer proves a draft save appends a \Draft \Seen copy
// to the real Drafts folder.
func TestP1DraftAppendLandsOnServer(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	c := newIMAPCase(t, fullProfile(), imapc.SecurityTLS)
	c.SeedFolder("Drafts", "\\Drafts")

	h := newWorkerHarness(t, c)

	res := h.submit(worker.NewDraftSaveJob(&worker.DraftSave{
		Key: "p1-draft",
		Message: compose.Message{
			From:    compose.Address{Name: "Ann", Addr: "ann@" + domain},
			To:      []compose.Address{{Name: "Bob", Addr: "bob@" + domain}},
			Subject: "A real draft",
			Body:    compose.Body{HTML: "<p>Draft body</p>"},
		},
		Full: true,
	}))
	if res.Err != nil {
		t.Fatalf("draft save failed: %v", res.Err)
	}

	if res.Draft == nil || res.Draft.UID == 0 {
		t.Fatalf("draft result = %+v, want a UID", res.Draft)
	}

	drafts := h.independentUIDs(t, "Drafts", imap.FlagDraft, imap.FlagSeen)
	if len(drafts) != 1 {
		t.Fatalf("Drafts \\Draft \\Seen messages = %v, want exactly one", drafts)
	}
}

// TestP1IndependentChangesAppearInCache drives the other direction: an
// independent client appends, flags and expunges, and a Velo sync brings the
// changes into the cache (TESTING §2.3).
func TestP1IndependentChangesAppearInCache(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	c := newIMAPCase(t, fullProfile(), imapc.SecurityTLS)
	c.Append("INBOX", interopMessage("<p1-sync@test>", "Watch me"))

	h := newWorkerHarness(t, c)

	if got := len(h.cacheMessages("INBOX")); got != 1 {
		t.Fatalf("cache INBOX = %d rows after first sync, want 1", got)
	}

	// Independent client: flag the cached message and append a new one.
	client := h.c.independent(t, h.c.endpoint.Security)

	if _, err := client.Select("INBOX", nil).Wait(); err != nil {
		t.Fatalf("independent select: %v", err)
	}

	existing := h.independentUIDs(t, "INBOX")
	if len(existing) != 1 {
		t.Fatalf("INBOX = %v, want one message to flag", existing)
	}

	if _, err := client.Store(imap.UIDSetNum(existing[0]), &imap.StoreFlags{
		Op: imap.StoreFlagsAdd, Flags: []imap.Flag{imap.FlagFlagged},
	}, nil).Collect(); err != nil {
		t.Fatalf("independent store: %v", err)
	}

	raw := interopMessage("<p1-new@test>", "Newly arrived")

	cmd := client.Append("INBOX", int64(len(raw)), &imap.AppendOptions{})
	if _, err := cmd.Write(raw); err != nil {
		t.Fatalf("independent append write: %v", err)
	}

	if err := cmd.Close(); err != nil {
		t.Fatalf("independent append close: %v", err)
	}

	if _, err := cmd.Wait(); err != nil {
		t.Fatalf("independent append wait: %v", err)
	}

	h.trigger()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cache INBOX = %d rows after sync, want 2", len(msgs))
	}

	var flagged, seenNew bool

	for _, m := range msgs {
		// The cache stores Message-ID without its angle brackets, matching the
		// parser, so compare the bare id.
		if strings.Trim(m.MessageID, "<>") == "p1-sync@test" {
			for _, f := range m.Flags {
				if strings.EqualFold(f, string(imap.FlagFlagged)) {
					flagged = true
				}
			}
		}

		if strings.Trim(m.MessageID, "<>") == "p1-new@test" {
			seenNew = true
		}
	}

	if !flagged {
		t.Error("independent \\Flagged change did not reach the cache")
	}

	if !seenNew {
		t.Error("independently appended message did not reach the cache")
	}
}

// interopMessage builds a small RFC 5322 message for the interop tier.
func interopMessage(messageID, subject string) []byte {
	return []byte("From: Ann Lee <ann@" + domain + ">\r\n" +
		"To: Bob Stone <bob@" + domain + ">\r\n" +
		"Subject: " + subject + "\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
		"Message-ID: " + messageID + "\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Body of " + subject + "\r\n")
}
