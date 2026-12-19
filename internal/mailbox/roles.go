package mailbox

import "strings"

// Role names (SPEC §8.1). They must equal store.Role*; the worker pins that
// with a test, since this package stays store-free.
const (
	RoleInbox   = "inbox"
	RoleSent    = "sent"
	RoleDrafts  = "drafts"
	RoleTrash   = "trash"
	RoleJunk    = "junk"
	RoleArchive = "archive"
	RoleAll     = "all"
)

// Folder is the slice of an IMAP LIST result role assignment needs: the folder
// name and its raw attributes (e.g. "\Sent", "\Noselect"). The worker maps
// imapc.Folder onto it, so this package never imports imapc.
type Folder struct {
	Name       string
	Attributes []string
}

// AssignRoles returns folder name -> role for every folder that has one
// (SPEC §8.1). Role strings are the Role* constants above. A folder gets at
// most one role and each role at most one folder; \Noselect folders never take
// a role.
//
// Precedence: overrides win, then a SPECIAL-USE attribute, then a name; within a
// tier a top-level folder beats one nested under INBOX, then the
// lexicographically smaller (case-insensitive) name wins. An override that names
// a folder the server does not have is ignored.
func AssignRoles(folders []Folder, overrides map[string]string) map[string]string {
	out := make(map[string]string)

	if len(folders) == 0 {
		return out
	}

	byName := make(map[string]Folder, len(folders))
	for _, f := range folders {
		byName[strings.ToLower(f.Name)] = f
	}

	used := make(map[string]bool, len(folders))

	// 1. Overrides (deterministic role order). An override naming a missing or
	//    unselectable folder is ignored.
	for _, role := range roleOrder() {
		name, ok := overrides[role]
		if !ok {
			continue
		}

		f, ok := byName[strings.ToLower(name)]
		if !ok || !selectable(f) {
			continue
		}

		key := strings.ToLower(f.Name)
		if used[key] {
			continue
		}

		out[role] = f.Name
		used[key] = true
	}

	// 2. Attribute, then name, for every role an override did not fill.
	for _, role := range roleOrder() {
		if _, done := out[role]; done {
			continue
		}

		name := bestCandidate(folders, role, used)
		if name == "" {
			continue
		}

		out[role] = name
		used[strings.ToLower(name)] = true
	}

	return out
}

// bestCandidate picks the folder that should take role among the unassigned
// ones, or "" if none qualifies. It applies the plan's tie-break: attribute >
// name, then top-level over INBOX-nested, then smaller name.
func bestCandidate(folders []Folder, role string, used map[string]bool) string {
	best := ""
	bestRank := candidateRank{}

	for _, f := range folders {
		if used[strings.ToLower(f.Name)] || !selectable(f) {
			continue
		}

		cat := 0
		switch {
		case attributeRole(f) == role:
			cat = 2
		case attributeRole(f) == "" && nameRole(f.Name) == role:
			cat = 1
		default:
			continue
		}

		r := candidateRank{category: cat, topLevel: !nestedInInbox(f.Name), name: strings.ToLower(f.Name)}
		if best == "" || r.better(bestRank) {
			best = f.Name
			bestRank = r
		}
	}

	return best
}

// candidateRank is the ordering key for a role candidate. A higher category
// (attribute over name) and a top-level folder sort ahead; a smaller name
// breaks the remaining tie.
type candidateRank struct {
	category int
	topLevel bool
	name     string
}

// better reports whether r sorts ahead of other.
func (r candidateRank) better(other candidateRank) bool {
	if r.category != other.category {
		return r.category > other.category
	}

	if r.topLevel != other.topLevel {
		return r.topLevel
	}

	return r.name < other.name
}

// attributeRole returns the role a folder's SPECIAL-USE attributes imply, or "".
// A folder with several role attributes resolves by the fixed role order so the
// result is deterministic.
func attributeRole(f Folder) string {
	for _, role := range roleOrder() {
		if hasAttribute(f, attributeName(role)) {
			return role
		}
	}

	return ""
}

// nameRole returns the role a folder's name implies, or "". Names are matched
// case-insensitively at the top level or directly under INBOX (SPEC §8.1); the
// \All role has no name.
func nameRole(name string) string {
	base, nested := stripInboxPrefix(name)

	switch strings.ToLower(base) {
	case "inbox":
		if nested {
			return ""
		}

		return RoleInbox
	case "sent", "sent items", "sent messages", "sent mail":
		return RoleSent
	case "drafts":
		return RoleDrafts
	case "trash", "deleted items", "deleted messages", "bin":
		return RoleTrash
	case "junk", "spam", "junk e-mail", "junk email":
		return RoleJunk
	case "archive", "archives":
		return RoleArchive
	default:
		return ""
	}
}

// stripInboxPrefix removes an "INBOX" parent prefix (INBOX. or INBOX/) and
// reports whether it did, so a folder nested under INBOX is matched only on its
// immediate name ("INBOX/Sent" -> "Sent") and a deeper one is not matched at
// all ("INBOX/Sent/2020" -> "Sent/2020").
func stripInboxPrefix(name string) (base string, nested bool) {
	for _, sep := range []string{".", "/"} {
		prefix := "INBOX" + sep
		if len(name) > len(prefix) && strings.EqualFold(name[:len(prefix)], prefix) {
			return name[len(prefix):], true
		}
	}

	return name, false
}

// nestedInInbox reports whether name sits under an INBOX parent.
func nestedInInbox(name string) bool {
	_, nested := stripInboxPrefix(name)

	return nested
}

// selectable reports whether a folder can be selected; a \Noselect folder
// cannot, so it never takes a role.
func selectable(f Folder) bool {
	return !hasAttribute(f, "\\Noselect")
}

// hasAttribute reports a case-insensitive attribute match.
func hasAttribute(f Folder, attr string) bool {
	for _, a := range f.Attributes {
		if strings.EqualFold(a, attr) {
			return true
		}
	}

	return false
}

// attributeName maps a role to its SPECIAL-USE attribute.
func attributeName(role string) string {
	switch role {
	case RoleInbox:
		return "\\Inbox"
	case RoleSent:
		return "\\Sent"
	case RoleDrafts:
		return "\\Drafts"
	case RoleTrash:
		return "\\Trash"
	case RoleJunk:
		return "\\Junk"
	case RoleArchive:
		return "\\Archive"
	case RoleAll:
		return "\\All"
	default:
		return ""
	}
}

// roleOrder is the fixed role order used for deterministic iteration. It is a
// function, not a package variable, so the package stays global-free.
func roleOrder() []string {
	return []string{RoleInbox, RoleSent, RoleDrafts, RoleTrash, RoleJunk, RoleArchive, RoleAll}
}
