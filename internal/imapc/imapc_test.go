package imapc

import (
	"testing"

	"github.com/google/go-cmp/cmp"
)

// TestCheckRequired is the SPEC.md §6.4 gate table: exactly one of rev1/rev2,
// and exactly one of MOVE/UIDPLUS.
func TestCheckRequired(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		caps Capabilities
		ok   bool
	}{
		{"rev1 + move", Capabilities{Rev1: true, Move: true}, true},
		{"rev1 + uidplus", Capabilities{Rev1: true, UIDPlus: true}, true},
		{"rev1 + both", Capabilities{Rev1: true, Move: true, UIDPlus: true}, true},
		{"rev2 + move", Capabilities{Rev2: true, Move: true}, true},
		{"rev2 implies move/uidplus", Capabilities{Rev2: true}, true},
		{"rev2 alone via fromRaw", fromRaw([]string{"IMAP4rev2"}), true},
		{"rev1 only", Capabilities{Rev1: true}, false},
		{"move only, no rev", Capabilities{Move: true, UIDPlus: true}, false},
		{"rev1 neither move nor uidplus", Capabilities{Rev1: true, Idle: true, Condstore: true}, false},
		{"empty", Capabilities{}, false},
		{"extras do not help", Capabilities{Rev1: true, Idle: true, SpecialUse: true, Qresync: true}, false},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			err := CheckRequired(tt.caps)
			if tt.ok && err != nil {
				t.Fatalf("CheckRequired(%+v) = %v, want nil", tt.caps, err)
			}

			if !tt.ok && err == nil {
				t.Fatalf("CheckRequired(%+v) = nil, want ErrMissingCapability", tt.caps)
			}
		})
	}
}

// TestFromRaw checks the raw-token derivation: flags map to booleans, raw is
// sorted, and rev2 folds in MOVE/UIDPLUS.
func TestFromRaw(t *testing.T) {
	t.Parallel()

	got := fromRaw([]string{
		"IMAP4rev1", "IDLE", "CONDSTORE", "QRESYNC", "SPECIAL-USE", "MOVE",
	})

	want := Capabilities{
		Rev1:       true,
		Idle:       true,
		Condstore:  true,
		Qresync:    true,
		SpecialUse: true,
		Move:       true,
		Raw:        []string{"CONDSTORE", "IDLE", "IMAP4rev1", "MOVE", "QRESYNC", "SPECIAL-USE"},
	}

	if diff := cmp.Diff(want, got); diff != "" {
		t.Fatalf("fromRaw mismatch (-want +got):\n%s", diff)
	}
}

// TestFromRawRev2Implies proves a rev2 server passes the gate even without the
// MOVE/UIDPLUS tokens, and that Raw stays the bare advertised list.
func TestFromRawRev2Implies(t *testing.T) {
	t.Parallel()

	got := fromRaw([]string{"IMAP4rev2"})
	if !got.Move || !got.UIDPlus {
		t.Fatalf("rev2 did not imply MOVE/UIDPLUS: %+v", got)
	}

	if diff := cmp.Diff([]string{"IMAP4rev2"}, got.Raw); diff != "" {
		t.Fatalf("Raw should stay the advertised list: %s", diff)
	}

	if err := CheckRequired(got); err != nil {
		t.Fatalf("CheckRequired(rev2) = %v, want nil", err)
	}
}

// TestFromRawUIDPLUSOnly proves a minimal server (UIDPLUS and nothing else) is
// accepted, matching the "minimal" interop profile (SPEC.md §19.2).
func TestFromRawUIDPLUSOnly(t *testing.T) {
	t.Parallel()

	got := fromRaw([]string{"IMAP4rev1", "UIDPLUS"})
	if !got.UIDPlus || got.Move {
		t.Fatalf("unexpected derivation: %+v", got)
	}

	if err := CheckRequired(got); err != nil {
		t.Fatalf("minimal server refused: %v", err)
	}
}

// TestSecurityValid checks the three known modes.
func TestSecurityValid(t *testing.T) {
	t.Parallel()

	valid := []Security{SecurityTLS, SecurityStartTLS, SecurityNone}
	for _, s := range valid {
		if !s.Valid() {
			t.Errorf("%q.Valid() = false, want true", s)
		}
	}

	for _, s := range []Security{"", "ssl", "plain"} {
		if s.Valid() {
			t.Errorf("%q.Valid() = true, want false", s)
		}
	}
}
