package mailbox_test

import (
	"testing"

	"velo/internal/mailbox"
)

// TestAssignRoles pins SPEC §8.1: an attribute beats a name, every name alias
// maps, top-level and INBOX-nested names match, \All is attribute-only,
// overrides win, and the precedence tie (override > attribute > name >
// top-level > lexicographic) resolves deterministically.
func TestAssignRoles(t *testing.T) {
	t.Parallel()

	cases := []struct {
		name      string
		folders   []mailbox.Folder
		overrides map[string]string
		want      map[string]string
	}{
		{
			name: "attribute beats name",
			folders: []mailbox.Folder{
				{Name: "Gesendet", Attributes: []string{"\\Sent"}},
				{Name: "Sent"},
			},
			want: map[string]string{mailbox.RoleSent: "Gesendet"},
		},
		{
			name: "name aliases",
			folders: []mailbox.Folder{
				{Name: "Sent Items"},
				{Name: "Drafts"},
				{Name: "Deleted Messages"},
				{Name: "Junk E-mail"},
				{Name: "Archives"},
				{Name: "INBOX"},
			},
			want: map[string]string{
				mailbox.RoleSent:    "Sent Items",
				mailbox.RoleDrafts:  "Drafts",
				mailbox.RoleTrash:   "Deleted Messages",
				mailbox.RoleJunk:    "Junk E-mail",
				mailbox.RoleArchive: "Archives",
				mailbox.RoleInbox:   "INBOX",
			},
		},
		{
			name: "inbox-nested names",
			folders: []mailbox.Folder{
				{Name: "INBOX/Sent"},
				{Name: "INBOX/Trash"},
			},
			want: map[string]string{
				mailbox.RoleSent:  "INBOX/Sent",
				mailbox.RoleTrash: "INBOX/Trash",
			},
		},
		{
			name: "nested deeper than one level is not matched",
			folders: []mailbox.Folder{
				{Name: "INBOX/Sent/2020"},
			},
			want: map[string]string{},
		},
		{
			name: "all is attribute-only",
			folders: []mailbox.Folder{
				{Name: "All Mail"},
				{Name: "Everything", Attributes: []string{"\\All"}},
			},
			want: map[string]string{mailbox.RoleAll: "Everything"},
		},
		{
			name: "unknown name no role",
			folders: []mailbox.Folder{
				{Name: "Projects"},
			},
			want: map[string]string{},
		},
		{
			name: "override wins over attribute and name",
			folders: []mailbox.Folder{
				{Name: "ServerSent", Attributes: []string{"\\Sent"}},
				{Name: "Sent"},
			},
			overrides: map[string]string{mailbox.RoleSent: "Sent"},
			want:      map[string]string{mailbox.RoleSent: "Sent"},
		},
		{
			name: "override naming a missing folder is ignored",
			folders: []mailbox.Folder{
				{Name: "Sent"},
			},
			overrides: map[string]string{mailbox.RoleSent: "Nope"},
			want:      map[string]string{mailbox.RoleSent: "Sent"},
		},
		{
			name: "attribute beats a name across folders",
			folders: []mailbox.Folder{
				{Name: "Sent"},
				{Name: "Outbox", Attributes: []string{"\\Sent"}},
			},
			want: map[string]string{mailbox.RoleSent: "Outbox"},
		},
		{
			// The attribute candidate ("Zzz") loses the lexicographic tie-break
			// on its own: "sent" < "zzz". Only the attribute tier can elect it,
			// so this case fails if attribute precedence is flattened into the
			// name tier (review B2).
			name: "attribute wins even when it loses the name tie-break",
			folders: []mailbox.Folder{
				{Name: "Sent"},
				{Name: "Zzz", Attributes: []string{"\\Sent"}},
			},
			want: map[string]string{mailbox.RoleSent: "Zzz"},
		},
		{
			// An override naming a \Noselect folder is ignored (doc'd behavior,
			// review note 3), so the selectable name candidate wins.
			name: "override naming a noselect folder is ignored",
			folders: []mailbox.Folder{
				{Name: "Locked", Attributes: []string{"\\Noselect"}},
				{Name: "Sent"},
			},
			overrides: map[string]string{mailbox.RoleSent: "Locked"},
			want:      map[string]string{mailbox.RoleSent: "Sent"},
		},
		{
			name: "top-level beats INBOX-nested in the name tier",
			folders: []mailbox.Folder{
				{Name: "INBOX/Archive"},
				{Name: "Archive"},
			},
			want: map[string]string{mailbox.RoleArchive: "Archive"},
		},
		{
			name: "lexicographic tie-break in the name tier",
			folders: []mailbox.Folder{
				{Name: "Sent Messages"},
				{Name: "Sent Items"},
			},
			want: map[string]string{mailbox.RoleSent: "Sent Items"},
		},
		{
			name: "noselect never takes a role",
			folders: []mailbox.Folder{
				{Name: "Archive", Attributes: []string{"\\Noselect"}},
				{Name: "Archives"},
			},
			want: map[string]string{mailbox.RoleArchive: "Archives"},
		},
		{
			name: "case-insensitive name match",
			folders: []mailbox.Folder{
				{Name: "sEnT"},
			},
			want: map[string]string{mailbox.RoleSent: "sEnT"},
		},
	}

	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			t.Parallel()

			got := mailbox.AssignRoles(tc.folders, tc.overrides)

			if len(got) != len(tc.want) {
				t.Fatalf("AssignRoles = %v, want %v", got, tc.want)
			}

			for role, name := range tc.want {
				if got[role] != name {
					t.Errorf("role %q = %q, want %q (full: %v)", role, got[role], name, got)
				}
			}
		})
	}
}

// TestAssignRolesEmpty proves nil/empty input yields an empty map, never nil.
func TestAssignRolesEmpty(t *testing.T) {
	t.Parallel()

	if got := mailbox.AssignRoles(nil, nil); got == nil || len(got) != 0 {
		t.Fatalf("AssignRoles(nil) = %v, want empty non-nil map", got)
	}
}
