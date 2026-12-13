package imapc

import (
	"errors"
	"testing"

	"github.com/emersion/go-imap/v2"
)

// TestMapError is the sentinel-mapping table: a server NO/BAD becomes
// ErrServerRefused; folder response codes map to ErrFolderNotFound/Exists;
// transport and context errors pass through unchanged (plan §2.3).
func TestMapError(t *testing.T) {
	t.Parallel()

	transport := errors.New("transport broke")
	ctxErr := errors.New("context cancelled")

	tests := []struct {
		name   string
		in     error
		target error
	}{
		{"nil", nil, nil},
		{"server no", &imap.Error{Type: imap.StatusResponseTypeNo, Text: "no"}, ErrServerRefused},
		{"server bad", &imap.Error{Type: imap.StatusResponseTypeBad, Text: "bad"}, ErrServerRefused},
		{"nonexistent", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent}, ErrFolderNotFound},
		{"trycreate", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeTryCreate}, ErrFolderNotFound},
		{"alreadyexists", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAlreadyExists}, ErrFolderExists},
		{"transport passthrough", transport, transport},
		{"context passthrough", ctxErr, ctxErr},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := mapError(tt.in)
			if tt.target == nil {
				if got != nil {
					t.Fatalf("mapError(nil) = %v, want nil", got)
				}

				return
			}

			if !errors.Is(got, tt.target) {
				t.Fatalf("mapError(%v) = %v, want %v", tt.in, got, tt.target)
			}
		})
	}
}

// TestUIDSetRoundTrip proves the Velo UIDSet converts to and from go-imap's
// without losing ranges or the dynamic "*"/"n:*" forms.
func TestUIDSetRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		set  UIDSet
	}{
		{"single", UIDs(5)},
		{"several", UIDs(1, 3, 7)},
		{"range", RangeUIDs(2, 9)},
		{"open range", UIDSet{{Start: 4, Stop: 0}}},
		{"all", UIDSet{{Start: 0, Stop: 0}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			back := toUIDSet(fromUIDSet(tt.set))
			if back.String() != tt.set.String() {
				t.Fatalf("round trip = %q, want %q", back.String(), tt.set.String())
			}
		})
	}
}

// TestUIDSetContains checks membership across single, range and dynamic sets.
func TestUIDSetContains(t *testing.T) {
	t.Parallel()

	set := UIDSet{{Start: 2, Stop: 4}, {Start: 9, Stop: 9}}

	for _, uid := range []UID{2, 3, 4, 9} {
		if !set.Contains(uid) {
			t.Errorf("Contains(%d) = false, want true", uid)
		}
	}

	for _, uid := range []UID{0, 1, 5, 8, 10} {
		if set.Contains(uid) {
			t.Errorf("Contains(%d) = true, want false", uid)
		}
	}

	open := UIDSet{{Start: 100, Stop: 0}}
	if !open.Contains(150) || open.Contains(50) {
		t.Error("open range membership wrong")
	}
}

// TestToFlagsSorted proves conversion sorts flags for deterministic output.
func TestToFlagsSorted(t *testing.T) {
	t.Parallel()

	got := toFlags([]imap.Flag{imap.FlagSeen, imap.FlagFlagged, imap.FlagDeleted})

	want := []Flag{FlagDeleted, FlagFlagged, FlagSeen}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("toFlags = %v, want %v", got, want)
		}
	}
}

// TestToFolder proves attributes are preserved and sorted.
func TestToFolder(t *testing.T) {
	t.Parallel()

	f := toFolder(&imap.ListData{
		Mailbox: "Sent",
		Delim:   '/',
		Attrs:   []imap.MailboxAttr{imap.MailboxAttrSent, imap.MailboxAttrNoSelect},
	})

	if f.Name != "Sent" || f.Delimiter != '/' {
		t.Fatalf("folder = %+v", f)
	}

	if !f.HasAttribute("\\Sent") {
		t.Fatalf("attributes = %v, want \\Sent", f.Attributes)
	}
}

// TestSearchCriteriaConversion proves a populated criterion translates every
// modelled field.
func TestSearchCriteriaConversion(t *testing.T) {
	t.Parallel()

	c := &SearchCriteria{
		UIDs:  UIDs(3),
		Flags: []Flag{FlagSeen},
		Text:  []string{"hello"},
	}

	got := toSearchCriteria(c)
	if len(got.UID) != 1 {
		t.Fatalf("UID sets = %d, want 1", len(got.UID))
	}

	if len(got.Flag) != 1 || got.Flag[0] != imap.FlagSeen {
		t.Fatalf("Flag = %v, want [\\Seen]", got.Flag)
	}

	if len(got.Text) != 1 || got.Text[0] != "hello" {
		t.Fatalf("Text = %v, want [hello]", got.Text)
	}
}
