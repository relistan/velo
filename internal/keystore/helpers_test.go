package keystore

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/jonboulle/clockwork"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/testsupport"
	"velo/internal/vault"
)

// testTimeout is the budget the harness gives the store. The fake clock never
// really elapses it: only Advance fires it.
const testTimeout = 15 * time.Second

// harness is a fake mail server with an INBOX, a logged-in session and a store
// sharing one seeded random source and a fake clock.
type harness struct {
	mail  *imapctest.FakeMailServer
	clock *clockwork.FakeClock
	keys  *Store
	sess  imapc.Session
}

// newHarness builds the harness over a server whose folders are the given names
// (INBOX is always seeded).
func newHarness(t *testing.T, folders ...string) *harness {
	t.Helper()

	return newHarnessDelim(t, 0, folders...)
}

// newHarnessDelim is newHarness on a server whose folders report delim as their
// hierarchy delimiter (zero keeps the default '/'). The delimiter is set before
// any folder is seeded, INBOX included.
func newHarnessDelim(t *testing.T, delim rune, folders ...string) *harness {
	t.Helper()

	mail := imapctest.NewFakeMailServer().
		SetCredentials("ann", "canary-password").
		SetCapabilities(imapctest.FullCapabilities()).
		SetStartTLS(true)

	if delim != 0 {
		mail.SetDelimiter(delim)
	}

	mail.SeedFolder("INBOX")

	for _, name := range folders {
		mail.SeedFolder(name)
	}

	clock := testsupport.NewClock(t)
	keys := New(testsupport.Random(t), clock, Config{Timeout: testTimeout})

	return &harness{mail: mail, clock: clock, keys: keys, sess: login(t, mail)}
}

// login opens and logs in a fresh session on mail, closed in cleanup.
func login(t *testing.T, mail *imapctest.FakeMailServer) imapc.Session {
	t.Helper()

	sess, err := mail.Open(context.Background(), mail.Endpoint())
	if err != nil {
		t.Fatalf("Open: %v", err)
	}

	t.Cleanup(func() { _ = sess.Close() })

	if err := sess.Login(context.Background(), "ann", "canary-password"); err != nil {
		t.Fatalf("Login: %v", err)
	}

	return sess
}

// folderNames lists the server's folders through a fresh session.
func folderNames(t *testing.T, mail *imapctest.FakeMailServer) []string {
	t.Helper()

	folders, err := login(t, mail).List(context.Background(), &imapc.ListOptions{Pattern: "*"})
	if err != nil {
		t.Fatalf("List: %v", err)
	}

	names := make([]string, 0, len(folders))
	for _, f := range folders {
		names = append(names, f.Name)
	}

	return names
}

// messageCount returns how many messages folder holds, through a fresh session.
func messageCount(t *testing.T, mail *imapctest.FakeMailServer, folder string) int {
	t.Helper()

	data, err := login(t, mail).Select(context.Background(), folder, nil)
	if err != nil {
		t.Fatalf("Select(%s): %v", folder, err)
	}

	return int(data.NumMessages)
}

// storedKeyMessages returns the raw messages in folder, through a fresh session.
func storedKeyMessages(t *testing.T, mail *imapctest.FakeMailServer, folder string) []imapc.Message {
	t.Helper()

	sess := login(t, mail)

	if _, err := sess.Select(context.Background(), folder, nil); err != nil {
		t.Fatalf("Select(%s): %v", folder, err)
	}

	msgs, err := sess.Fetch(context.Background(), imapc.RangeUIDs(1, 0), &imapc.FetchOptions{Body: true, Flags: true})
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	return msgs
}

// seedKey appends a well-formed key message for key to folder and returns its UID.
func (h *harness) seedKey(t *testing.T, folder string, key vault.Key) imapc.UID {
	t.Helper()

	h.mail.SeedFolder(folder)

	return h.mail.Append(folder, h.keys.message(key), `\Seen`)
}

// newKey draws a key from a source seeded by seed, so two keys in one test differ.
func newKey(t *testing.T, seed string) vault.Key {
	t.Helper()

	key, err := vault.NewKey(strings.NewReader(strings.Repeat(seed, 64)))
	if err != nil {
		t.Fatalf("NewKey: %v", err)
	}

	return key
}

// hasCommand reports whether the server's command log holds an entry starting
// with prefix.
func hasCommand(mail *imapctest.FakeMailServer, prefix string) bool {
	for _, c := range mail.Commands() {
		if strings.HasPrefix(c, prefix) {
			return true
		}
	}

	return false
}
