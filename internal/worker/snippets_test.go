package worker

import (
	"context"
	"slices"
	"strconv"
	"strings"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
	"velo/internal/store"
)

// fetchSpy records what every FETCH asked for and can fail one.
type fetchSpy struct {
	inner   imapc.Opener
	fetches []imapc.FetchOptions
	fail    func(imapc.UIDSet, *imapc.FetchOptions) error
}

func (s *fetchSpy) Open(ctx context.Context, cfg imapc.Config) (imapc.Session, error) {
	sess, err := s.inner.Open(ctx, cfg)
	if err != nil {
		return nil, err
	}

	return &spySession{Session: sess, spy: s}, nil
}

// prefixLimits lists the lengths asked for, in order.
func (s *fetchSpy) prefixLimits() []int64 {
	var out []int64

	for _, f := range s.fetches {
		if f.PrefixBytes > 0 {
			out = append(out, f.PrefixBytes)
		}
	}

	return out
}

type spySession struct {
	imapc.Session
	spy *fetchSpy
}

func (s *spySession) Fetch(ctx context.Context, uids imapc.UIDSet, opts *imapc.FetchOptions) ([]imapc.Message, error) {
	s.spy.fetches = append(s.spy.fetches, *opts)

	if s.spy.fail != nil {
		if err := s.spy.fail(uids, opts); err != nil {
			return nil, err
		}
	}

	return s.Session.Fetch(ctx, uids, opts)
}

// snippetRig is a synced worker whose "Lists" folder holds msgs without
// snippets: only the Inbox gets them during sync.
type snippetRig struct {
	h   *harness
	w   *worker
	spy *fetchSpy
	pub *fakePublisher
	ids []int64
}

func newSnippetRig(t *testing.T, msgs ...[]byte) *snippetRig {
	t.Helper()

	h := newHarness(t)
	h.mail.SeedFolder("Lists")

	for _, m := range msgs {
		h.mail.Append("Lists", m)
	}

	r := &snippetRig{h: h, w: mustWorker(t, h), spy: &fetchSpy{inner: h.mail}, pub: &fakePublisher{}}

	if err := r.w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	r.w.pool = imapc.NewPool(r.spy, h.params().IMAP, userOf(h), "canary-password")
	t.Cleanup(func() { _ = r.w.pool.Close() })
	r.w.cfg.Publisher = r.pub

	cached := h.cacheMessages("Lists")
	slices.SortFunc(cached, func(a, b store.CachedMessage) int { return int(a.UID) - int(b.UID) })

	for _, m := range cached {
		r.ids = append(r.ids, m.ID)
	}

	h.mail.ResetCommands()

	return r
}

func userOf(h *harness) string {
	user, _ := h.mail.Credentials()

	return user
}

func (r *snippetRig) fill(ids ...int64) {
	r.w.queueSnippets(ids)

	for r.w.runNextSnippets() {
	}
}

// snippets returns the folder's snippets in UID order.
func (r *snippetRig) snippets() []string {
	cached := r.h.cacheMessages("Lists")
	slices.SortFunc(cached, func(a, b store.CachedMessage) int { return int(a.UID) - int(b.UID) })

	out := make([]string, 0, len(cached))
	for _, m := range cached {
		out = append(out, m.Snippet)
	}

	return out
}

func mimeMessage(id, contentType, encoding, body string) []byte {
	return []byte("From: Ann <ann@example.test>\r\nSubject: " + id + "\r\n" +
		"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\nMessage-ID: <" + id + "@test>\r\nMIME-Version: 1.0\r\n" +
		"Content-Type: " + contentType + "\r\nContent-Transfer-Encoding: " + encoding + "\r\n\r\n" + body + "\r\n")
}

func TestSnippetsAreReadFromPrefixesWithoutStoringOrReading(t *testing.T) {
	t.Parallel()

	styled := "<style>" + strings.Repeat(".a{color:red}\n", 400) + "</style><p>After the styles</p>"
	r := newSnippetRig(t,
		rawMessage("<s1@test>", "plain", "", ""),
		mimeMessage("s2", "text/html; charset=utf-8", "7bit", styled),
		mimeMessage("s3", "text/plain; charset=iso-8859-1", "base64", "Y2Fm6Q=="),
		mimeMessage("s4", "image/png", "base64", "iVBORw0KGgo="),
		mimeMessage("s5", "multipart/alternative; boundary=A", "7bit",
			"--A\r\nContent-Type: text/plain\r\n\r\n \r\n--A\r\nContent-Type: text/html\r\n\r\n<b>only html speaks</b>\r\n--A--"),
	)

	r.fill(r.ids...)

	want := []string{"Body of plain", "After the styles", "café", "", "only html speaks"}
	if got := r.snippets(); !slices.Equal(got, want) {
		t.Fatalf("snippets = %q, want %q", got, want)
	}

	if limits := r.spy.prefixLimits(); !slices.Contains(limits, snippetRetryBytes) ||
		slices.Max(limits) > snippetRetryBytes {
		t.Errorf("prefix lengths = %v, want a retry and nothing longer", limits)
	}

	for _, f := range r.spy.fetches {
		if f.Body || len(f.Part) > 0 {
			t.Errorf("fetched a whole body: %+v", f)
		}
	}

	for _, m := range r.h.cacheMessages("Lists") {
		if m.BodyState != "none" || slices.Contains(m.Flags, "\\Seen") {
			t.Errorf("message %d: body_state %q flags %v", m.UID, m.BodyState, m.Flags)
		}
	}

	changed := r.pub.byName(events.NameChanged)
	if len(changed) != 1 {
		t.Fatalf("changed events = %d, want one for the batch", len(changed))
	}

	if ch, ok := changed[0].Data.(events.Changed); !ok || len(ch.Folders) != 1 || len(ch.Threads) != 4 {
		t.Errorf("changed = %+v, want the folder and four threads", changed[0].Data)
	}

	// The message with no text is remembered, so asking again costs nothing.
	r.h.mail.ResetCommands()
	r.fill(r.ids...)

	if cmds := r.h.mail.Commands(); len(cmds) != 0 {
		t.Errorf("second request issued %v", cmds)
	}

	if n := len(r.pub.byName(events.NameChanged)); n != 1 {
		t.Errorf("changed events = %d after a request that found nothing", n)
	}
}

func TestPrefetchedBodiesFillSnippetsAndAnnounceOnce(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t,
		rawMessage("<b1@test>", "one", "", ""),
		rawMessage("<b2@test>", "two", "", ""),
	)

	r.w.queuePrefetch(r.ids)

	for r.w.runNextPrefetch() {
	}

	want := []string{"Body of one", "Body of two"}
	if got := r.snippets(); !slices.Equal(got, want) {
		t.Fatalf("snippets = %q, want %q", got, want)
	}

	if limits := r.spy.prefixLimits(); len(limits) != 0 {
		t.Errorf("prefix fetches = %v, want none", limits)
	}

	if n := len(r.pub.byName(events.NameChanged)); n != 1 {
		t.Errorf("changed events = %d, want one for the whole queue", n)
	}
}

func TestSnippetComesFromACachedBodyWithoutTheServer(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t, rawMessage("<c1@test>", "cached", "", ""))

	if err := r.w.cache.PutRawMessage(t.Context(), r.ids[0], rawMessage("<c1@test>", "cached", "", "")); err != nil {
		t.Fatalf("PutRawMessage: %v", err)
	}

	r.fill(r.ids...)

	if got := r.snippets(); got[0] != "Body of cached" {
		t.Fatalf("snippet = %q", got[0])
	}

	if cmds := r.h.mail.Commands(); len(cmds) != 0 {
		t.Errorf("commands = %v, want none", cmds)
	}
}

func TestSnippetFetchIgnoresAFolderUnderANewUIDValidity(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t, rawMessage("<v1@test>", "old", "", ""))

	r.h.mail.DeleteFolder("Lists")
	r.h.mail.SeedFolder("Lists")
	r.h.mail.Append("Lists", rawMessage("<v2@test>", "another message", "", ""))

	r.fill(r.ids...)

	if got := r.snippets(); got[0] != "" {
		t.Fatalf("snippet = %q, want none: the UID names another message now", got[0])
	}
}

func TestSnippetFetchFailureIsRetriedOnTheNextRequest(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t, rawMessage("<f1@test>", "flaky", "", ""))

	r.h.mail.ScriptDisconnect()
	r.fill(r.ids...)

	if got := r.snippets(); got[0] != "" || len(r.w.snippetPending) != 0 {
		t.Fatalf("after a disconnect: snippet %q, %d pending", got[0], len(r.w.snippetPending))
	}

	r.fill(r.ids...)

	if got := r.snippets(); got[0] != "Body of flaky" {
		t.Fatalf("snippet = %q", got[0])
	}
}

func TestSnippetFetchIsolatesAMalformedStructure(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t,
		rawMessage("<m1@test>", "one", "", ""),
		rawMessage("<m2@test>", "two", "", ""),
		rawMessage("<m3@test>", "three", "", ""),
	)

	r.spy.fail = func(uids imapc.UIDSet, opts *imapc.FetchOptions) error {
		if opts.BodyStructure && uids.Contains(2) {
			return imapc.ErrMalformedResponse
		}

		return nil
	}

	r.fill(r.ids...)

	want := []string{"Body of one", "", "Body of three"}
	if got := r.snippets(); !slices.Equal(got, want) {
		t.Fatalf("snippets = %q, want %q", got, want)
	}
}

// A server whose every BODYSTRUCTURE is unreadable must not be reconnected to
// once per message.
func TestSnippetFetchGivesUpOnMalformedStructures(t *testing.T) {
	t.Parallel()

	const count = 12

	msgs := make([][]byte, count)
	for i := range msgs {
		msgs[i] = rawMessage("<bad"+strconv.Itoa(i)+"@test>", "bad", "", "")
	}

	r := newSnippetRig(t, msgs...)

	failed := 0
	r.spy.fail = func(_ imapc.UIDSet, opts *imapc.FetchOptions) error {
		if opts.BodyStructure {
			failed++

			return imapc.ErrMalformedResponse
		}

		return nil
	}

	// A small budget: unbounded, 12 bad messages cost a fetch for every halving.
	r.w.queueSnippets(r.ids)
	r.w.snippetFailures = 2

	for r.w.runNextSnippets() {
	}

	// Two from the budget, then one for the other half and the other chunk.
	if failed > 4 {
		t.Errorf("failed fetches = %d for %d messages", failed, count)
	}

	before := failed
	r.fill(r.ids...)

	if failed != before {
		t.Errorf("asked again for messages already given up on: %d more", failed-before)
	}
}

// Two unreadable messages in a page must not cost the others their snippets.
func TestSnippetFetchSparesHealthyMessagesAroundTwoBadOnes(t *testing.T) {
	t.Parallel()

	const count = 20

	msgs := make([][]byte, count)
	for i := range msgs {
		msgs[i] = rawMessage("<m"+strconv.Itoa(i)+"@test>", "mixed", "", "")
	}

	r := newSnippetRig(t, msgs...)
	r.spy.fail = func(uids imapc.UIDSet, opts *imapc.FetchOptions) error {
		if opts.BodyStructure && (uids.Contains(3) || uids.Contains(8)) {
			return imapc.ErrMalformedResponse
		}

		return nil
	}

	r.fill(r.ids...)

	for i, got := range r.snippets() {
		if bad := i == 2 || i == 7; bad != (got == "") {
			t.Errorf("uid %d snippet = %q", i+1, got)
		}
	}

	if n := len(r.pub.byName(events.NameChanged)); n != 1 {
		t.Errorf("changed events = %d, want one for the whole page", n)
	}
}

// Skipping the last queued prefetch still announces the snippets saved so far.
func TestSkippedPrefetchStillAnnouncesSnippets(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t,
		rawMessage("<b1@test>", "one", "", ""),
		rawMessage("<b2@test>", "two", "", ""),
	)

	r.w.queuePrefetch(r.ids)

	if !r.w.runNextPrefetch() {
		t.Fatal("nothing prefetched")
	}

	// The other one is opened before its turn, so the queue skips it.
	if res := r.w.fetchBody(t.Context(), r.ids[1]); res.Err != nil {
		t.Fatalf("open: %v", res.Err)
	}

	for r.w.runNextPrefetch() {
	}

	if n := len(r.pub.byName(events.NameChanged)); n != 1 {
		t.Errorf("changed events = %d, want one", n)
	}
}

func TestFirstSyncAnnouncesInboxSnippetsBeforeOtherFolders(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Lists")
	h.mail.Append("INBOX", rawMessage("<i1@test>", "first", "", ""))
	h.mail.Append("Lists", rawMessage("<l1@test>", "later", "", ""))

	w := mustWorker(t, h)

	var (
		seen             bool
		inbox            []store.CachedMessage
		otherFolderCount int
	)

	w.cfg.Publisher = &fakePublisher{onPublish: func(ev events.Event) {
		if ev.Name == events.NameChanged && !seen {
			seen = true
			inbox = h.cacheMessages("INBOX")
			otherFolderCount = len(h.cacheMessages("Lists"))
		}
	}}

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	if len(inbox) != 1 || inbox[0].Snippet != "Body of first" || otherFolderCount != 0 {
		t.Fatalf("at the first hint: inbox %+v, %d messages elsewhere", inbox, otherFolderCount)
	}

	if slices.Contains(inbox[0].Flags, "\\Seen") || inbox[0].BodyState != "none" {
		t.Errorf("first sync read or cached the message: %+v", inbox[0])
	}
}

// A sync pass runs queued work between its commands. A snippet fetch holds the
// foreground lane, so it must not run that work from inside itself.
func TestSnippetFetchDuringSyncLeavesUserJobsForLater(t *testing.T) {
	t.Parallel()

	r := newSnippetRig(t, rawMessage("<y1@test>", "one", "", ""))

	r.w.syncCheckpoint = func() { t.Error("yielded while holding the foreground lane") }
	r.w.jobs <- NewSnippetJob(nil)

	r.fill(r.ids...)

	if got := r.snippets(); got[0] != "Body of one" {
		t.Fatalf("snippet = %q", got[0])
	}
}

func TestSnippetJobRunsInTheLoop(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("Lists")
	h.mail.Append("Lists", rawMessage("<j1@test>", "job", "", ""))

	pub := &fakePublisher{}
	h.mgr.cfg.Publisher = pub
	h.start()

	msgs := h.cacheMessages("Lists")
	if len(msgs) != 1 || msgs[0].Snippet != "" {
		t.Fatalf("after sync: %+v, want one message without a snippet", msgs)
	}

	job := NewSnippetJob([]int64{msgs[0].ID})
	if err := h.mgr.Enqueue(t.Context(), h.userID, job, func(context.Context) error { return nil }); err != nil {
		t.Fatalf("Enqueue: %v", err)
	}

	h.settle()

	if got := h.cacheMessages("Lists")[0].Snippet; got != "Body of job" {
		t.Fatalf("snippet = %q", got)
	}
}
