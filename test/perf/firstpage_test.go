//go:build perf

package perf

import (
	"context"
	"fmt"
	"log/slog"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/store"
	"velo/internal/testsupport"
	"velo/internal/worker"
)

// TestFirstInboxPageBudget measures the first-ever sign-in path: a worker's first
// sync against an IMAP server seeded with an inbox window, ending when the first
// inbox page is readable from the cache (SPEC §15.10). The message source is the
// in-process FakeMailServer, so setup is deterministic and no network is
// involved; the timed span covers the production sync + list path, not fixture
// construction.
func TestFirstInboxPageBudget(t *testing.T) { //nolint:paralleltest // timing measurement: runs serially so samples are not skewed by neighbours
	const inboxMessages = 50

	// Build the server first, so its own construction is outside the sample.
	mail := imapctest.NewFakeMailServer().
		SetCredentials("perf@test", "canary-password").
		SetCapabilities(imapctest.FullCapabilities())

	mail.SeedFolder("INBOX", "\\Inbox")

	for i := 0; i < inboxMessages; i++ {
		raw := []byte("From: Ann <ann@perf.test>\r\n" +
			"To: Bob <bob@perf.test>\r\n" +
			fmt.Sprintf("Subject: First page %d\r\n", i) +
			"Date: Mon, 01 Jan 2024 10:00:00 +0000\r\n" +
			fmt.Sprintf("Message-ID: <first-%d@perf.test>\r\n", i) +
			"Content-Type: text/plain; charset=utf-8\r\n\r\n" +
			"body\r\n")
		mail.Append("INBOX", raw)
	}

	paths := store.NewPaths(t.TempDir())

	st, err := store.Open(context.Background(), paths.DataDir(), slog.New(slog.DiscardHandler))
	if err != nil {
		t.Fatalf("store.Open: %v", err)
	}

	t.Cleanup(func() { _ = st.Close() })

	key := store.UserKey{IMAPHost: "imap.example.test", IMAPPort: 993, Username: "perf@test"}

	user, err := st.UpsertUser(context.Background(), key, time.Now())
	if err != nil {
		t.Fatalf("UpsertUser: %v", err)
	}

	firstSynced := make(chan time.Time, 1)

	mgr := worker.New(worker.Config{
		Paths:  paths,
		Roles:  st,
		Opener: mail,
		Clock:  clockwork.NewRealClock(),
		Logger: slog.New(slog.DiscardHandler),
		Rand:   testsupport.Random(t),
		OnSyncResult: func(_ int64, at time.Time, err error) {
			if err != nil {
				return
			}

			select {
			case firstSynced <- at:
			default:
			}
		},
	})

	t.Cleanup(func() {
		ctx, cancel := context.WithTimeout(context.Background(), 15*time.Second)
		defer cancel()

		_ = mgr.CloseWithin(ctx, 10*time.Second)
	})

	params := worker.StartParams{
		UserID:       user.ID,
		UserKey:      key,
		IMAP:         mail.Endpoint(),
		Capabilities: imapctest.FullCapabilities(),
		Password:     func() (string, error) { return "canary-password", nil },
	}

	// Time from worker start to the first readable inbox page.
	start := time.Now()

	if err := mgr.Ensure(context.Background(), params); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	testsupport.Await(t, firstSynced, 60*time.Second)

	cache, err := store.OpenCacheRead(context.Background(), paths, key.Hash(), nil)
	if err != nil {
		t.Fatalf("OpenCacheRead: %v", err)
	}

	defer func() { _ = cache.Close() }()

	page, err := cache.ListThreads(context.Background(), store.View{Kind: store.ViewInbox}, 1, 50)
	if err != nil {
		t.Fatalf("ListThreads: %v", err)
	}

	elapsed := time.Since(start)

	if len(page.Items) == 0 {
		t.Fatal("first inbox page is empty after first sync")
	}

	t.Logf("first inbox page: %s budget=%s headroom=%.1f%% threads=%d",
		elapsed, firstPageBudget, (1-float64(elapsed)/float64(firstPageBudget))*100, page.Total)

	if elapsed > firstPageBudget {
		recordBudgetBreach(t, "first inbox page = %s, over the %s budget", elapsed, firstPageBudget)
	}
}

// ensure the imapc type is referenced even if only used via the fake.
var _ = imapc.SecurityTLS
