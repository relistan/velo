package mailbox_test

import (
	"testing"

	"velo/internal/mailbox"
)

// TestSplitParent pins the hierarchy split: top level has an empty parent, a
// nested name splits on the server delimiter, and an INBOX child splits on the
// same delimiter (SPEC §8.1, P5).
func TestSplitParent(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name       string
		full       string
		delim      rune
		wantParent string
		wantBase   string
	}{
		{"top level", "INBOX", '/', "", "INBOX"},
		{"one level slash", "INBOX/Sent", '/', "INBOX", "Sent"},
		{"two levels slash", "INBOX/Sent/2020", '/', "INBOX/Sent", "2020"},
		{"one level dot", "INBOX.Trash", '.', "INBOX", "Trash"},
		{"deep dot", "Archive.2020.Q1", '.', "Archive.2020", "Q1"},
		{"no delimiter", "Custom", '/', "", "Custom"},
		{"empty delim", "INBOX/Sent", 0, "", "INBOX/Sent"},
		{"empty name", "", '/', "", ""},
		{"trailing delim", "A/", '/', "A", ""},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			parent, base := mailbox.SplitParent(tc.full, tc.delim)
			if parent != tc.wantParent || base != tc.wantBase {
				t.Errorf("SplitParent(%q, %q) = (%q, %q), want (%q, %q)",
					tc.full, string(tc.delim), parent, base, tc.wantParent, tc.wantBase)
			}
		})
	}
}
