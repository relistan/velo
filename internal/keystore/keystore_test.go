package keystore

import (
	"bytes"
	"context"
	"encoding/base64"
	"errors"
	"strings"
	"testing"
	"time"

	"velo/internal/imapc"
	"velo/internal/vault"
)

// TestEnsureCreatesFolderAndKey proves a mailbox with no key gains an unsubscribed
// Velo folder holding exactly one \Seen key message, that INBOX is untouched, and
// that a second session reads the same key back.
func TestEnsureCreatesFolderAndKey(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	key, err := h.keys.Ensure(context.Background(), h.sess)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if key.IsZero() || key.ID() == "" {
		t.Fatal("Ensure returned no key")
	}

	if names := folderNames(t, h.mail); !contains(names, "Velo") {
		t.Fatalf("folders = %v, want a Velo folder", names)
	}

	msgs := storedKeyMessages(t, h.mail, "Velo")
	if len(msgs) != 1 {
		t.Fatalf("Velo holds %d messages, want 1", len(msgs))
	}

	if !hasFlag(msgs[0].Flags, imapc.FlagSeen) {
		t.Errorf("key message flags = %v, want \\Seen", msgs[0].Flags)
	}

	raw := string(msgs[0].BodyBytes)
	for _, want := range []string{
		"Message-ID: <velo-vault-key@velo.invalid>\r\n",
		"X-Velo-Vault-Key-Id: " + key.ID() + "\r\n",
		"Subject: Velo vault key (do not delete)\r\n",
		"Date: Tue, 02 Jan 2024 03:04:05 +0000\r\n",
	} {
		if !strings.Contains(raw, want) {
			t.Errorf("key message lacks %q:\n%s", want, raw)
		}
	}

	if count := messageCount(t, h.mail, "INBOX"); count != 0 {
		t.Errorf("INBOX holds %d messages, want 0: the key never touches INBOX", count)
	}

	for _, c := range h.mail.Commands() {
		if strings.HasPrefix(c, "APPEND INBOX") || strings.Contains(c, "SUBSCRIBE") {
			t.Errorf("unexpected command %q", c)
		}
	}

	got, err := h.keys.Fetch(context.Background(), login(t, h.mail))
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if got.ID() != key.ID() || !bytes.Equal(got.Bytes(), key.Bytes()) {
		t.Error("Fetch returned a different key than Ensure created")
	}
}

// TestEnsureReusesExistingKey proves an existing key message is reused: Ensure
// twice returns one key, appends once and leaves one message.
func TestEnsureReusesExistingKey(t *testing.T) {
	t.Parallel()

	h := newHarness(t)

	first, err := h.keys.Ensure(context.Background(), h.sess)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	h.mail.ResetCommands()

	second, err := h.keys.Ensure(context.Background(), login(t, h.mail))
	if err != nil {
		t.Fatalf("second Ensure: %v", err)
	}

	if second.ID() != first.ID() {
		t.Errorf("second key id = %s, want %s", second.ID(), first.ID())
	}

	if hasCommand(h.mail, "APPEND") || hasCommand(h.mail, "CREATE") {
		t.Errorf("reusing the key wrote to the mailbox: %v", h.mail.Commands())
	}

	if count := messageCount(t, h.mail, "Velo"); count != 1 {
		t.Errorf("Velo holds %d messages, want 1", count)
	}
}

// TestEnsureFillsAnEmptyFolder proves a Velo folder with no key message (the
// message was deleted) gets a new key without a second CREATE.
func TestEnsureFillsAnEmptyFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")

	key, err := h.keys.Ensure(context.Background(), h.sess)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if hasCommand(h.mail, "CREATE") {
		t.Error("Ensure created a folder that already existed")
	}

	if count := messageCount(t, h.mail, "Velo"); count != 1 || key.IsZero() {
		t.Errorf("Velo holds %d messages (key zero=%v), want 1 and a key", count, key.IsZero())
	}
}

// TestFetchNoKey proves Fetch reports ErrNoKey, and writes nothing, for a mailbox
// with no folder and for a folder with no message.
func TestFetchNoKey(t *testing.T) {
	t.Parallel()

	for name, folders := range map[string][]string{"no folder": nil, "empty folder": {"Velo"}} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, folders...)

			_, err := h.keys.Fetch(context.Background(), h.sess)
			if !errors.Is(err, ErrNoKey) {
				t.Fatalf("Fetch = %v, want ErrNoKey", err)
			}

			if errors.Is(err, ErrUnavailable) {
				t.Error("ErrNoKey also matches ErrUnavailable: a missing key is not a failure")
			}

			for _, verb := range []string{"CREATE", "APPEND", "STORE", "UID EXPUNGE", "SELECT"} {
				if hasCommand(h.mail, verb) {
					t.Errorf("Fetch sent %s: %v", verb, h.mail.Commands())
				}
			}
		})
	}
}

// TestFailuresReturnNoKey proves each refusal a restricted account can give (LIST,
// CREATE, APPEND and SELECT refused) is a typed "unavailable" error naming its
// stage, with no key and no panic, for both Fetch and Ensure.
func TestFailuresReturnNoKey(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		folders []string
		refuse  string
		seed    bool
		ensure  bool
		stage   Stage
	}{
		"list refused":            {refuse: "LIST", ensure: true, stage: StageList},
		"list refused fetch":      {refuse: "LIST", stage: StageList},
		"create refused":          {refuse: "CREATE", ensure: true, stage: StageCreate},
		"append refused":          {folders: []string{"Velo"}, refuse: "APPEND", ensure: true, stage: StageAppend},
		"select refused":          {folders: []string{"Velo"}, refuse: "SELECT", ensure: true, stage: StageSelect},
		"examine refused":         {folders: []string{"Velo"}, refuse: "EXAMINE", ensure: true, stage: StageSelect},
		"examine refused fetch":   {folders: []string{"Velo"}, refuse: "EXAMINE", stage: StageSelect},
		"search refused":          {folders: []string{"Velo"}, refuse: "SEARCH", seed: true, ensure: true, stage: StageSearch},
		"fetch refused":           {folders: []string{"Velo"}, refuse: "FETCH", seed: true, ensure: true, stage: StageFetch},
		"fetch refused no ensure": {folders: []string{"Velo"}, refuse: "FETCH", seed: true, stage: StageFetch},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, c.folders...)

			if c.seed {
				h.seedKey(t, "Velo", newKey(t, "s"))
			}

			h.mail.RefuseCommand(c.refuse, true)

			var err error
			if c.ensure {
				_, err = h.keys.Ensure(context.Background(), h.sess)
			} else {
				_, err = h.keys.Fetch(context.Background(), h.sess)
			}

			if !errors.Is(err, ErrUnavailable) {
				t.Fatalf("error = %v, want ErrUnavailable", err)
			}

			if got := StageOf(err); got != c.stage {
				t.Errorf("stage = %q, want %q", got, c.stage)
			}

			if !errors.Is(err, imapc.ErrServerRefused) {
				t.Errorf("error = %v, want the cause kept for logs", err)
			}
		})
	}
}

// TestAppendRefusedLeavesNoMessage proves a refused APPEND leaves the mailbox
// without a key message, so the next attempt starts clean.
func TestAppendRefusedLeavesNoMessage(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.RefuseCommand("APPEND", true)

	if _, err := h.keys.Ensure(context.Background(), h.sess); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Ensure = %v, want ErrUnavailable", err)
	}

	h.mail.RefuseCommand("APPEND", false)

	if _, err := h.keys.Ensure(context.Background(), login(t, h.mail)); err != nil {
		t.Fatalf("Ensure after the refusal cleared: %v", err)
	}

	if count := messageCount(t, h.mail, "Velo"); count != 1 {
		t.Errorf("Velo holds %d messages, want 1", count)
	}
}

// racingSession wraps a session so a rival's key message lands at a chosen moment
// around this session's APPEND, which is the first-use race made deterministic.
type racingSession struct {
	imapc.Session

	// before and after run immediately before and after the real APPEND.
	before func()
	after  func()
}

func (r *racingSession) Append(
	ctx context.Context, dest string, raw []byte, flags []imapc.Flag, t time.Time,
) (imapc.AppendResult, error) {
	if r.before != nil {
		r.before()
	}

	res, err := r.Session.Append(ctx, dest, raw, flags, t)

	if r.after != nil {
		r.after()
	}

	return res, err
}

// TestEnsureRaceLowestUIDWins proves two first-use racers converge on the lowest
// UID: a rival that appends first wins, the loser's own message is removed, and
// the loser adopts the rival's key.
func TestEnsureRaceLowestUIDWins(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	rival := newKey(t, "r")

	sess := &racingSession{Session: h.sess, before: func() {
		h.mail.Append("Velo", h.keys.message(rival), `\Seen`)
	}}

	// The rival needs the folder to exist before its append, so let the loser's
	// CREATE happen first by creating it ahead of the call.
	h.mail.SeedFolder("Velo")

	got, err := h.keys.Ensure(context.Background(), sess)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if got.ID() != rival.ID() {
		t.Fatalf("Ensure key id = %s, want the rival's %s (lowest UID wins)", got.ID(), rival.ID())
	}

	msgs := storedKeyMessages(t, h.mail, "Velo")
	if len(msgs) != 1 || msgs[0].UID != 1 {
		t.Fatalf("Velo holds %d messages (first UID %d), want only the rival's UID 1", len(msgs), firstUID(msgs))
	}

	if !strings.Contains(string(msgs[0].BodyBytes), rival.ID()) {
		t.Error("the surviving message is not the rival's")
	}
}

// TestEnsureRaceKeepsOwnWhenLowest proves a racer whose message has the lowest UID
// keeps it, and a rival that appends after it does not displace it.
func TestEnsureRaceKeepsOwnWhenLowest(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")
	rival := newKey(t, "r")

	// The rival lands right after our APPEND but before our verification search,
	// which now sees two messages and must still pick ours (the lower UID).
	sess := &racingSession{Session: h.sess, after: func() {
		h.mail.Append("Velo", h.keys.message(rival), `\Seen`)
	}}

	got, err := h.keys.Ensure(context.Background(), sess)
	if err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	if got.ID() == rival.ID() {
		t.Fatal("Ensure adopted the later rival's key; the lowest UID is ours")
	}

	if count := messageCount(t, h.mail, "Velo"); count != 2 {
		t.Errorf("Velo holds %d messages, want ours and the rival's (the rival removes its own)", count)
	}

	again, err := h.keys.Fetch(context.Background(), login(t, h.mail))
	if err != nil || again.ID() != got.ID() {
		t.Errorf("a later reader got %v (%v), want our key %s", again.ID(), err, got.ID())
	}
}

// TestEnsureRaceLeavesOtherDeletedMail proves the loser's cleanup is a UID EXPUNGE
// of its own message: unrelated \Deleted mail in the folder is not expunged.
func TestEnsureRaceLeavesOtherDeletedMail(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")
	rival := newKey(t, "r")

	// A \Deleted message that is not ours sits in the folder before the race.
	h.mail.Append("Velo", []byte("Subject: x\r\n\r\nbody\r\n"), `\Deleted`)

	sess := &racingSession{Session: h.sess, before: func() {
		h.mail.Append("Velo", h.keys.message(rival), `\Seen`)
	}}

	if _, err := h.keys.Ensure(context.Background(), sess); err != nil {
		t.Fatalf("Ensure: %v", err)
	}

	// The stray \Deleted message (UID 1) and the rival (UID 2) survive; ours is gone.
	if count := messageCount(t, h.mail, "Velo"); count != 2 {
		t.Errorf("Velo holds %d messages, want 2 (the unrelated \\Deleted one and the rival's)", count)
	}
}

// TestNamespaceAndDelimiter proves the key folder honours the server's hierarchy
// delimiter and namespace prefix as LIST reports them.
func TestNamespaceAndDelimiter(t *testing.T) {
	t.Parallel()

	cases := map[string]struct {
		delim   rune
		folders []string
		want    string
	}{
		"root namespace":        {delim: '/', folders: []string{"Sent"}, want: "Velo"},
		"inbox only":            {delim: '/', want: "Velo"},
		"dovecot inbox prefix":  {delim: '.', folders: []string{"INBOX.Sent", "INBOX.Drafts"}, want: "INBOX.Velo"},
		"slash inbox prefix":    {delim: '/', folders: []string{"INBOX/Sent"}, want: "INBOX/Velo"},
		"mixed is the root":     {delim: '.', folders: []string{"INBOX.Sent", "Archive"}, want: "Velo"},
		"inbox prefix any case": {delim: '.', folders: []string{"Inbox.Sent"}, want: "INBOX.Velo"},
	}

	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarnessDelim(t, c.delim, c.folders...)

			if _, err := h.keys.Ensure(context.Background(), h.sess); err != nil {
				t.Fatalf("Ensure: %v", err)
			}

			if names := folderNames(t, h.mail); !contains(names, c.want) {
				t.Fatalf("folders = %v, want %s", names, c.want)
			}

			// A reader finds the key where Ensure put it.
			if _, err := h.keys.Fetch(context.Background(), login(t, h.mail)); err != nil {
				t.Errorf("Fetch after Ensure: %v", err)
			}
		})
	}
}

// TestFetchFindsMessageIDFallback proves a key message whose key-id header was
// stripped is still found by its fixed Message-ID.
func TestFetchFindsMessageIDFallback(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")
	key := newKey(t, "k")

	stripped := bytes.Replace(h.keys.message(key), []byte("X-Velo-Vault-Key-Id: "+key.ID()+"\r\n"), nil, 1)
	h.mail.Append("Velo", stripped, `\Seen`)

	got, err := h.keys.Fetch(context.Background(), h.sess)
	if err != nil {
		t.Fatalf("Fetch: %v", err)
	}

	if got.ID() != key.ID() {
		t.Errorf("key id = %s, want %s", got.ID(), key.ID())
	}
}

// TestFetchRejectsBadMessages proves a key message that does not parse is an
// "unavailable" failure at the parse stage, not a panic or a wrong key.
func TestFetchRejectsBadMessages(t *testing.T) {
	t.Parallel()

	key := newKey(t, "k")
	other := newKey(t, "o")

	// raw builds a key message with the given key-id header and last body line.
	raw := func(id, last string) string {
		return "Message-ID: <velo-vault-key@velo.invalid>\r\n" +
			"X-Velo-Vault-Key-Id: " + id + "\r\n" +
			"Subject: Velo vault key (do not delete)\r\n\r\nwarning\r\n\r\n" + last + "\r\n"
	}

	b64 := func(k vault.Key) string { return base64.StdEncoding.EncodeToString(k.Bytes()) }

	cases := map[string]string{
		"not base64":  raw(key.ID(), "!!!not-base64!!!"),
		"short key":   raw(key.ID(), "AAAA"),
		"id mismatch": raw(other.ID(), b64(key)),
		"no body":     "Message-ID: <velo-vault-key@velo.invalid>\r\nX-Velo-Vault-Key-Id: abc\r\n\r\n",
	}

	for name, msg := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			h := newHarness(t, "Velo")
			h.mail.Append("Velo", []byte(msg), `\Seen`)

			_, err := h.keys.Fetch(context.Background(), h.sess)
			if !errors.Is(err, ErrUnavailable) || StageOf(err) != StageParse {
				t.Fatalf("Fetch = %v (stage %q), want an unavailable parse failure", err, StageOf(err))
			}
		})
	}
}

// blockingSession blocks SEARCH until the session is closed, standing in for a
// server that stops answering.
type blockingSession struct {
	imapc.Session

	started chan struct{}
	closed  chan struct{}
}

func (b *blockingSession) Search(ctx context.Context, _ *imapc.SearchCriteria) (imapc.UIDSet, error) {
	close(b.started)

	select {
	case <-b.closed:
		return nil, errors.New("connection closed")
	case <-ctx.Done():
		return nil, ctx.Err()
	}
}

func (b *blockingSession) Close() error {
	select {
	case <-b.closed:
	default:
		close(b.closed)
	}

	return b.Session.Close()
}

// TestBudgetClosesSession proves a server that stops answering is cut by the
// injected-clock budget: the session is closed, the call returns a timeout
// failure, and no goroutine outlives it.
func TestBudgetClosesSession(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")
	sess := &blockingSession{Session: h.sess, started: make(chan struct{}), closed: make(chan struct{})}

	advanced := make(chan struct{})

	go func() {
		defer close(advanced)

		<-sess.started

		// Once the command is stuck and the timer is registered, run out the budget.
		_ = h.clock.BlockUntilContext(context.Background(), 1)
		h.clock.Advance(testTimeout)
	}()

	_, err := h.keys.Fetch(context.Background(), sess)
	if !errors.Is(err, ErrTimeout) || !errors.Is(err, ErrUnavailable) || StageOf(err) != StageTimeout {
		t.Fatalf("Fetch = %v, want a timeout failure", err)
	}

	<-advanced

	select {
	case <-sess.closed:
	default:
		t.Error("the budget did not close the session")
	}
}

// TestContextCancelClosesSession proves a cancelled context cuts a stuck call the
// same way.
func TestContextCancelClosesSession(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")
	sess := &blockingSession{Session: h.sess, started: make(chan struct{}), closed: make(chan struct{})}

	ctx, cancel := context.WithCancel(context.Background())

	go func() {
		<-sess.started
		cancel()
	}()

	_, err := h.keys.Fetch(ctx, sess)
	if !errors.Is(err, context.Canceled) || !errors.Is(err, ErrUnavailable) {
		t.Fatalf("Fetch = %v, want a cancelled failure", err)
	}
}

// TestErrorsNeverCarryTheKey proves a failure after the key was generated does
// not put it in the error text.
func TestErrorsNeverCarryTheKey(t *testing.T) {
	t.Parallel()

	h := newHarness(t, "Velo")
	h.mail.RefuseCommand("APPEND", true)

	_, err := h.keys.Ensure(context.Background(), h.sess)
	if err == nil {
		t.Fatal("Ensure succeeded against a refused APPEND")
	}

	// The key is the only 44-character base64 run the append carried.
	for _, field := range strings.FieldsFunc(err.Error(), func(r rune) bool { return r == ' ' || r == ':' }) {
		if len(field) >= 43 {
			t.Errorf("error text holds a key-sized token %q", field)
		}
	}
}

// compile-time proof the fake is the Session the store is written against.
var _ imapc.Session = (*racingSession)(nil)

func contains(list []string, want string) bool {
	for _, s := range list {
		if s == want {
			return true
		}
	}

	return false
}

func hasFlag(flags []imapc.Flag, want imapc.Flag) bool {
	for _, f := range flags {
		if strings.EqualFold(string(f), string(want)) {
			return true
		}
	}

	return false
}

func firstUID(msgs []imapc.Message) imapc.UID {
	if len(msgs) == 0 {
		return 0
	}

	return msgs[0].UID
}
