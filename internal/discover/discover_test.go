package discover_test

import (
	"context"
	"net"
	"testing"

	"velo/internal/discover"
	"velo/internal/discover/discovertest"
)

// testEmail is a syntactically valid address for lookups. It is assembled
// from parts so no literal address appears in the source.
func testEmail() string {
	return "ann" + "@" + "example.com"
}

// srv builds one record with the given priority/weight/target/port.
func srv(priority, weight uint16, target string, port uint16) *net.SRV {
	return &net.SRV{Target: target, Port: port, Priority: priority, Weight: weight}
}

// TestLookupPrefersImplicitTLS proves the secure sibling wins over STARTTLS for
// both protocol pairs, so record ordering can never downgrade the mode.
func TestLookupPrefersImplicitTLS(t *testing.T) {
	t.Parallel()

	fake := discovertest.New().
		Set("_imaps", srv(0, 0, "imaps.example.com.", 993)).
		Set("_imap", srv(0, 0, "imap.example.com.", 143)).
		Set("_submissions", srv(0, 0, "smtp.example.com.", 465)).
		Set("_submission", srv(0, 0, "submission.example.com.", 587))

	got := discover.New(fake).Lookup(context.Background(), testEmail())

	if got.IMAP == nil || got.IMAP.Host != "imaps.example.com" ||
		got.IMAP.Port != 993 || got.IMAP.Security != discover.SecurityTLS {
		t.Errorf("IMAP = %+v, want imaps.example.com:993 tls", got.IMAP)
	}

	if got.SMTP == nil || got.SMTP.Host != "smtp.example.com" ||
		got.SMTP.Port != 465 || got.SMTP.Security != discover.SecurityTLS {
		t.Errorf("SMTP = %+v, want smtp.example.com:465 tls", got.SMTP)
	}
}

// TestLookupFallsBackToStartTLS proves a missing secure record falls through to
// the plaintext-upgrade sibling with the matching mode.
func TestLookupFallsBackToStartTLS(t *testing.T) {
	t.Parallel()

	fake := discovertest.New().
		Set("_imap", srv(0, 0, "imap.example.com.", 143)).
		Set("_submission", srv(0, 0, "submission.example.com.", 587))

	got := discover.New(fake).Lookup(context.Background(), testEmail())

	if got.IMAP == nil || got.IMAP.Host != "imap.example.com" ||
		got.IMAP.Port != 143 || got.IMAP.Security != discover.SecurityStartTLS {
		t.Errorf("IMAP = %+v, want imap.example.com:143 starttls", got.IMAP)
	}

	if got.SMTP == nil || got.SMTP.Host != "submission.example.com" ||
		got.SMTP.Port != 587 || got.SMTP.Security != discover.SecurityStartTLS {
		t.Errorf("SMTP = %+v, want submission.example.com:587 starttls", got.SMTP)
	}
}

// TestLookupNoRecords proves an empty answer is a nil endpoint, never an error.
func TestLookupNoRecords(t *testing.T) {
	t.Parallel()

	got := discover.New(discovertest.New()).Lookup(context.Background(), testEmail())

	if got.IMAP != nil || got.SMTP != nil {
		t.Errorf("result = %+v, want both nil", got)
	}
}

// TestLookupDNSFailure proves a resolver error collapses to nil, identically to
// an empty answer (the §14.2 anti-enum promise).
func TestLookupDNSFailure(t *testing.T) {
	t.Parallel()

	fake := discovertest.New().Fail(discovertest.ErrNoSuchHost)

	got := discover.New(fake).Lookup(context.Background(), testEmail())

	if got.IMAP != nil || got.SMTP != nil {
		t.Errorf("result = %+v, want both nil", got)
	}
}

// TestLookupRejectsBadEmail proves malformed, empty and single-label addresses
// yield an empty Result with no DNS query.
func TestLookupRejectsBadEmail(t *testing.T) {
	t.Parallel()

	bad := []string{"", "ann", "ann@", "@example.com", "ann@localhost", "ann@@example.com", "ann@exa mple.com"}

	for _, email := range bad {
		email := email

		t.Run(email, func(t *testing.T) {
			t.Parallel()

			fake := discovertest.New().Set("_imaps", srv(0, 0, "imaps.example.com.", 993))
			got := discover.New(fake).Lookup(context.Background(), email)

			if got.IMAP != nil || got.SMTP != nil {
				t.Errorf("%q = %+v, want both nil", email, got)
			}

			if q := fake.Queries(); len(q) != 0 {
				t.Errorf("%q made %d DNS queries, want none", email, len(q))
			}
		})
	}
}

// TestLookupDomainLowercased proves the domain is lower-cased and the trailing
// dot is stripped from the resolved target.
func TestLookupDomainLowercased(t *testing.T) {
	t.Parallel()

	fake := discovertest.New().Set("_imaps", srv(0, 0, "IMAPS.Example.COM.", 993))
	got := discover.New(fake).Lookup(context.Background(), "Ann@Example.COM")

	if got.IMAP == nil || got.IMAP.Host != "IMAPS.Example.COM" {
		t.Errorf("IMAP = %+v, want the target with its trailing dot trimmed", got.IMAP)
	}

	for _, q := range fake.Queries() {
		if q.Name != "example.com" {
			t.Errorf("query name = %q, want example.com", q.Name)
		}
	}
}

// TestLookupDeterministicPriority proves interleaved priorities resolve
// deterministically regardless of answer order (no map/iteration order leak).
func TestLookupDeterministicPriority(t *testing.T) {
	t.Parallel()

	low := srv(20, 0, "slow.example.com.", 993)
	high := srv(10, 0, "fast.example.com.", 993)

	orders := [][]*net.SRV{
		{low, high},
		{high, low},
	}

	for i, addrs := range orders {
		fake := discovertest.New().Set("_imaps", addrs...)
		got := discover.New(fake).Lookup(context.Background(), testEmail())

		if got.IMAP == nil || got.IMAP.Host != "fast.example.com" {
			t.Errorf("order %d: IMAP = %+v, want the lowest-priority fast.example.com", i, got.IMAP)
		}
	}
}

// TestLookupPriorityBeforeWeight proves priority outranks weight: a higher
// weight at a worse priority does not win.
func TestLookupPriorityBeforeWeight(t *testing.T) {
	t.Parallel()

	fake := discovertest.New().Set("_imaps",
		srv(20, 100, "heavy-low.example.com.", 993),
		srv(10, 1, "light-high.example.com.", 993),
	)

	got := discover.New(fake).Lookup(context.Background(), testEmail())

	if got.IMAP == nil || got.IMAP.Host != "light-high.example.com" {
		t.Errorf("IMAP = %+v, want light-high.example.com (better priority wins)", got.IMAP)
	}
}
