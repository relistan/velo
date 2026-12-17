//go:build interop

package interop

import (
	"context"
	"testing"

	"velo/internal/imapc"
	"velo/internal/imapc/imapctest"
	"velo/internal/smtpc"
	"velo/internal/smtpc/smtpctest"
)

// TestProfileCapabilities proves the two profiles are genuinely different, so
// the mailbox rows that skip on minimal are skipping for the right reason: the
// advertised capability list, not a harness shortcut (plan §3/§7). It reads the
// post-login list the real server sends, not the static ContractCaps fixture.
func TestProfileCapabilities(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	t.Run("full", func(t *testing.T) {
		t.Parallel()

		caps := advertised(t, fullProfile())
		for _, feature := range []struct {
			name string
			ok   bool
		}{
			{"MOVE", caps.Move},
			{"SPECIAL-USE", caps.SpecialUse},
			{"CONDSTORE", caps.Condstore},
			{"QRESYNC", caps.Qresync},
			{"IDLE", caps.Idle},
		} {
			if !feature.ok {
				t.Errorf("full profile does not advertise %s; raw=%v", feature.name, caps.Raw)
			}
		}
	})

	t.Run("minimal", func(t *testing.T) {
		t.Parallel()

		caps := advertised(t, minimalProfile())
		if !caps.UIDPlus {
			t.Errorf("minimal profile must advertise UIDPLUS; raw=%v", caps.Raw)
		}

		for _, feature := range []struct {
			name string
			ok   bool
		}{
			{"MOVE", caps.Move},
			{"SPECIAL-USE", caps.SpecialUse},
			{"CONDSTORE", caps.Condstore},
			{"QRESYNC", caps.Qresync},
		} {
			if feature.ok {
				t.Errorf("minimal profile must not advertise %s; raw=%v", feature.name, caps.Raw)
			}
		}
	})
}

// advertised logs in to the profile over implicit TLS and returns the
// capabilities the server actually sent.
func advertised(t *testing.T, p profile) imapc.Capabilities {
	t.Helper()

	factory := imapc.NewFactory(connector(t))

	sess, err := factory.Open(context.Background(), imapc.Config{
		Host: p.host, Port: p.imapsPort, Security: imapc.SecurityTLS, Trusted: true,
	})
	if err != nil {
		t.Fatalf("interop %s: open: %v", p.name, err)
	}

	defer func() { _ = sess.Close() }()

	if err := sess.Login(context.Background(), uniqueUser(t), password); err != nil {
		t.Fatalf("interop %s: login: %v", p.name, err)
	}

	return sess.Capabilities()
}

// TestIMAPAuthContract runs the shared authentication contract against both
// Dovecot profiles over implicit TLS and STARTTLS (TESTING §2.3). The rows are
// identical to the integration tier's; running them against a real server is
// the point.
func TestIMAPAuthContract(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	for _, p := range []profile{fullProfile(), minimalProfile()} {
		p := p

		for _, security := range []imapc.Security{imapc.SecurityTLS, imapc.SecurityStartTLS} {
			security := security

			t.Run(p.name+"/"+string(security), func(t *testing.T) {
				t.Parallel()

				// Every contract row gets its own account and connection, so the
				// suite's fresh-server assumption holds against a real mailbox
				// (TESTING §2.3, §4.2; 036 B1).
				imapctest.RunContract(t, func(row *testing.T) imapctest.ContractServer {
					return newIMAPCase(row, p, security)
				})
			})
		}
	}
}

// TestIMAPMailboxContract runs the mailbox contract against both profiles over
// implicit TLS. MODSEQ and special-use rows execute on the full profile; the
// minimal profile exercises the UIDPLUS COPY+STORE+EXPUNGE move fallback and
// skips the rows it cannot prove (TESTING §2.3, §5.3).
func TestIMAPMailboxContract(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	for _, p := range []profile{fullProfile(), minimalProfile()} {
		p := p

		t.Run(p.name, func(t *testing.T) {
			t.Parallel()

			// The mailbox rows assume a fresh, empty mailbox, so each row seeds
			// (and moves/deletes) against its own account rather than sharing one
			// (036 B1; TESTING §2.3, §4.2).
			imapctest.RunMailboxContract(t, func(row *testing.T) imapctest.MailboxServer {
				return newIMAPCase(row, p, imapc.SecurityTLS)
			})
		})
	}
}

// TestIMAPMailboxContractStartTLS runs the mailbox contract for the full
// profile over STARTTLS, proving the upgrade carries a whole mailbox session,
// not just LOGIN.
func TestIMAPMailboxContractStartTLS(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	p := fullProfile()

	imapctest.RunMailboxContract(t, func(row *testing.T) imapctest.MailboxServer {
		return newIMAPCase(row, p, imapc.SecurityStartTLS)
	})
}

// TestSMTPContract runs the submission contract against the sink over both
// implicit TLS and STARTTLS (TESTING §2.3). The sink's accepted files are read
// back per unique account so one test never sees another's mail.
func TestSMTPContract(t *testing.T) {
	t.Parallel()

	if !enabled() {
		t.Skip("interop containers not started; run make test-interop")
	}

	for _, security := range []smtpc.Security{smtpc.SecurityTLS, smtpc.SecurityStartTLS} {
		security := security

		t.Run(string(security), func(t *testing.T) {
			t.Parallel()

			// Each SMTP row gets its own account, so one row's accepted message
			// never appears in another's Accepted() (036 B1).
			smtpctest.RunContract(t, func(row *testing.T) smtpctest.ContractServer {
				return smtpCase(row, security)
			})
		})
	}
}
