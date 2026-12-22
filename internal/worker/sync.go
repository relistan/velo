package worker

import (
	"context"
	"errors"
	"strings"

	"velo/internal/imapc"
	"velo/internal/mailbox"
	"velo/internal/store"
)

// syncFolders runs the §9.3 step-1 pass: LIST (with SPECIAL-USE where
// advertised), a per-folder STATUS, then upsert the cache folders, derive their
// hierarchy and delete folders that vanished from a *successful* listing. Roles
// are assigned from the listing plus the user's overrides (SPEC §8.1).
//
// A LIST failure returns the error untouched so the caller retries with
// backoff; nothing is written, so the cache is never partially reconciled. A
// STATUS failure on one folder is tolerated: its counters are left at zero.
func (w *worker) syncFolders(ctx context.Context, sess imapc.Session) error {
	caps := sess.Capabilities()

	w.yieldSync()

	// Flush pending server updates before reading STATUS. A connection that
	// still holds a folder selected can otherwise be served a stale STATUS for
	// that folder after another client appends to it (Dovecot does this), and
	// the quiet-folder check would skip the change for the whole pass.
	if err := sess.Noop(ctx); err != nil {
		return err
	}

	list, err := sess.List(ctx, &imapc.ListOptions{SpecialUse: caps.SpecialUse})
	if err != nil {
		return err
	}

	overrides, err := w.cfg.Roles.FolderRoles(ctx, w.params.UserID)
	if err != nil {
		return err
	}

	roles := assignRoles(list, overrides)

	w.unselectable = make(map[string]struct{})

	// The role table is role -> name; invert it so each folder can find its
	// own role in O(1).
	roleByName := make(map[string]string, len(roles))
	for role, name := range roles {
		roleByName[name] = role
	}

	existing, err := w.cache.Folders(ctx)
	if err != nil {
		return err
	}

	byName := make(map[string]store.CachedFolder, len(existing))
	for _, f := range existing {
		byName[f.Name] = f
	}

	// Upsert every listed folder. SaveFolder keeps the row id stable for an
	// existing folder so a UIDVALIDITY change updates in place (011 records the
	// new value; 012 reconciles messages). Names are unique per parent in the
	// schema.
	saved := make(map[string]store.CachedFolder, len(list))

	for _, f := range list {
		var counters counterData
		if cannotSelect(f) {
			w.unselectable[f.Name] = struct{}{}
		} else {
			w.yieldSync()
			counters = w.folderStatus(ctx, sess, f.Name)
		}

		cf := store.CachedFolder{
			Name:          f.Name,
			Delim:         string(f.Delimiter),
			Role:          rolePtr(roleByName[f.Name]),
			UIDValidity:   counters.uidValidity,
			UIDNext:       counters.uidNext,
			HighestModSeq: counters.highestModSeq,
			Total:         counters.total,
			Unread:        counters.unread,
		}

		if prior, ok := byName[f.Name]; ok {
			cf.ID = prior.ID
			cf.ParentID = prior.ParentID
			cf.OldestSyncedUID = prior.OldestSyncedUID

			// §9.3 step 2: a changed UIDVALIDITY invalidates the folder's
			// messages. Drop them (keeping threads and refs so keys stay stable)
			// and reset the backfill cursor rather than carrying it forward.
			if uidValidityChanged(prior, counters) {
				if err := w.cache.DropFolderMessages(ctx, prior.ID); err != nil {
					return err
				}

				cf.OldestSyncedUID = 0
			}
		}

		id, err := w.cache.SaveFolder(ctx, cf)
		if err != nil {
			return err
		}

		cf.ID = id
		saved[f.Name] = cf
	}

	// Derive the hierarchy after every row exists, so a parent id never dangles
	// (the parent exists in `saved` before we link the child).
	if err := w.applyHierarchy(ctx, list, saved); err != nil {
		return err
	}

	// Only a successful LIST reaches here, so the cache's folder set can now be
	// reconciled: delete anything the server no longer lists (SPEC §9.3).
	return w.deleteVanished(ctx, existing, saved)
}

// counterData is the STATUS slice persisted for one folder.
type counterData struct {
	uidValidity   uint32
	uidNext       uint32
	highestModSeq uint64
	total         int
	unread        int
}

// cannotSelect reports whether LIST marks a folder as one the server will not
// open: \Noselect, or \NonExistent (RFC 5258), which is how a container such as
// Gmail's "[Gmail]" can be listed.
func cannotSelect(f imapc.Folder) bool {
	return f.HasAttribute("\\Noselect") || f.HasAttribute("\\NonExistent")
}

// folderStatus reads one folder's STATUS. A refusal is tolerated (zeros) rather
// than aborting the pass, because one unselectable or transiently-failing folder
// must not block the rest (plan-review note 1).
func (w *worker) folderStatus(ctx context.Context, sess imapc.Session, name string) counterData {
	st, err := sess.Status(ctx, name)
	if err != nil {
		if errors.Is(err, imapc.ErrFolderNotFound) {
			// The server listed it but cannot open it; do not SELECT it again
			// this pass (resync, ingest and backfill each would).
			w.markUnselectable(name)
		}

		w.log.Warn("worker: folder status failed", "user_hash", w.hash, "folder", name, "error", err)

		return counterData{}
	}

	out := counterData{uidValidity: st.UIDValidity, uidNext: uint32(st.UIDNext), highestModSeq: st.HighestModSeq}
	if st.NumMessages != nil {
		out.total = int(*st.NumMessages)
	}

	if st.NumUnseen != nil {
		out.unread = int(*st.NumUnseen)
	}

	return out
}

// applyHierarchy sets parent_id for every folder from the server delimiter,
// linking only to a parent present in this listing so nothing dangles. A folder
// whose parent is absent is left (or made) top-level, so a surviving child never
// points at a parent that is about to be deleted (plan-review note 5).
func (w *worker) applyHierarchy(ctx context.Context, list []imapc.Folder, saved map[string]store.CachedFolder) error {
	for _, f := range list {
		parent, _ := mailbox.SplitParent(f.Name, f.Delimiter)

		cf := saved[f.Name]

		var desired *int64
		if parent != "" {
			if parentFolder, ok := saved[parent]; ok {
				id := parentFolder.ID
				desired = &id
			}
		}

		if sameParent(cf.ParentID, desired) {
			continue
		}

		cf.ParentID = desired

		if _, err := w.cache.SaveFolder(ctx, cf); err != nil {
			return err
		}

		saved[f.Name] = cf
	}

	return nil
}

// sameParent reports whether two optional parent ids are equal.
func sameParent(a, b *int64) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}

	return *a == *b
}

// deleteVanished removes cache folders whose names are absent from the
// successful listing, leaf-first so a surviving child never loses its parent to
// a cascade (plan-review note 5). It never touches role overrides in velo.db.
func (w *worker) deleteVanished(ctx context.Context, existing []store.CachedFolder, saved map[string]store.CachedFolder) error {
	vanished := make([]store.CachedFolder, 0, len(existing))

	for _, f := range existing {
		if _, ok := saved[f.Name]; !ok {
			vanished = append(vanished, f)
		}
	}

	sortDeepestFirst(vanished)

	for _, f := range vanished {
		if err := w.cache.DeleteFolder(ctx, f.ID); err != nil {
			return err
		}
	}

	return nil
}

// rolePtr returns a *string for a non-empty role, nil otherwise (the schema's
// "no role").
func rolePtr(role string) *string {
	if role == "" {
		return nil
	}

	return &role
}

// assignRoles maps the listing onto mailbox.Folder and asks the pure package for
// the role table.
func assignRoles(list []imapc.Folder, overrides map[string]string) map[string]string {
	folders := make([]mailbox.Folder, 0, len(list))
	for _, f := range list {
		folders = append(folders, mailbox.Folder{Name: f.Name, Attributes: f.Attributes})
	}

	return mailbox.AssignRoles(folders, overrides)
}

// sortDeepestFirst orders folders so a child sorts before its parent: more
// delimiter occurrences first, then by name for determinism.
func sortDeepestFirst(folders []store.CachedFolder) {
	for i := 1; i < len(folders); i++ {
		for j := i; j > 0 && deeper(folders[j], folders[j-1]); j-- {
			folders[j], folders[j-1] = folders[j-1], folders[j]
		}
	}
}

// deeper reports whether a is deeper in the hierarchy than b.
func deeper(a, b store.CachedFolder) bool {
	da, db := depth(a), depth(b)
	if da != db {
		return da > db
	}

	return a.Name < b.Name
}

// depth counts the delimiter occurrences in a folder's name.
func depth(f store.CachedFolder) int {
	if f.Delim == "" {
		return 0
	}

	return strings.Count(f.Name, f.Delim)
}

// uidValidityChanged reports whether a folder's UIDVALIDITY moved between passes.
// A zero on either side is unknown (a refused STATUS or a fresh row) and never
// counts as a change, so a transient STATUS failure does not wipe the cache.
func uidValidityChanged(prior store.CachedFolder, counters counterData) bool {
	return prior.UIDValidity != 0 && counters.uidValidity != 0 && prior.UIDValidity != counters.uidValidity
}
