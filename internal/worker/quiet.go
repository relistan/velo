package worker

import (
	"time"

	"velo/internal/store"
)

// A sync pass learns every folder's STATUS (UIDVALIDITY, UIDNEXT, MESSAGES,
// UNSEEN and, with CONDSTORE, HIGHESTMODSEQ) in one cheap command before it
// touches any folder (SPEC §9.3 step 1). If a folder's STATUS is the one its last
// completed resync and ingest ran against, nothing happened to it since: no mail
// arrived (UIDNEXT, MESSAGES), none was expunged (MESSAGES), and no flag changed
// (HIGHESTMODSEQ; without CONDSTORE only UNSEEN can tell). The pass then skips
// that folder's SELECT, flag FETCH and expunge SEARCH, which is most of its cost
// on a mailbox where one folder at a time is active.
//
// The record is in memory only, written after a folder's work succeeds. A failed
// pass therefore never marks the folder it died in, a restart does one full pass,
// and clearing the cache (which stops the worker) cannot leave a stale record.

const (
	// quietRecheckModSeq bounds how long a folder is skipped when the server
	// reports HIGHESTMODSEQ. The signature is then reliable, so this is only a
	// safety net against a server that fails to advance it.
	quietRecheckModSeq = time.Hour
	// quietRecheckPlain bounds it without CONDSTORE, where a flag change that
	// leaves UNSEEN as it was (starred, answered, a keyword) is invisible to
	// STATUS and is found by the periodic full resync instead.
	quietRecheckPlain = 10 * time.Minute
)

// folderSig is the STATUS snapshot a folder was last synced against.
type folderSig struct {
	uidValidity   uint32
	uidNext       uint32
	highestModSeq uint64
	total         int
	unread        int
}

// folderDone records a folder's last completed resync and ingest.
type folderDone struct {
	sig folderSig
	at  time.Time
}

// sigOf reads the snapshot a pass just saved on the folder row (syncFolders
// writes the fresh STATUS before any folder is touched). HIGHESTMODSEQ counts only
// on a server that offers CONDSTORE, the same test resyncFlags applies; otherwise
// it is dropped so a stray value cannot make the snapshot look more reliable than
// it is.
func sigOf(f store.CachedFolder, condstore bool) folderSig {
	sig := folderSig{
		uidValidity: f.UIDValidity,
		uidNext:     f.UIDNext,
		total:       f.Total,
		unread:      f.Unread,
	}

	if condstore {
		sig.highestModSeq = f.HighestModSeq
	}

	return sig
}

// folderQuiet reports whether f's resync and new-mail ingest can be skipped this
// pass. A folder never synced by this worker, or whose STATUS failed (no
// UIDVALIDITY or UIDNEXT), or whose STATUS moved, is never quiet.
func (w *worker) folderQuiet(f store.CachedFolder, now time.Time, condstore bool) bool {
	done, ok := w.folderDone[f.ID]
	if !ok {
		return false
	}

	sig := sigOf(f, condstore)
	if sig != done.sig || sig.uidValidity == 0 || sig.uidNext == 0 {
		return false
	}

	recheck := quietRecheckPlain
	if condstore && sig.highestModSeq != 0 {
		recheck = quietRecheckModSeq
	}

	return now.Sub(done.at) < recheck
}

// markFolderDone records that f's resync and ingest completed against its current
// STATUS. An unselectable folder was not actually synced, so it is not recorded.
func (w *worker) markFolderDone(f store.CachedFolder, now time.Time, condstore bool) {
	if _, skipped := w.unselectable[f.Name]; skipped {
		delete(w.folderDone, f.ID)

		return
	}

	w.folderDone[f.ID] = folderDone{sig: sigOf(f, condstore), at: now}
}
