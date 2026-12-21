// Package smtpctest holds the SMTP submission fake that stands in for the
// submission boundary in unit tests (TESTING.md §5.1, §5.2). It implements
// smtpc's Dialer and Session interfaces, not go-smtp's, so it replaces the whole
// boundary (dialing, TLS, STARTTLS, greeting, EHLO, AUTH, the transaction) and a
// test never touches a socket.
//
// The same behavioural contract (RunContract) that drives this fake in the unit
// tier also runs against the in-process go-smtp server in test/integration/,
// which is what keeps the fake honest (TESTING.md §5.3).
package smtpctest

import (
	"context"
	"errors"
	"sync"

	"velo/internal/smtpc"
)

// Sent is one accepted transaction as the fake recorded it.
type Sent struct {
	Envelope smtpc.Submission
	// Raw is the message body the client wrote, exactly as received.
	Raw []byte
}

// FakeSMTP is a scripted submission server: a user/password table, an optional
// AUTH requirement, an optional SIZE limit, scripted per-recipient refusals, a
// scripted auth refusal, and a blocking hook on DATA. It records every accepted
// transaction and every attempted envelope. It is safe for concurrent use and
// implements smtpc.Dialer.
type FakeSMTP struct {
	mu sync.Mutex

	username   string
	password   string
	authEnable bool
	refuseAuth bool

	// maxSize is the advertised SIZE limit in bytes; zero advertises none.
	maxSize int64

	// refuseRecipients marks addresses refused at RCPT TO.
	refuseRecipients map[string]bool

	// startTLS is whether a STARTTLS-mode dial succeeds; false returns
	// smtpc.ErrNoSTARTTLS with nothing authenticated (SPEC §6.1).
	startTLS bool

	// stageErrors scripts a failure at a stage: the fake returns it (an
	// *smtpc.Error naming the stage when the script gave a bare error) the moment
	// the client reaches that step. Open-time stages (dial, tls, greeting,
	// starttls, ehlo) fail Open; the rest fail Submit.
	stageErrors map[smtpc.Stage]error

	// dataStarted, when non-nil, is called as DATA begins; dataGate, when
	// non-nil, blocks DATA until it is closed (or the context ends).
	dataStarted func()
	dataGate    chan struct{}

	// sent is every accepted transaction, in order.
	sent []Sent
	// attempted is every envelope the client tried, accepted or refused.
	attempted []smtpc.Submission
	// opens counts Open calls, so a test can prove a dial was made.
	opens int
	// auths counts successful authentications.
	auths int
}

// NewFakeSMTP returns an empty fake: no credentials, AUTH not required, no SIZE
// limit, no refusals, no STARTTLS.
func NewFakeSMTP() *FakeSMTP {
	return &FakeSMTP{refuseRecipients: make(map[string]bool), stageErrors: make(map[smtpc.Stage]error)}
}

// SetCredentials scripts the accepted username and password and enables AUTH.
func (f *FakeSMTP) SetCredentials(username, password string) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.username = username
	f.password = password
	f.authEnable = true

	return f
}

// RequireAuth selects whether the fake advertises AUTH.
func (f *FakeSMTP) RequireAuth(required bool) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.authEnable = required

	return f
}

// SetRefuseAuth makes every authentication fail with smtpc.ErrAuthFailed even for
// the right password (a scripted server-side refusal, SPEC §5.6).
func (f *FakeSMTP) SetRefuseAuth(refuse bool) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.refuseAuth = refuse

	return f
}

// SetMaxSize advertises a SIZE limit in bytes; zero advertises none.
func (f *FakeSMTP) SetMaxSize(n int64) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.maxSize = n

	return f
}

// RefuseRecipient scripts a RCPT TO refusal for addr.
func (f *FakeSMTP) RefuseRecipient(addr string) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.refuseRecipients[addr] = true

	return f
}

// FailAt scripts a failure at one stage of the dialogue, so a test can prove how
// every step's failure is classified, logged and shown. err is what the real
// boundary would return: an *smtpc.Error, or a bare sentinel the fake wraps with
// the stage. The scripted failure fires the moment the client reaches the stage.
func (f *FakeSMTP) FailAt(stage smtpc.Stage, err error) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	var typed *smtpc.Error
	if !errors.As(err, &typed) {
		err = &smtpc.Error{Stage: stage, Kind: err}
	}

	f.stageErrors[stage] = err

	return f
}

// stageError returns the failure scripted at stage, or nil. The caller holds no
// lock.
func (f *FakeSMTP) stageError(stage smtpc.Stage) error {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.stageErrors[stage]
}

// SetStartTLS selects whether a STARTTLS-mode dial succeeds.
func (f *FakeSMTP) SetStartTLS(advertised bool) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.startTLS = advertised

	return f
}

// SetDataStarted installs a callback invoked as DATA begins, so a test can
// synchronise on a send reaching the server without polling (TESTING §3.2).
func (f *FakeSMTP) SetDataStarted(fn func()) *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.dataStarted = fn

	return f
}

// BlockData holds DATA until ReleaseData is called (or the submit's context
// ends), so a test can observe the in-flight state deterministically.
func (f *FakeSMTP) BlockData() *FakeSMTP {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.dataGate = make(chan struct{})

	return f
}

// ReleaseData unblocks a held DATA. It is a no-op when nothing is held.
func (f *FakeSMTP) ReleaseData() {
	f.mu.Lock()
	gate := f.dataGate
	f.dataGate = nil
	f.mu.Unlock()

	if gate != nil {
		close(gate)
	}
}

// Sent returns every accepted transaction so far.
func (f *FakeSMTP) Sent() []Sent {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]Sent(nil), f.sent...)
}

// Attempts returns every envelope the client tried, accepted or refused.
func (f *FakeSMTP) Attempts() []smtpc.Submission {
	f.mu.Lock()
	defer f.mu.Unlock()

	return append([]smtpc.Submission(nil), f.attempted...)
}

// Opens returns how many connections were opened.
func (f *FakeSMTP) Opens() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.opens
}

// Auths returns how many authentications succeeded.
func (f *FakeSMTP) Auths() int {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.auths
}

// Reset clears the recorded transactions and attempts (not the scripting).
func (f *FakeSMTP) Reset() {
	f.mu.Lock()
	defer f.mu.Unlock()

	f.sent = nil
	f.attempted = nil
	f.opens = 0
	f.auths = 0
}

// Open implements smtpc.Dialer. A STARTTLS-mode dial to a server that does not
// advertise STARTTLS fails as smtpc.ErrNoSTARTTLS with nothing authenticated.
func (f *FakeSMTP) Open(_ context.Context, cfg smtpc.Config) (smtpc.Session, error) {
	f.mu.Lock()
	defer f.mu.Unlock()

	for _, stage := range []smtpc.Stage{
		smtpc.StageDial, smtpc.StageTLS, smtpc.StageGreeting, smtpc.StageStartTLS, smtpc.StageEHLO,
	} {
		if err := f.stageErrors[stage]; err != nil {
			return nil, err
		}
	}

	if cfg.Security == smtpc.SecurityStartTLS && !f.startTLS {
		return nil, &smtpc.Error{Stage: smtpc.StageStartTLS, Kind: smtpc.ErrNoSTARTTLS}
	}

	f.opens++

	return &fakeSession{fake: f}, nil
}

// fakeSession is one connection to the fake.
type fakeSession struct {
	fake *FakeSMTP
}

// MaxSize returns the fake's advertised SIZE limit.
func (s *fakeSession) MaxSize() int64 {
	s.fake.mu.Lock()
	defer s.fake.mu.Unlock()

	return s.fake.maxSize
}

// Submit records and either accepts or refuses the transaction, mirroring
// smtpc's sentinels.
func (s *fakeSession) Submit(ctx context.Context, sub smtpc.Submission) error {
	f := s.fake

	f.mu.Lock()
	f.attempted = append(f.attempted, sub)
	authEnable := f.authEnable
	refuseAuth := f.refuseAuth
	username, password := f.username, f.password
	maxSize := f.maxSize
	refused := make(map[string]bool, len(f.refuseRecipients))
	for addr, r := range f.refuseRecipients {
		refused[addr] = r
	}

	dataStarted := f.dataStarted
	gate := f.dataGate
	f.mu.Unlock()

	if sub.Auth {
		if err := f.stageError(smtpc.StageAuth); err != nil {
			return err
		}

		if !authEnable {
			return &smtpc.Error{Stage: smtpc.StageAuth, Kind: smtpc.ErrNoAuth}
		}

		if refuseAuth || sub.Username != username || sub.Password != password {
			return &smtpc.Error{Stage: smtpc.StageAuth, Kind: smtpc.ErrAuthFailed}
		}

		f.mu.Lock()
		f.auths++
		f.mu.Unlock()
	}

	if maxSize > 0 && int64(len(sub.Raw)) > maxSize {
		return &smtpc.Error{Stage: smtpc.StageMailFrom, Kind: smtpc.ErrTooLarge}
	}

	if err := f.stageError(smtpc.StageMailFrom); err != nil {
		return err
	}

	for _, rcpt := range sub.To {
		if refused[rcpt] {
			return &smtpc.Error{Stage: smtpc.StageRcptTo, Kind: smtpc.ErrRecipientRefused}
		}
	}

	if err := f.stageError(smtpc.StageRcptTo); err != nil {
		return err
	}

	if err := f.stageError(smtpc.StageData); err != nil {
		return err
	}

	if dataStarted != nil {
		dataStarted()
	}

	if gate != nil {
		select {
		case <-gate:
		case <-ctx.Done():
			return ctx.Err()
		}
	}

	f.mu.Lock()
	f.sent = append(f.sent, Sent{Envelope: sub, Raw: append([]byte(nil), sub.Raw...)})
	f.mu.Unlock()

	return nil
}

// Close implements smtpc.Session.
func (s *fakeSession) Close() error { return nil }

// ErrNoMessages reports an empty fake when a test expected a send. It exists so a
// helper can fail loudly instead of indexing an empty slice.
var ErrNoMessages = errors.New("smtpctest: no accepted transaction")

// Contract methods: FakeSMTP is a ContractServer, so RunContract drives the fake
// in the unit tier exactly as the integration tier drives the real server.

// Config implements ContractServer: a trusted implicit-TLS endpoint, which the
// fake always accepts. The STARTTLS refusal is proved by its own test.
func (f *FakeSMTP) Config() smtpc.Config {
	return smtpc.Config{Host: "smtp.example.test", Port: 465, Security: smtpc.SecurityTLS, Trusted: true}
}

// Credentials implements ContractServer.
func (f *FakeSMTP) Credentials() (string, string) {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.username, f.password
}

// MaxSize is the ContractServer read-out of the advertised SIZE limit (distinct
// from the session's MaxSize method).
func (f *FakeSMTP) MaxSizeLimit() int64 {
	f.mu.Lock()
	defer f.mu.Unlock()

	return f.maxSize
}

// Dialer implements ContractServer.
func (f *FakeSMTP) Dialer() smtpc.Dialer { return f }

// Accepted implements ContractServer: the raw bodies of every accepted
// transaction, in order.
func (f *FakeSMTP) Accepted() [][]byte {
	f.mu.Lock()
	defer f.mu.Unlock()

	out := make([][]byte, 0, len(f.sent))
	for _, s := range f.sent {
		out = append(out, s.Raw)
	}

	return out
}
