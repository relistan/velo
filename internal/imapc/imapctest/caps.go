package imapctest

import "velo/internal/imapc"

// The scripted capability sets of TESTING.md §5.1. A server with none of MOVE
// or UIDPLUS is the one CheckRequired must refuse.

// FullCapabilities is a fully featured server (the "full" interop profile).
func FullCapabilities() imapc.Capabilities {
	return imapc.Capabilities{
		Rev1:       true,
		Move:       true,
		UIDPlus:    true,
		Idle:       true,
		Condstore:  true,
		Qresync:    true,
		SpecialUse: true,
		Raw:        []string{"CONDSTORE", "IDLE", "IMAP4rev1", "MOVE", "QRESYNC", "SPECIAL-USE", "UIDPLUS"},
	}
}

// MinimalCapabilities is a server with only UIDPLUS beyond rev1 (the "minimal"
// interop profile), which passes the gate.
func MinimalCapabilities() imapc.Capabilities {
	return imapc.Capabilities{
		Rev1:    true,
		UIDPlus: true,
		Raw:     []string{"IMAP4rev1", "UIDPLUS"},
	}
}

// GmailCapabilities is a Gmail-like server: MOVE and UIDPLUS plus the Gmail
// extension token.
func GmailCapabilities() imapc.Capabilities {
	return imapc.Capabilities{
		Rev1:       true,
		Move:       true,
		UIDPlus:    true,
		Idle:       true,
		Condstore:  true,
		SpecialUse: true,
		Raw:        []string{"CONDSTORE", "IDLE", "IMAP4rev1", "MOVE", "SPECIAL-USE", "UIDPLUS", "X-GM-EXT-1"},
	}
}

// NoMoveCapabilities is a server that has rev1 but neither MOVE nor UIDPLUS, the
// set CheckRequired must refuse (SPEC.md §6.4).
func NoMoveCapabilities() imapc.Capabilities {
	return imapc.Capabilities{
		Rev1:      true,
		Idle:      true,
		Condstore: true,
		Raw:       []string{"CONDSTORE", "IDLE", "IMAP4rev1"},
	}
}
