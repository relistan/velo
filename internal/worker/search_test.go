package worker

import (
	"context"
	"errors"
	"strconv"
	"strings"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/search"
	"velo/internal/store"
)

// This file drives 029's server pass over the unit-tier fake mail server (plan
// §5): a hit the cache never saw is ingested and threaded, its text makes a
// local query match, `search_more` carries the query as typed, a refused plan
// runs no pass, a refused folder is skipped, a transport failure ends the pass,
// and a duplicate submission is coalesced.

// runSearchPass executes one search job directly over the harness's worker, so
// the test controls the pool and needs no loop.
func (h *harness) runSearchPass(query string) JobResult {
	h.t.Helper()

	w := mustWorker(h.t, h)
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	return w.executeJob(context.Background(), NewSearchJob(query))
}

// localMatches runs the local half of a query against the caller's cache and
// returns the matching thread keys.
func (h *harness) localMatches(query string, view store.View) []string {
	h.t.Helper()

	q := search.Parse(query, search.Options{Now: h.clock.Now()})
	clause := q.SQL()

	view.Kind = store.ViewSearch
	view.Search = &store.SearchPredicate{SQL: clause.SQL, Args: clause.Args}
	view.LiftJunkTrash = q.LiftsJunkTrash()

	var keys []string

	h.readCache(func(c *store.Cache) {
		page, err := c.ListThreads(context.Background(), view, 1, 50)
		if err != nil {
			h.t.Fatalf("ListThreads(search): %v", err)
		}

		for _, row := range page.Items {
			keys = append(keys, row.Key)
		}
	})

	return keys
}

// TestSearchPassIngestsUnknownHit proves a pass ingests a hit the cache never
// saw, threads it, stores its text, and a following local search finds it (029
// plan §5).
func TestSearchPassIngestsUnknownHit(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// One message the sync caches, one only the pass can find.
	h.mail.Append("INBOX", rawMessage("<known@test>", "Known message", "", ""))
	h.mail.Append("INBOX", rawMessage("<hidden@test>", "Hidden quokka report", "", ""))

	// Start with the sync off the way, so the hit is genuinely uncached: drive
	// a worker whose window cannot see the mailbox yet by syncing only the
	// newer message via a tiny window.
	h.start()

	if got := len(h.cacheMessages("INBOX")); got != 2 {
		t.Fatalf("cached %d messages, want 2 after sync", got)
	}

	// Remove the hit's cache row so the pass sees the server-side hit as one the
	// cache has not seen (the production case: mail older than body_days).
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			h.t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if strings.Contains(m.Subject, "Hidden") {
				if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
					h.t.Fatalf("DeleteMessage: %v", derr)
				}
			}
		}
	})

	if got := len(h.cacheMessages("INBOX")); got != 1 {
		t.Fatalf("cached %d messages, want 1 after removing the hit", got)
	}

	res := h.runSearchPass("quokka")
	if res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d messages after the pass, want 2", len(msgs))
	}

	// The hit's text is stored, so the local query matches it now.
	keys := h.localMatches("quokka", store.View{})
	if len(keys) != 1 {
		t.Fatalf("local search matched %d conversations, want 1 (%v)", len(keys), keys)
	}

	// And the hit is threaded, not duplicated: the two messages have distinct
	// Message-IDs and subjects, so they are two conversations, not three rows of
	// one duplicated hit.
	if n := h.ftsMatches("quokka"); n != 1 {
		t.Errorf("fts matches for the hit's text = %d, want 1", n)
	}
}

// TestSearchPassThreadsHitIntoExistingConversation proves a hit that belongs to a
// cached conversation joins it rather than starting a new one (plan §1).
func TestSearchPassThreadsHitIntoExistingConversation(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// The reply is cached by sync; the parent arrives later through the pass.
	h.mail.Append("INBOX", rawMessage("<reply@test>", "Re: Budget", "<parent@test>", "<parent@test>"))
	h.start()

	h.mail.Append("INBOX", rawMessage("<parent@test>", "Budget", "", ""))

	// The parent is already on the server, so the pass sees it as unknown only
	// when the cache lacks it; Appending after the sync leaves exactly that.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			h.t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if m.MessageID == "parent@test" {
				if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
					h.t.Fatalf("DeleteMessage: %v", derr)
				}
			}
		}
	})

	before := h.cacheMessages("INBOX")

	var parentThread int64

	if len(before) > 0 && before[0].ThreadID != nil {
		parentThread = *before[0].ThreadID
	}

	res := h.runSearchPass("budget")
	if res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d messages, want 2", len(msgs))
	}

	for _, m := range msgs {
		if m.ThreadID == nil {
			t.Fatalf("message %s was not threaded", m.MessageID)
		}

		if parentThread != 0 && *m.ThreadID != parentThread {
			t.Errorf("message %s joined thread %d, want the existing %d",
				m.MessageID, *m.ThreadID, parentThread)
		}
	}
}

// TestSearchPassPublishesSearchMore proves a pass that finishes its scope after
// merging hits publishes `search_more` with the query as typed and merged true
// (plan §2.6). The hit is appended after the sync, so the pass genuinely does
// work; a pass with nothing to merge says merged false (029 review B9,
// TestSearchPassNoOpDoesNotAskForRefetch).
func TestSearchPassPublishesSearchMore(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<s@test>", "Anything", "", ""))
	h.start()

	// Appended after the sync, so the pass sees it as a hit the cache has not
	// seen and has work to do.
	h.mail.Append("INBOX", bodyWordMessage("<more@test>", "Report", "exact phrase quokka"))

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	typed := `"exact phrase" quokka`

	res := w.executeJob(context.Background(), NewSearchJob(typed))
	if res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	got := pub.byName(events.NameSearchMore)
	if len(got) != 1 {
		t.Fatalf("search_more events = %d, want 1", len(got))
	}

	more, ok := got[0].Data.(events.SearchMore)
	if !ok {
		t.Fatalf("search_more payload = %T, want events.SearchMore", got[0].Data)
	}

	if more.Query != typed {
		t.Errorf("search_more query = %q, want the query as typed %q", more.Query, typed)
	}

	if !more.Merged {
		t.Error("search_more merged = false, want true for a pass that merged a hit")
	}
}

// TestSearchPassSkipsRefusedPlan proves a query with no sound server plan runs no
// pass (028's ServerPass false), so cached results stand alone.
func TestSearchPassSkipsRefusedPlan(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<s@test>", "Anything", "", ""))
	h.start()

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub

	// has:attachment OR text is refused by the IMAP translator, and a query of
	// only flags has no text term, so neither runs a pass.
	for _, query := range []string{"has:attachment OR quokka", "is:unread"} {
		res := w.executeJob(context.Background(), NewSearchJob(query))
		if res.Err != nil {
			t.Fatalf("%q: search pass error = %v", query, res.Err)
		}
	}

	if n := len(pub.byName(events.NameSearchMore)); n != 0 {
		t.Errorf("search_more events = %d, want 0 for refused plans", n)
	}
}

// TestSearchPassSkipsRefusedFolder proves one folder the server refuses to SELECT
// is skipped while the rest of the pass runs (plan §3).
func TestSearchPassSkipsRefusedFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Archive", "\\Archive")
	h.mail.Append("INBOX", rawMessage("<a@test>", "quokka inbox", "", ""))
	h.mail.Append("Archive", rawMessage("<b@test>", "quokka archive", "", ""))
	h.start()

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub

	// Refuse Archive's SELECT: the INBOX hit still lands, and the pass finishes.
	inner := openSession(t, h)
	w.pool = imapc.NewPool(&refusingSelectOpener{inner: inner, refuse: "Archive"},
		h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	// Drop the cached hits so both are unknown to the pass.
	h.readCache(func(c *store.Cache) {
		for _, name := range []string{"INBOX", "Archive"} {
			msgs, err := c.Messages(context.Background(), folderIDOf(h, c, name))
			if err != nil {
				h.t.Fatalf("Messages: %v", err)
			}

			for _, m := range msgs {
				if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
					h.t.Fatalf("DeleteMessage: %v", derr)
				}
			}
		}
	})

	res := w.executeJob(context.Background(), NewSearchJob("quokka"))
	if res.Err != nil {
		t.Fatalf("search pass error = %v, want a skipped folder, not a failure", res.Err)
	}

	if n := len(pub.byName(events.NameSearchMore)); n != 1 {
		t.Errorf("search_more events = %d, want 1 even with a skipped folder", n)
	}

	if got := len(h.cacheMessages("INBOX")); got != 1 {
		t.Errorf("INBOX cached %d after the pass, want the hit", got)
	}

	if got := len(h.cacheMessages("Archive")); got != 0 {
		t.Errorf("Archive cached %d after a refused SELECT, want 0", got)
	}
}

// TestSearchPassTransportFailureEndsPass proves a transport failure stops the
// pass without publishing `search_more`, so the client's notice drops (plan §3).
func TestSearchPassTransportFailureEndsPass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<t@test>", "quokka", "", ""))
	h.start()

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(&failingSearchOpener{inner: openSession(t, h)},
		h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	res := w.executeJob(context.Background(), NewSearchJob("quokka"))
	if res.Err == nil {
		t.Fatal("search pass = nil, want the transport failure surfaced")
	}

	if n := len(pub.byName(events.NameSearchMore)); n != 0 {
		t.Errorf("search_more events = %d, want 0 after a transport failure", n)
	}
}

// TestDrainJobsCoalescesDuplicateSearch proves a burst of identical search jobs
// runs one pass (plan §5): the others are answered without a second UID SEARCH.
func TestDrainJobsCoalescesDuplicateSearch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<c@test>", "quokka", "", ""))
	h.start()

	w := mustWorker(t, h)
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	jobs := []*Job{NewSearchJob("quokka"), NewSearchJob("quokka"), NewSearchJob("quokka")}

	for _, j := range jobs {
		if !w.enqueue(j) {
			t.Fatal("enqueue = false")
		}
	}

	w.drainJobs()

	for i, j := range jobs {
		select {
		case res := <-j.result:
			if res.Err != nil {
				t.Errorf("job %d error = %v", i, res.Err)
			}
		default:
			t.Fatalf("job %d has no reply", i)
		}
	}

	// The coalesced jobs still answered, and the fake saw one SEARCH.
	searches := 0

	for _, cmd := range h.mail.Commands() {
		if strings.Contains(strings.ToUpper(cmd), "SEARCH") {
			searches++
		}
	}

	if searches != 1 {
		t.Errorf("SEARCH commands = %d, want 1 for a coalesced burst", searches)
	}
}

// failingSearchOpener hands out a session whose SEARCH fails with a transport
// error.
type failingSearchOpener struct {
	inner imapc.Session
}

// Open returns the failing wrapper.
func (o *failingSearchOpener) Open(context.Context, imapc.Config) (imapc.Session, error) {
	return &failingSearchSession{Session: o.inner}, nil
}

// failingSearchSession fails SEARCH.
type failingSearchSession struct {
	imapc.Session
}

// Search returns a transport-class failure.
func (s *failingSearchSession) Search(context.Context, *imapc.SearchCriteria) (imapc.UIDSet, error) {
	return nil, errors.New("worker: transport test failure")
}

// folderIDOf returns a folder's row id by name.
func folderIDOf(h *harness, c *store.Cache, name string) int64 {
	folders, err := c.Folders(context.Background())
	if err != nil {
		h.t.Fatalf("Folders: %v", err)
	}

	for _, f := range folders {
		if f.Name == name {
			return f.ID
		}
	}

	h.t.Fatalf("folder %q not cached", name)

	return 0
}

// attachmentOnlyMessage builds a message with an attachment and no text part, so
// its body yields no searchable text while its Subject still matches IMAP TEXT
// (029 review B1).
func attachmentOnlyMessage(messageID, subject string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=BOUND\r\n")
	b.WriteString("\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: application/pdf; name=\"report.pdf\"\r\n")
	b.WriteString("Content-Disposition: attachment; filename=\"report.pdf\"\r\n")
	b.WriteString("Content-Transfer-Encoding: base64\r\n")
	b.WriteString("\r\n")
	b.WriteString("JVBERi0xLjQK\r\n")
	b.WriteString("--BOUND--\r\n")

	return []byte(b.String())
}

// TestSearchPassHitCapCountsTextlessHits proves a hit with no text part still
// spends the per-pass hit cap, so a run of attachment-only hits matched by their
// Subject cannot be ingested without bound (029 review B1). The subject the query
// names is in the header, which IMAP TEXT matches even though the body yields no
// text.
func TestSearchPassHitCapCountsTextlessHits(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// Three text-less hits seeded so the folder is cached by the initial sync,
	// then their cache rows removed so the pass sees each as one the cache has
	// never seen (the production case).
	const seeded = 3

	for i := range seeded {
		h.mail.Append("INBOX", attachmentOnlyMessage(
			"quokka"+strconv.Itoa(i)+"@test", "Quokka attachment "+strconv.Itoa(i)))
	}

	h.start()

	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			h.t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
				h.t.Fatalf("DeleteMessage: %v", derr)
			}
		}
	})

	if got := len(h.cacheMessages("INBOX")); got != 0 {
		t.Fatalf("cached %d after removing the hits, want 0", got)
	}

	// A hit cap of two: the pass must stop at two even though every hit is
	// text-less.
	w := mustWorker(t, h)
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.searchHits = 2

	res := w.executeJob(context.Background(), NewSearchJob("quokka"))
	if res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	got := len(h.cacheMessages("INBOX"))
	if got != 2 {
		t.Fatalf("cached %d text-less hits, want exactly the cap (2)", got)
	}
}

// TestSearchPassFetchesTextForCachedHeaderHit proves a hit the sync already
// cached as a header (body_state none, no bodies row) whose *body* holds the only
// match still gets its text stored, so the local query finds it after one pass
// (029 review B3). This is the common real case: sync caches headers only.
func TestSearchPassFetchesTextForCachedHeaderHit(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// One message whose header does not contain the query word but whose body
	// does, plus one that does not match at all.
	h.mail.Append("INBOX", bodyWordMessage("<bodyhit@test>", "Weekly report", "zanzibar"))
	h.mail.Append("INBOX", rawMessage("<other@test>", "Something else", "", ""))

	// Sync caches both headers (body_state none).
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 2 {
		t.Fatalf("cached %d messages, want 2 after sync", len(msgs))
	}

	for _, m := range msgs {
		if m.BodyState != store.BodyStateNone {
			t.Fatalf("message %s body_state = %q, want none (headers only)", m.MessageID, m.BodyState)
		}
	}

	// Before the pass the local query matches nothing: no body text is cached.
	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 0 {
		t.Fatalf("local search matched %d before the pass, want 0", len(keys))
	}

	res := h.runSearchPass("zanzibar")
	if res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	// The cached hit's text is now stored, so the local query finds it.
	keys := h.localMatches("zanzibar", store.View{})
	if len(keys) != 1 {
		t.Fatalf("local search matched %d conversations after the pass, want 1 (%v)", len(keys), keys)
	}

	// The row is the same one, not re-ingested: still two cached messages.
	if n := len(h.cacheMessages("INBOX")); n != 2 {
		t.Errorf("cached %d messages after the pass, want 2 (no duplicate)", n)
	}
}

// bodyWordMessage builds a message whose Subject lacks word but whose body has it,
// so only a body-aware search can find it.
func bodyWordMessage(messageID, subject, word string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("The body mentions " + word + " once.\r\n")

	return []byte(b.String())
}

// TestSearchPassTextBudgetLeavesHitForNextPass proves a hit whose text does not
// fit the pass's remaining text budget is not ingested headers-only, so a later
// pass (with a fresh budget) still finds it (029 review B4). The hits are made
// genuinely unknown to the cache so this isolates the budget bug from B3.
func TestSearchPassTextBudgetLeavesHitForNextPass(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// Two messages whose bodies match: the first spends the budget, the second
	// does not fit, so it is left for a later pass.
	for i := range 2 {
		h.mail.Append("INBOX", bodyWordMessage(
			"zebra"+strconv.Itoa(i)+"@test", "Report "+strconv.Itoa(i), "zebra"))
	}

	h.start()

	// Remove the hits' cache rows so the pass sees each as unknown (the review's
	// reproduction), isolating B4 from B3.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			h.t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
				h.t.Fatalf("DeleteMessage: %v", derr)
			}
		}
	})

	// Shrink the pass text budget to a single small body so it stops after one.
	w := mustWorker(t, h)
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.searchTextBytes = len("The body mentions zebra once.")

	if res := w.executeJob(context.Background(), NewSearchJob("zebra")); res.Err != nil {
		t.Fatalf("first pass error = %v", res.Err)
	}

	// One message got its text; the other is not stranded headers-only.
	if n := len(h.localMatches("zebra", store.View{})); n != 1 {
		t.Fatalf("after the first pass %d conversations match, want 1", n)
	}

	// A second pass with the full budget stores the rest: the stranded hit was
	// left unknown, so the pass revisits it. Reuse the worker (and its cache
	// handle) rather than paying for another open; only the budget changes.
	w.searchTextBytes = searchPassTextBytes

	if res := w.executeJob(context.Background(), NewSearchJob("zebra")); res.Err != nil {
		t.Fatalf("second pass error = %v", res.Err)
	}

	if n := len(h.localMatches("zebra", store.View{})); n != 2 {
		t.Fatalf("after the second pass %d conversations match, want 2 (no hit stranded)", n)
	}
}

// openCachedBody drives the real on-open body job for a cached message, so the
// row ends up exactly as opening a message leaves it (raw bytes cached,
// body_state full, no extracted text) — the shape 029 review B6 is about.
func (h *harness) openCachedBody(messageID int64) {
	h.t.Helper()

	res, err := h.mgr.Submit(context.Background(), h.userID, NewFetchBodyJob(messageID), func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		h.t.Fatalf("Submit(fetch body): %v", err)
	}

	if res.Err != nil {
		h.t.Fatalf("fetch body error = %v", res.Err)
	}
}

// TestSearchPassFindsOpenedMessageBody proves a message the user has opened is
// still searchable by its body text (029 review B6). An open caches the raw
// bytes but extracts no text, so before the fix the row was neither "unknown"
// nor "missing text" (body_state was full and it had a bodies row), and its body
// match was dropped for good while search_more claimed completeness.
func TestSearchPassFindsOpenedMessageBody(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	h.mail.Append("INBOX", bodyWordMessage("<opened@test>", "Quarterly report", "zanzibar"))
	h.start()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached %d messages, want 1 after sync", len(msgs))
	}

	// Open the message: the production path stores raw bytes, body_state full,
	// and leaves the extracted text unset.
	h.openCachedBody(msgs[0].ID)

	h.readCache(func(c *store.Cache) {
		m, err := c.Message(context.Background(), msgs[0].ID)
		if err != nil {
			t.Fatalf("Message: %v", err)
		}

		if m.BodyState != store.BodyStateFull {
			t.Fatalf("body_state after open = %q, want full", m.BodyState)
		}
	})

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 0 {
		t.Fatalf("local search matched %d before the pass, want 0 (raw bytes only)", len(keys))
	}

	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d after the pass, want the opened message", len(keys))
	}

	// A second pass finds it again and does not duplicate the row.
	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("second pass error = %v", res.Err)
	}

	if n := len(h.cacheMessages("INBOX")); n != 1 {
		t.Fatalf("cached %d messages after the second pass, want 1 (no duplicate)", n)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d after the second pass, want the opened message", len(keys))
	}

	// Evicting the body must not hide the message for good: the next pass
	// restores its text, because an evicted body is a target again.
	h.readCache(func(c *store.Cache) {
		if _, err := c.EvictBodies(context.Background(), 0); err != nil {
			t.Fatalf("EvictBodies: %v", err)
		}
	})

	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("pass after eviction error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("after eviction and a pass %d match, want the message restored", len(keys))
	}
}

// TestSearchPassFindsMatchPastFormerPerMessageCap proves a hit whose only match
// sits far past 64 KiB is still found (029 review B7). The old path truncated a
// hit's stored text to 64 KiB, so a term beyond the cut was dropped while the
// row still looked searched, hiding the hit forever.
func TestSearchPassFindsMatchPastFormerPerMessageCap(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// ~84 KiB of filler, then the only match, past any former per-message cap.
	body := strings.Repeat("filler ", 12000) + "zanzibar at the very end."
	h.mail.Append("INBOX", bodyWordMessage("<long@test>", "Weekly report", body))

	h.start()

	// Remove the hit's cache row so the pass treats it as unknown and fetches it.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
				t.Fatalf("DeleteMessage: %v", derr)
			}
		}
	})

	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d, want the long body's match (no truncation)", len(keys))
	}

	// The stored text must contain the term, not a prefix cut before it.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("cached %d messages, want 1", len(msgs))
		}

		b, ok, err := c.Body(context.Background(), msgs[0].ID)
		if err != nil || !ok {
			t.Fatalf("Body = %v/%v, want the stored text", ok, err)
		}

		if !strings.Contains(b.Text, "zanzibar") {
			t.Errorf("stored text (%d bytes) lost the matched term", len(b.Text))
		}
	})
}

// TestSearchPassStoresBodyBiggerThanPassBudget proves a single hit whose text
// exceeds a whole pass's text budget is still stored whole, so it can never be
// stranded behind a budget no later pass could fit (029 review B4/B7).
func TestSearchPassStoresBodyBiggerThanPassBudget(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", bodyWordMessage("<large@test>", "Report", "zanzibar"))

	h.start()

	w := mustWorker(t, h)
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	// A budget far smaller than the message's text.
	w.searchTextBytes = 4

	if res := w.executeJob(context.Background(), NewSearchJob("zanzibar")); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d, want the oversized body stored whole", len(keys))
	}
}

// noContentTypeMessage builds an RFC 5322 message with no Content-Type header,
// which RFC 2045 defines as text/plain. Its body holds the only match (029
// review B8).
func noContentTypeMessage(messageID, subject, body string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("\r\n")
	b.WriteString(body + "\r\n")

	return []byte(b.String())
}

// TestSearchPassFindsBodyMatchWithNoContentType proves a message with no
// Content-Type header is treated as text/plain (RFC 2045's default), so a match
// in its body is found after one pass rather than being dropped and marked
// checked forever (029 review B8).
func TestSearchPassFindsBodyMatchWithNoContentType(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	h.mail.Append("INBOX", noContentTypeMessage(
		"<nocontenttype@test>", "Weekly report", "The body mentions zanzibar once."))

	h.start()

	// Remove the hit's cache row so the pass fetches it as one the cache has not
	// seen (the production case).
	removeHitRows(h, "INBOX")

	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d after the pass, want the no-Content-Type body match", len(keys))
	}

	// A second pass must not change the answer (the hit is genuinely searched,
	// not merely retried into the same empty result).
	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("second pass error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d after the second pass, want 1", len(keys))
	}
}

// TestSearchPassFindsPlainPartBehindEmptyHTML proves a multipart/alternative whose
// plain part holds the match and whose HTML part is a bare/image-only template is
// still found after one pass (029 review B8). The old extractor preferred the
// HTML part unconditionally and converted it to "" when it carried no text,
// discarding the plain part's match and stamping the hit checked.
func TestSearchPassFindsPlainPartBehindEmptyHTML(t *testing.T) {
	t.Parallel()

	shapes := map[string]string{
		"empty body template": "<html><body></body></html>",
		"image only":          "<html><body><p><img src=\"logo.png\"></p></body></html>",
	}

	for name, html := range shapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.mail.SeedFolder("INBOX")
			h.mail.Append("INBOX", alternativeWithPlainMatch(
				"<alt@test>", "Transactional message", "zanzibar", html))

			h.start()
			removeHitRows(h, "INBOX")

			if res := h.runSearchPass("zanzibar"); res.Err != nil {
				t.Fatalf("search pass error = %v", res.Err)
			}

			if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
				t.Fatalf("local search matched %d, want the plain part's match", len(keys))
			}
		})
	}
}

// TestSearchPassFindsPlainPartBehindOrdinaryHTML proves a multipart/alternative
// whose plain part holds the only match and whose HTML part is ordinary prose
// *without* it is still found after one pass (029 review B10). The old extractor
// preferred any non-empty HTML alternative, so the plain part IMAP TEXT matched
// was discarded and the hit was stamped searched forever.
func TestSearchPassFindsPlainPartBehindOrdinaryHTML(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", alternativeWithPlainMatch(
		"<altprose@test>", "Your booking", "zanzibar",
		"<html><body><p>Please see the report attached.</p></body></html>"))

	h.start()
	removeHitRows(h, "INBOX")

	if res := h.runSearchPass("zanzibar"); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
		t.Fatalf("local search matched %d, want the plain part's match", len(keys))
	}

	// The hit is genuinely searched (its text is stored), not marked checked with
	// text that lacks the term, so no later pass needs to retry it.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("cached %d messages, want the hit", len(msgs))
		}

		missing, err := c.CachedMissingText(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("CachedMissingText: %v", err)
		}

		if _, retry := missing[msgs[0].UID]; retry {
			t.Errorf("hit listed as missing text (%v), want its text stored", missing)
		}

		b, ok, err := c.Body(context.Background(), msgs[0].ID)
		if err != nil || !ok {
			t.Fatalf("Body = %v/%v, want the stored text", ok, err)
		}

		if !strings.Contains(b.Text, "zanzibar") {
			t.Errorf("stored text lost the matched term: %q", b.Text)
		}

		// The snippet still comes from the part a reader sees, so the union does
		// not change what the row previews.
		if want := "Please see the report attached."; msgs[0].Snippet != want {
			t.Errorf("snippet = %q, want the preferred HTML part %q", msgs[0].Snippet, want)
		}
	})
}

// TestSearchPassFindsMatchInsideForwardedMessage proves a forward whose only
// match sits inside a message/rfc822 part is found after one pass (029 review
// B10). The old extractor indexed only text/plain and text/html parts, so a
// forward with an empty preamble yielded "" and was stamped checked.
func TestSearchPassFindsMatchInsideForwardedMessage(t *testing.T) {
	t.Parallel()

	shapes := map[string]struct {
		preamble    string
		disposition string
	}{
		"empty preamble":   {},
		"forwarded-marker": {preamble: "---------- Forwarded message ----------"},
		"forward-as-attachment": {
			preamble:    "---------- Forwarded message ----------",
			disposition: "Content-Disposition: attachment; filename=\"forwarded.eml\"\r\n",
		},
	}

	for name, shape := range shapes {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t)
			h.mail.SeedFolder("INBOX")
			h.mail.Append("INBOX", forwardedMessage(
				"<fwd@test>", "Fwd: shipment", shape.preamble, shape.disposition))

			h.start()
			removeHitRows(h, "INBOX")

			if res := h.runSearchPass("zanzibar"); res.Err != nil {
				t.Fatalf("search pass error = %v", res.Err)
			}

			if keys := h.localMatches("zanzibar", store.View{}); len(keys) != 1 {
				t.Fatalf("local search matched %d, want the forwarded message's match", len(keys))
			}

			h.readCache(func(c *store.Cache) {
				msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
				if err != nil {
					t.Fatalf("Messages: %v", err)
				}

				if len(msgs) != 1 {
					t.Fatalf("cached %d messages, want the forward", len(msgs))
				}

				missing, err := c.CachedMissingText(context.Background(), folderIDOf(h, c, "INBOX"))
				if err != nil {
					t.Fatalf("CachedMissingText: %v", err)
				}

				if _, retry := missing[msgs[0].UID]; retry {
					t.Errorf("forward listed as missing text (%v), want its text stored", missing)
				}
			})
		})
	}
}

// forwardedMessage builds a multipart/mixed forward: a text/plain preamble that
// may be empty or carry only the forwarded-message marker, and a
// message/rfc822 part whose own body holds the only match, so only an extractor
// that descends into the embedded message finds the term (029 review B10).
func forwardedMessage(messageID, subject, preamble, disposition string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=BOUND\r\n")
	b.WriteString("\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(preamble + "\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: message/rfc822\r\n")
	b.WriteString(disposition)
	b.WriteString("\r\n")
	b.WriteString("From: Carl Diaz <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: shipment\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("The forwarded body mentions zanzibar once.\r\n")
	b.WriteString("--BOUND--\r\n")

	return []byte(b.String())
}

// alternativeWithPlainMatch builds a multipart/alternative whose text/plain part
// holds word and whose text/html part is html, so only a fallback-aware extractor
// finds the term.
func alternativeWithPlainMatch(messageID, subject, word, html string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/alternative; boundary=BOUND\r\n")
	b.WriteString("\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString("The plain part mentions " + word + " once.\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: text/html; charset=utf-8\r\n")
	b.WriteString("\r\n")
	b.WriteString(html + "\r\n")
	b.WriteString("--BOUND--\r\n")

	return []byte(b.String())
}

// TestSearchPassAttachmentOnlyStaysChecked proves an attachment-only message (a
// message with genuinely no text part) is still marked checked, so the pass does
// not re-fetch it every run and B1's cap counting stays correct (029 review B8).
func TestSearchPassAttachmentOnlyStaysChecked(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", attachmentOnlyMessage("<att@test>", "Quokka attachment"))

	h.start()
	removeHitRows(h, "INBOX")

	if res := h.runSearchPass("quokka"); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	// The hit was ingested and marked checked (the bodies text is the empty-string
	// marker), so it is not a "missing text" target again.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("cached %d messages, want the attachment-only hit ingested", len(msgs))
		}

		missing, err := c.CachedMissingText(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("CachedMissingText: %v", err)
		}

		if _, reFetch := missing[msgs[0].UID]; reFetch {
			t.Errorf("attachment-only hit listed as missing text (%v), want it marked checked", missing)
		}
	})
}

// TestSearchPassHitCapDoesNotClaimCompleteness proves a pass that stops at the
// hit cap with hits still unprocessed does not publish `search_more`, because the
// scope is not finished and a completeness claim would lie to the SPA and, once
// 030 refetches on it, re-arm a pass that truncates again (029 review B9).
func TestSearchPassHitCapDoesNotClaimCompleteness(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// Four matching hits, capped at two: two are ingested, two are left, so the
	// scope is unfinished.
	for i := range 4 {
		h.mail.Append("INBOX", bodyWordMessage(
			"cap"+strconv.Itoa(i)+"@test", "Report "+strconv.Itoa(i), "zanzibar"))
	}

	h.start()
	removeHitRows(h, "INBOX")

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.searchHits = 2

	if res := w.executeJob(context.Background(), NewSearchJob("zanzibar")); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if n := len(pub.byName(events.NameSearchMore)); n != 0 {
		t.Errorf("search_more events = %d, want 0 for a hit-cap-truncated pass", n)
	}

	if got := len(h.cacheMessages("INBOX")); got != 2 {
		t.Fatalf("cached %d hits, want the cap (2) ingested", got)
	}
}

// TestSearchPassTextBudgetDoesNotClaimCompleteness proves a pass that stops when
// its text budget cannot fit the next hit does not publish `search_more` (029
// review B9).
func TestSearchPassTextBudgetDoesNotClaimCompleteness(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")

	// Three body hits, a budget for one: one is stored, two are left, so the scope
	// is unfinished.
	for i := range 3 {
		h.mail.Append("INBOX", bodyWordMessage(
			"tb"+strconv.Itoa(i)+"@test", "Report "+strconv.Itoa(i), "zebra"))
	}

	h.start()
	removeHitRows(h, "INBOX")

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")
	w.searchTextBytes = len("The body mentions zebra once.")

	if res := w.executeJob(context.Background(), NewSearchJob("zebra")); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	if n := len(pub.byName(events.NameSearchMore)); n != 0 {
		t.Errorf("search_more events = %d, want 0 for a text-budget-truncated pass", n)
	}
}

// TestSearchPassNoOpDoesNotAskForRefetch proves a pass with nothing left to merge
// still ends the notice but publishes `search_more` with merged false, so a 030
// refetch that submits another pass cannot re-arm a loop (029 review B9's third
// reproduction) and a repeated query does not hold the notice up.
func TestSearchPassNoOpDoesNotAskForRefetch(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", bodyWordMessage("<noop@test>", "Report", "zanzibar"))
	h.start()

	// The first pass does the work and publishes merged; subsequent passes have
	// nothing to merge and publish merged false.
	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	if res := w.executeJob(context.Background(), NewSearchJob("zanzibar")); res.Err != nil {
		t.Fatalf("first pass error = %v", res.Err)
	}

	if n := len(pub.byName(events.NameSearchMore)); n != 1 {
		t.Fatalf("first pass search_more = %d, want 1", n)
	}

	for i := range 3 {
		if res := w.executeJob(context.Background(), NewSearchJob("zanzibar")); res.Err != nil {
			t.Fatalf("repeat pass %d error = %v", i, res.Err)
		}
	}

	got := pub.byName(events.NameSearchMore)
	if len(got) != 4 {
		t.Fatalf("search_more events = %d after three no-op passes, want 4", len(got))
	}

	for i, ev := range got {
		more, ok := ev.Data.(events.SearchMore)
		if !ok {
			t.Fatalf("event %d payload = %T, want events.SearchMore", i, ev.Data)
		}

		if want := i == 0; more.Merged != want {
			t.Errorf("event %d merged = %v, want %v", i, more.Merged, want)
		}
	}
}

// removeHitRows deletes every cached message row of a folder, so the next pass
// sees the folder's server-side hits as unknown ones (the production case:
// mail the cache has not seen).
func removeHitRows(h *harness, folder string) {
	h.t.Helper()

	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, folder))
		if err != nil {
			h.t.Fatalf("Messages: %v", err)
		}

		for _, m := range msgs {
			if derr := c.DeleteMessage(context.Background(), m.ID); derr != nil {
				h.t.Fatalf("DeleteMessage: %v", derr)
			}
		}
	})
}

// TestSearchPassRetriesUnreadableTextPart proves a hit whose text part could not
// be decoded (an unrecognised transfer encoding) is left unsearched rather than
// marked checked, so a later pass with a working reader can still find it (029
// review B8). Marking it checked would hide a message the local query cannot see
// for good.
func TestSearchPassRetriesUnreadableTextPart(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", unreadableEncodingMessage("<weird@test>", "Quokka report"))

	h.start()
	removeHitRows(h, "INBOX")

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub
	w.pool = imapc.NewPool(h.mail, h.params().IMAP, "[REDACTED_EMAIL]", "canary-password")

	if res := w.executeJob(context.Background(), NewSearchJob("quokka")); res.Err != nil {
		t.Fatalf("search pass error = %v", res.Err)
	}

	// The hit stays a target, so the pass did not fully finish the scope and must
	// not claim completeness either.
	if n := len(pub.byName(events.NameSearchMore)); n != 0 {
		t.Errorf("search_more events = %d, want 0 for a pass with an unreadable hit", n)
	}

	// The hit is ingested (ID) but its text could not be decoded, so it must not
	// be stamped checked: CachedMissingText must still list it for a later pass.
	h.readCache(func(c *store.Cache) {
		msgs, err := c.Messages(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("Messages: %v", err)
		}

		if len(msgs) != 1 {
			t.Fatalf("cached %d messages, want the unreadable hit ingested", len(msgs))
		}

		missing, err := c.CachedMissingText(context.Background(), folderIDOf(h, c, "INBOX"))
		if err != nil {
			t.Fatalf("CachedMissingText: %v", err)
		}

		if _, retry := missing[msgs[0].UID]; !retry {
			t.Errorf("unreadable hit not listed as missing text (%v), want it retryable", missing)
		}
	})
}

// unreadableEncodingMessage builds a message whose body holds the match but whose
// text part uses an unknown transfer encoding, so the reader cannot decode it.
func unreadableEncodingMessage(messageID, subject string) []byte {
	var b strings.Builder

	b.WriteString("From: Ann Lee <[REDACTED_EMAIL]>\r\n")
	b.WriteString("To: Bob Stone <[REDACTED_EMAIL]>\r\n")
	b.WriteString("Subject: " + subject + "\r\n")
	b.WriteString("Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n")
	b.WriteString("Message-ID: " + messageID + "\r\n")
	b.WriteString("MIME-Version: 1.0\r\n")
	b.WriteString("Content-Type: multipart/mixed; boundary=BOUND\r\n")
	b.WriteString("\r\n")
	b.WriteString("--BOUND\r\n")
	b.WriteString("Content-Type: text/plain; charset=utf-8\r\n")
	b.WriteString("Content-Transfer-Encoding: x-weird\r\n")
	b.WriteString("\r\n")
	b.WriteString("The body mentions zanzibar once.\r\n")
	b.WriteString("--BOUND--\r\n")

	return []byte(b.String())
}
