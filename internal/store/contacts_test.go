package store

import (
	"context"
	"fmt"
	"testing"
	"time"
)

// TestContactsPrefixRankDecay proves the autocomplete query (026, SPEC §12.5):
// prefix match on name and address, ranking by 3×sent+recv decayed by age,
// the ten-result bound, an empty query yielding nothing, and a literal '%' in
// the query matching literally.
func TestContactsPrefixRankDecay(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	now := time.Unix(1_700_000_000, 0).UTC()

	addr := func(local string) string { return local + "@" + "example.test" }

	// Helper to record one address with a chosen last_seen.
	record := func(name, a string, sent, recv int, seen time.Time) {
		t.Helper()

		for i := 0; i < sent; i++ {
			if err := c.RecordAddresses(ctx, []Address{{Name: name, Addr: a}}, true, seen); err != nil {
				t.Fatalf("RecordAddresses sent: %v", err)
			}
		}

		for i := 0; i < recv; i++ {
			if err := c.RecordAddresses(ctx, []Address{{Name: name, Addr: a}}, false, seen); err != nil {
				t.Fatalf("RecordAddresses recv: %v", err)
			}
		}
	}

	record("ann", addr("ann"), 2, 0, now)                           // weight 6, age 0
	record("annold", addr("annold"), 2, 0, now.AddDate(0, 0, -180)) // weight 6, halved twice -> 1.5
	record("Anna", addr("anna"), 0, 1, now)                         // weight 1, age 0
	record("Bob", addr("bob"), 5, 20, now)                          // no match on "ann"
	record("annette", addr("annette"), 1, 0, now)                   // name prefix, weight 3

	got, err := c.Contacts(ctx, "ann", now, ContactLimit)
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}

	// ann@ (6) ranks first; annette@ (3); annold@ (1.5); anna@ (1).
	// bob@ is excluded: it does not start with "ann".
	want := []string{addr("ann"), addr("annette"), addr("annold"), addr("anna")}
	if len(got) != len(want) {
		t.Fatalf("Contacts(\"ann\") returned %d results, want %d (%+v)", len(got), len(want), got)
	}

	for i, a := range want {
		if got[i].Addr != a {
			t.Errorf("result %d = %q, want %q (full %+v)", i, got[i].Addr, a, got)
		}
	}

	// The decayed score halves every half-life (annold@: 6 x 0.5^2 = 1.5).
	if s := got[2].Score; s < 1.4 || s > 1.6 {
		t.Errorf("aged contact score = %v, want ~1.5", s)
	}

	// Empty query is an empty list.
	empty, err := c.Contacts(ctx, "  ", now, ContactLimit)
	if err != nil {
		t.Fatalf("Contacts(empty): %v", err)
	}

	if len(empty) != 0 {
		t.Errorf("empty query returned %d results, want 0", len(empty))
	}

	// The limit caps results at ten.
	for i := 0; i < 15; i++ {
		record("Li", addr(fmt.Sprintf("li%d", i)), 1, 0, now)
	}

	capped, err := c.Contacts(ctx, "li", now, ContactLimit)
	if err != nil {
		t.Fatalf("Contacts(limit): %v", err)
	}

	if len(capped) != ContactLimit {
		t.Errorf("Contacts returned %d, want the %d cap", len(capped), ContactLimit)
	}
}

// TestContactsLiteralWildcard proves a '%' in the query matches a literal '%'
// and is not treated as an SQL wildcard (it would otherwise match everything).
func TestContactsLiteralWildcard(t *testing.T) {
	t.Parallel()

	ctx := context.Background()
	c := openTestCache(t)
	now := time.Unix(1_700_000_000, 0).UTC()

	weird := "a%b@" + "example.test"
	plain := "ab@" + "example.test"

	if err := c.RecordAddresses(ctx, []Address{{Name: "weird", Addr: weird}}, true, now); err != nil {
		t.Fatalf("RecordAddresses: %v", err)
	}

	if err := c.RecordAddresses(ctx, []Address{{Name: "plain", Addr: plain}}, true, now); err != nil {
		t.Fatalf("RecordAddresses: %v", err)
	}

	got, err := c.Contacts(ctx, "a%", now, ContactLimit)
	if err != nil {
		t.Fatalf("Contacts: %v", err)
	}

	if len(got) != 1 || got[0].Addr != weird {
		t.Errorf("Contacts(\"a%%\") = %+v, want only the literal-percent address", got)
	}
}
