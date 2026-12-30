package worker

import (
	"context"
	"errors"
	"sync"
	"testing"

	"velo/internal/events"
	"velo/internal/imapc"
)

// fakePublisher records every published event so a test can assert the worker's
// one-counts/one-changed-per-pass contract (020, plan §5). It never blocks.
type fakePublisher struct {
	mu     sync.Mutex
	events []published
	// notify, when set, receives a signal on every published event, so a test
	// can synchronise on a send's terminal event instead of polling (025).
	notify chan struct{}
	// onPublish, when set, runs on the publishing goroutine for every event.
	onPublish func(events.Event)
}

// published is one recorded (userID, event) pair.
type published struct {
	userID int64
	event  events.Event
}

func (f *fakePublisher) Publish(userID int64, ev events.Event) {
	f.mu.Lock()
	f.events = append(f.events, published{userID: userID, event: ev})
	f.mu.Unlock()

	if f.onPublish != nil {
		f.onPublish(ev)
	}

	if f.notify != nil {
		select {
		case f.notify <- struct{}{}:
		default:
		}
	}
}

// byName returns the recorded events carrying name.
func (f *fakePublisher) byName(name string) []events.Event {
	f.mu.Lock()
	defer f.mu.Unlock()

	var out []events.Event

	for _, p := range f.events {
		if p.event.Name == name {
			out = append(out, p.event)
		}
	}

	return out
}

// TestSyncPassPublishesCountsChangedAndSync proves a successful pass publishes
// exactly one counts and the changed hints with the expected keys, plus coarse
// sync progress during the first sync (020, plan §5).
func TestSyncPassPublishesCountsChangedAndSync(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<p1@test>", "Hello", "", ""))

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub

	sess := openSession(t, h)

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("syncPass: %v", err)
	}

	counts := pub.byName(events.NameCounts)
	if len(counts) != 1 {
		t.Fatalf("counts events = %d, want exactly 1", len(counts))
	}

	payload, ok := counts[0].Data.(events.Counts)
	if !ok {
		t.Fatalf("counts payload type = %T, want events.Counts", counts[0].Data)
	}

	if len(payload.Folders) != 1 || payload.Folders[0].Total != 1 {
		t.Errorf("counts folders = %+v, want one folder with total 1", payload.Folders)
	}

	// Two on a first sync: the Inbox as soon as its newest mail has snippets
	// (SPEC §9.3), then the pass's own.
	changed := pub.byName(events.NameChanged)
	if len(changed) != 2 {
		t.Fatalf("changed events = %d, want the early Inbox one and the pass's", len(changed))
	}

	early, ok := changed[0].Data.(events.Changed)
	if !ok || len(early.Folders) != 1 || len(early.Threads) != 1 {
		t.Fatalf("early changed = %+v, want the Inbox and its thread", changed[0].Data)
	}

	ch, ok := changed[1].Data.(events.Changed)
	if !ok {
		t.Fatalf("changed payload type = %T, want events.Changed", changed[1].Data)
	}

	if len(ch.Folders) != 1 {
		t.Errorf("changed folders = %v, want the one ingested folder", ch.Folders)
	}

	if len(ch.Threads) != 1 || ch.Threads[0] == "" {
		t.Errorf("changed threads = %v, want one thread key", ch.Threads)
	}

	syncs := pub.byName(events.NameSync)
	if len(syncs) < 2 {
		t.Fatalf("sync events = %d, want progress plus a done", len(syncs))
	}

	last, ok := syncs[len(syncs)-1].Data.(events.Sync)
	if !ok {
		t.Fatalf("last sync payload type = %T, want events.Sync", syncs[len(syncs)-1].Data)
	}

	if last.Phase != "done" || last.Done != last.Total {
		t.Errorf("final sync = %+v, want done with Done == Total", last)
	}

	// A progress frame names the folder being synced and carries message counts,
	// so the SPA can show "Syncing Inbox: N of M messages" (velo-r7h).
	progress, ok := syncs[0].Data.(events.Sync)
	if !ok {
		t.Fatalf("first sync payload type = %T, want events.Sync", syncs[0].Data)
	}

	if progress.Folder != "INBOX" {
		t.Errorf("first progress folder = %q, want INBOX", progress.Folder)
	}

	if progress.Done != 0 || progress.Total != 1 {
		t.Errorf("first progress counts = %d/%d, want 0/1", progress.Done, progress.Total)
	}

	if last.Folder != "" {
		t.Errorf("done frame folder = %q, want empty", last.Folder)
	}

	// A second pass has no new mail: still one counts, and no changed (nothing
	// moved) and no sync progress (only the first sync reports it).
	pub.events = nil

	if err := w.syncPass(t.Context(), sess); err != nil {
		t.Fatalf("second syncPass: %v", err)
	}

	if n := len(pub.byName(events.NameCounts)); n != 1 {
		t.Errorf("second pass counts events = %d, want 1", n)
	}

	if n := len(pub.byName(events.NameChanged)); n != 0 {
		t.Errorf("second pass changed events = %d, want 0", n)
	}

	if n := len(pub.byName(events.NameSync)); n != 0 {
		t.Errorf("second pass sync events = %d, want 0 (first sync only)", n)
	}
}

// TestSyncFailedPassPublishesCommittedChanges proves a pass that ingests new
// mail and then fails on a later folder announces those changes before
// returning (velo-6i3). The retry sees no delta, so without this the SPA would
// never be told to refetch the message list.
func TestSyncFailedPassPublishesCommittedChanges(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Zeta")
	h.mail.Append("INBOX", rawMessage("<m1@test>", "First", "", ""))

	w := mustWorker(t, h)
	pub := &fakePublisher{}
	w.cfg.Publisher = pub

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("first syncPass: %v", err)
	}

	pub.events = nil

	// A new message arrives; this pass ingests it and then fails on Zeta. A folder
	// whose STATUS has not moved is skipped and would never reach the scripted
	// failure, so Zeta sees mail arrive and be deleted: its UIDNEXT advances while
	// its message and unread counts stay as they were.
	h.mail.Append("INBOX", rawMessage("<m2@test>", "Second", "", ""))
	expungeOnServer(t, h.mail, "Zeta", h.mail.Append("Zeta", rawMessage("<z1@test>", "Zeta mail", "", "")))

	failing := &failSelectOnceSession{Session: openSession(t, h), folder: "Zeta"}

	if err := w.syncPass(t.Context(), failing); err == nil {
		t.Fatal("second syncPass = nil, want the scripted Zeta select failure")
	}

	if msgs := h.cacheMessages("INBOX"); len(msgs) != 2 {
		t.Fatalf("cached %d INBOX messages after failed pass, want 2", len(msgs))
	}

	counts := pub.byName(events.NameCounts)
	if len(counts) != 1 {
		t.Fatalf("failed pass counts events = %d, want 1", len(counts))
	}

	changed := pub.byName(events.NameChanged)
	if len(changed) != 1 {
		t.Fatalf("failed pass changed events = %d, want 1", len(changed))
	}

	ch, ok := changed[0].Data.(events.Changed)
	if !ok {
		t.Fatalf("changed payload type = %T, want events.Changed", changed[0].Data)
	}

	inbox, ok := folderByName(h.cacheFolders(), "INBOX")
	if !ok {
		t.Fatal("INBOX not cached")
	}

	if len(ch.Folders) != 1 || ch.Folders[0] != inbox.ID {
		t.Errorf("changed folders = %v, want [%d]", ch.Folders, inbox.ID)
	}

	if len(ch.Threads) != 1 || ch.Threads[0] == "" {
		t.Errorf("changed threads = %v, want one thread key", ch.Threads)
	}

	// The clean retry has nothing new to announce: the failed pass already did.
	pub.events = nil

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("retry syncPass: %v", err)
	}

	if n := len(pub.byName(events.NameCounts)); n != 1 {
		t.Errorf("retry counts events = %d, want 1", n)
	}

	if n := len(pub.byName(events.NameChanged)); n != 0 {
		t.Errorf("retry changed events = %d, want 0", n)
	}
}

// failSelectOnceSession fails one folder's SELECT once with a transport-class
// error so the pass aborts after processing the folders before it.
type failSelectOnceSession struct {
	imapc.Session
	folder string
	failed bool
}

func (s *failSelectOnceSession) Select(ctx context.Context, name string, opts *imapc.SelectOptions) (imapc.SelectData, error) {
	if !s.failed && name == s.folder {
		s.failed = true

		return imapc.SelectData{}, errors.New("imapctest: scripted transport failure")
	}

	return s.Session.Select(ctx, name, opts)
}

// TestSyncPassNilPublisherIsNoOp proves a nil Publisher publishes nothing and a
// pass still succeeds (worker tests need no hub, plan §2).
func TestSyncPassNilPublisherIsNoOp(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.Append("INBOX", rawMessage("<n1@test>", "Hi", "", ""))

	w := mustWorker(t, h)
	w.cfg.Publisher = nil

	if err := w.syncPass(t.Context(), openSession(t, h)); err != nil {
		t.Fatalf("syncPass with nil publisher: %v", err)
	}
}

// TestPassTrackerChangedIsSortedDeduplicated proves the change set is
// deterministic: duplicate marks collapse and the output is sorted (plan §2).
func TestPassTrackerChangedIsSortedDeduplicated(t *testing.T) {
	t.Parallel()

	tr := newPassTracker()
	tr.markFolder(3)
	tr.markFolder(1)
	tr.markFolder(3)
	tr.markThread("b")
	tr.markThread("a")
	tr.markThread("b")

	ch := tr.changedEvent()

	if len(ch.Folders) != 2 || ch.Folders[0] != 1 || ch.Folders[1] != 3 {
		t.Errorf("folders = %v, want [1 3]", ch.Folders)
	}

	if len(ch.Threads) != 2 || ch.Threads[0] != "a" || ch.Threads[1] != "b" {
		t.Errorf("threads = %v, want [a b]", ch.Threads)
	}
}

// TestWorkerPublishWithoutPublisherDoesNotPanic proves publish is safe with no
// publisher (a defensive no-op).
func TestWorkerPublishWithoutPublisherDoesNotPanic(t *testing.T) {
	t.Parallel()

	w := &worker{cfg: Config{}, params: StartParams{UserID: 1}}
	w.publish(events.Event{Name: events.NameCounts})
	w.publishSync("syncing", "INBOX", 0, 0)
}
