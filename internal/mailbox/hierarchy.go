package mailbox

import "strings"

// SplitParent splits a full folder name into its parent folder name and final
// segment under delim (SPEC §8.1, P5). A top-level name has an empty parent. The
// split is on the server's delimiter, so Velo follows the server's hierarchy
// rather than inventing one.
//
// An empty delim or a name with no delimiter returns ("", full). The last
// delimiter separates the parent from the base, so "INBOX/Sub/Deep" under '/'
// yields ("INBOX/Sub", "Deep"). A trailing delimiter yields an empty base; the
// worker never lists such names from a real server, so the shape is conservative
// rather than clever.
func SplitParent(full string, delim rune) (parent, base string) {
	if delim == 0 || full == "" {
		return "", full
	}

	sep := string(delim)
	if i := strings.LastIndex(full, sep); i >= 0 {
		return full[:i], full[i+len(sep):]
	}

	return "", full
}
