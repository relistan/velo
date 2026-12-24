package worker

import (
	"context"
	"errors"
	"strings"
	"testing"

	"velo/internal/compose"
	"velo/internal/imapc"
	"velo/internal/store"
)

// addr builds a test address from parts, so no literal address is in the source.
func draftAddr(local string) string { return local + "@" + "example.test" }

// draftMessage is a minimal compose state whose From is the user's own address.
func draftMessage() compose.Message {
	return compose.Message{
		From:    compose.Address{Name: "Ann Lee", Addr: draftAddr("ann")},
		To:      []compose.Address{{Name: "Bob", Addr: draftAddr("bob")}},
		Subject: "Draft subject",
		Body:    compose.Body{HTML: "<p>Draft body</p>"},
	}
}

// draftSaveHarness builds a started harness with a Drafts folder seeded, so a
// save has somewhere to append.
func draftSaveHarness(t *testing.T) *harness {
	t.Helper()

	return draftSaveHarnessWith(t, nil)
}

// draftSaveHarnessWith builds a started harness after configure runs, so a test
// can set the worker's size gates before the worker copies its config.
func draftSaveHarnessWith(t *testing.T, configure func(*harness)) *harness {
	t.Helper()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.mail.SeedFolder("Drafts", "\\Drafts")

	if configure != nil {
		configure(h)
	}

	h.start()

	return h
}

// submitDraft submits a draft job through the running worker.
func (h *harness) submitDraft(j *Job) JobResult {
	h.t.Helper()

	res, err := h.mgr.Submit(context.Background(), h.userID, j, func(ctx context.Context) error {
		return h.mgr.Ensure(ctx, h.params())
	})
	if err != nil {
		h.t.Fatalf("Submit(draft): %v", err)
	}

	return res
}

// serverDrafts returns the Drafts folder's UIDs and, per UID, its raw bytes, from
// an independent second client (P1: the server is the source of truth).
func serverDrafts(t *testing.T, h *harness) map[uint32][]byte {
	t.Helper()

	sess, err := h.mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), "Drafts", nil); err != nil {
		t.Fatalf("Select Drafts: %v", err)
	}

	found, err := sess.Search(context.Background(), &imapc.SearchCriteria{})
	if err != nil {
		t.Fatalf("Search Drafts: %v", err)
	}

	uids, _ := found.Nums()

	out := make(map[uint32][]byte, len(uids))

	for _, uid := range uids {
		msgs, ferr := sess.Fetch(context.Background(), imapc.UIDs(uid), &imapc.FetchOptions{Body: true, Flags: true})
		if ferr != nil {
			t.Fatalf("Fetch %d: %v", uid, ferr)
		}

		if len(msgs) == 1 {
			out[uint32(uid)] = msgs[0].BodyBytes
		}
	}

	return out
}

// serverDraftFlags returns one UID's flags.
func serverDraftFlags(t *testing.T, h *harness, uid uint32) []imapc.Flag {
	t.Helper()

	sess, err := h.mail.SecondClient()
	if err != nil {
		t.Fatalf("SecondClient: %v", err)
	}

	defer func() { _ = sess.Close() }()

	if _, err := sess.Select(context.Background(), "Drafts", nil); err != nil {
		t.Fatalf("Select Drafts: %v", err)
	}

	msgs, err := sess.Fetch(context.Background(), imapc.UIDs(imapc.UID(uid)), &imapc.FetchOptions{Flags: true})
	if err != nil {
		t.Fatalf("Fetch flags: %v", err)
	}

	if len(msgs) != 1 {
		t.Fatalf("fetched %d messages, want 1", len(msgs))
	}

	return msgs[0].Flags
}

// saveOne saves a draft and returns its reply.
func (h *harness) saveOne(d *DraftSave) DraftResult {
	h.t.Helper()

	res := h.submitDraft(NewDraftSaveJob(d))
	if res.Err != nil {
		h.t.Fatalf("draft save error = %v", res.Err)
	}

	if res.Draft == nil {
		h.t.Fatal("draft save returned no result")
	}

	return *res.Draft
}

// TestDraftSaveAppendsAndReplaces proves a save APPENDs one \Draft \Seen message,
// keeps the Message-ID stable across saves, and deletes the copy it replaces, so
// the server holds one draft that changes (024, plan §5, SPEC §12.1 P1).
func TestDraftSaveAppendsAndReplaces(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})

	if first.UID == 0 || first.UIDValidity == 0 {
		t.Fatalf("first save identity = %+v, want a UID and UIDVALIDITY", first)
	}

	drafts := serverDrafts(t, h)
	if len(drafts) != 1 {
		t.Fatalf("server drafts = %d, want 1", len(drafts))
	}

	flags := serverDraftFlags(t, h, first.UID)
	if !hasFlag(flags, imapc.FlagDraft) || !hasFlag(flags, imapc.FlagSeen) {
		t.Errorf("flags = %v, want \\Draft and \\Seen", flags)
	}

	// A second save reuses the Message-ID and replaces the first copy.
	m := draftMessage()
	m.Body = compose.Body{HTML: "<p>Edited body</p>"}

	second := h.saveOne(&DraftSave{
		Key:       "k1",
		Message:   m,
		Full:      true,
		MessageID: first.MessageID,
		Replace:   DraftIdentity{UID: first.UID, UIDValidity: first.UIDValidity, MessageID: first.MessageID},
	})

	if second.MessageID != first.MessageID {
		t.Errorf("second MessageID = %q, want the stable %q", second.MessageID, first.MessageID)
	}

	if second.UID == first.UID {
		t.Errorf("second UID = %d, want a new copy", second.UID)
	}

	drafts = serverDrafts(t, h)
	if len(drafts) != 1 {
		t.Fatalf("server drafts after replace = %d, want 1", len(drafts))
	}

	if _, ok := drafts[second.UID]; !ok {
		t.Errorf("server drafts = %v, want only the new UID %d", keysOf(drafts), second.UID)
	}

	if !strings.Contains(string(drafts[second.UID]), "Edited") {
		t.Errorf("server draft body did not change: %q", drafts[second.UID])
	}
}

// TestDraftConflictKeepsOtherCopy proves the two-clients path: when the copy the
// client claimed is a different message (changed Message-ID), the new save is
// appended and the other copy is left alone (SPEC §12.1, plan §5).
func TestDraftConflictKeepsOtherCopy(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	// Another client's draft, which our save must not delete.
	otherRaw := []byte("From: " + draftAddr("other") + "\r\n" +
		"To: " + draftAddr("ann") + "\r\n" +
		"Subject: Someone else's draft\r\n" +
		"Message-ID: <other-client@" + "example.test>\r\n" +
		"MIME-Version: 1.0\r\n" +
		"Content-Type: text/plain; charset=utf-8\r\n" +
		"\r\n" +
		"Their body\r\n")

	otherUID := h.mail.Append("Drafts", otherRaw, "\\Draft")

	// Our save claims that UID but a different Message-ID: the verification must
	// see the mismatch and keep the other copy.
	res := h.saveOne(&DraftSave{
		Key:     "k1",
		Message: draftMessage(),
		Full:    true,
		Replace: DraftIdentity{UID: uint32(otherUID), MessageID: "our-draft@" + "example.test"},
	})

	if !res.Duplicate {
		t.Errorf("Duplicate = false, want true (the changed copy was kept)")
	}

	drafts := serverDrafts(t, h)
	if len(drafts) != 2 {
		t.Fatalf("server drafts = %d, want 2 (the other copy survived)", len(drafts))
	}

	if _, ok := drafts[uint32(otherUID)]; !ok {
		t.Errorf("the other client's draft was deleted: %v", keysOf(drafts))
	}
}

// TestDraftConflictVanishedCopy proves a vanished claimed UID is the conflict
// path: the save is appended and nothing is deleted (nothing to delete).
func TestDraftConflictVanishedCopy(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	res := h.saveOne(&DraftSave{
		Key:     "k1",
		Message: draftMessage(),
		Full:    true,
		// A UID that never existed.
		Replace: DraftIdentity{UID: 9999, MessageID: "gone@" + "example.test"},
	})

	if !res.Duplicate {
		t.Errorf("Duplicate = false, want true (the vanished copy is a conflict)")
	}

	if got := len(serverDrafts(t, h)); got != 1 {
		t.Errorf("server drafts = %d, want the one new copy", got)
	}
}

// TestDraftConflictUIDValidityChange proves a changed UIDVALIDITY is the conflict
// path: the same numeric UID now names a different message, so it is left alone
// and the new save is appended (SPEC §12.1, plan §3).
func TestDraftConflictUIDValidityChange(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})

	// The folder is recreated (UIDVALIDITY bumps; UIDs restart) and another
	// client's draft takes the old numeric UID.
	h.mail.DeleteFolder("Drafts")
	h.mail.SeedFolder("Drafts", "\\Drafts")

	otherRaw := []byte("From: " + draftAddr("other") + "\r\n" +
		"To: " + draftAddr("ann") + "\r\n" +
		"Subject: After recreation\r\n" +
		"Message-ID: <after-recreate@" + "example.test>\r\n" +
		"\r\n" +
		"body\r\n")

	otherUID := h.mail.Append("Drafts", otherRaw, "\\Draft")

	// Our save still claims the old UID and the old UIDVALIDITY.
	res := h.saveOne(&DraftSave{
		Key:       "k1",
		Message:   draftMessage(),
		Full:      true,
		MessageID: first.MessageID,
		Replace:   DraftIdentity{UID: first.UID, UIDValidity: first.UIDValidity, MessageID: first.MessageID},
	})

	if !res.Duplicate {
		t.Errorf("Duplicate = false, want true after a UIDVALIDITY change")
	}

	if res.UIDValidity == first.UIDValidity {
		t.Errorf("new UIDVALIDITY = %d, want the recreated folder's", res.UIDValidity)
	}

	drafts := serverDrafts(t, h)
	if _, ok := drafts[uint32(otherUID)]; !ok {
		t.Errorf("the other client's draft was deleted: %v", keysOf(drafts))
	}
}

// TestDraftSaveCreatesDraftsFolder proves a save creates the Drafts folder
// (SPECIAL-USE where advertised) when the mailbox has none, then appends to it.
func TestDraftSaveCreatesDraftsFolder(t *testing.T) {
	t.Parallel()

	h := newHarness(t)
	h.mail.SeedFolder("INBOX")
	h.start()

	res := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})

	if res.UID == 0 {
		t.Fatalf("save into a created Drafts folder returned no UID")
	}

	// The fake saw a CREATE for Drafts with the SPECIAL-USE attribute (full caps
	// advertise SPECIAL-USE).
	if !commandSeen(h.mail.Commands(), "CREATE Drafts") {
		t.Errorf("CREATE Drafts not issued; commands = %v", h.mail.Commands())
	}

	folders := h.cacheFolders()

	f, ok := folderByName(folders, "Drafts")
	if !ok || f.Role == nil || *f.Role != store.RoleDrafts {
		t.Fatalf("Drafts not cached with the drafts role: %+v", f)
	}

	if got := len(serverDrafts(t, h)); got != 1 {
		t.Errorf("server drafts = %d, want 1", got)
	}
}

// TestDraftAutosaveSizeGate proves the size gate: an autosave over
// draft_autosave_mb appends without attachments and says so, an autosave under
// includes them, and a full save always includes them (SPEC §12.1, plan §5).
func TestDraftAutosaveSizeGate(t *testing.T) {
	t.Parallel()

	const uploadID = "0a0b0c0d0e0f1011"

	// Each scenario gets its own harness so the injected gate applies before the
	// worker copies its config (the worker is the only config holder).
	setup := func(t *testing.T, gate int64, full bool) (*harness, DraftResult, string) {
		t.Helper()

		h := draftSaveHarnessWith(t, func(h *harness) {
			h.mgr.cfg.DraftAutosaveBytes = gate
			h.mgr.cfg.AttachmentMaxBytes = 10 << 20
		})

		if err := h.mgr.cfg.Paths.SaveUpload(h.key.Hash(),
			store.Upload{ID: uploadID, Name: "big.txt", Type: "text/plain"}, []byte(strings.Repeat("x", 2048))); err != nil {
			t.Fatalf("SaveUpload: %v", err)
		}

		saved := h.saveOne(&DraftSave{
			Key: "k1", Message: draftMessage(),
			Attachments: []DraftAttachment{{UploadID: uploadID}}, Full: full,
		})

		raw := string(serverDrafts(t, h)[saved.UID])

		return h, saved, raw
	}

	t.Run("autosave over the gate omits", func(t *testing.T) {
		t.Parallel()

		_, saved, raw := setup(t, 1024, false)

		if !saved.OmittedAttachments {
			t.Errorf("OmittedAttachments = false, want true for an over-gate autosave")
		}

		if strings.Contains(raw, "big.txt") {
			t.Errorf("over-gate autosave embedded the attachment")
		}
	})

	t.Run("autosave under the gate includes", func(t *testing.T) {
		t.Parallel()

		_, saved, raw := setup(t, 10<<20, false)

		if saved.OmittedAttachments {
			t.Errorf("OmittedAttachments = true, want false under the gate")
		}

		if !strings.Contains(raw, "big.txt") {
			t.Errorf("under-gate autosave did not embed the attachment")
		}
	})

	t.Run("full save always includes", func(t *testing.T) {
		t.Parallel()

		_, saved, raw := setup(t, 1024, true)

		if saved.OmittedAttachments {
			t.Errorf("full save omitted attachments")
		}

		if !strings.Contains(raw, "big.txt") {
			t.Errorf("full save did not embed the attachment")
		}
	})
}

// TestDraftSaveRejectsOverAttachmentLimit proves a full save over attachment_mb
// is refused with its numbers and appends nothing (SPEC §12.2, plan §4).
func TestDraftSaveRejectsOverAttachmentLimit(t *testing.T) {
	t.Parallel()

	uploadID := "0a0b0c0d0e0f1012"

	h := draftSaveHarnessWith(t, func(h *harness) {
		h.mgr.cfg.AttachmentMaxBytes = 1024
	})

	if err := h.mgr.cfg.Paths.SaveUpload(h.key.Hash(),
		store.Upload{ID: uploadID, Name: "huge.bin"}, []byte(strings.Repeat("y", 4096))); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	res := h.submitDraft(NewDraftSaveJob(&DraftSave{
		Key:         "k1",
		Message:     draftMessage(),
		Attachments: []DraftAttachment{{UploadID: uploadID}},
		Full:        true,
	}))

	var tooLarge *compose.ErrTooLarge
	if !errors.As(res.Err, &tooLarge) {
		t.Fatalf("save error = %v, want compose.ErrTooLarge", res.Err)
	}

	if tooLarge.Scope != "attachment_mb" || tooLarge.Limit != 1024 || tooLarge.Actual <= 1024 {
		t.Errorf("ErrTooLarge = %+v, want attachment_mb with the numbers", tooLarge)
	}

	if got := len(serverDrafts(t, h)); got != 0 {
		t.Errorf("server drafts = %d, want 0 (nothing appended)", got)
	}
}

// TestDraftAutosaveNeverRefusedForAttachmentLimit proves an autosave over
// attachment_mb is not refused: SPEC §12.1 says an autosave over the gate omits
// the attachments and succeeds (plan-review note 2). Only a full save refuses.
func TestDraftAutosaveNeverRefusedForAttachmentLimit(t *testing.T) {
	t.Parallel()

	uploadID := "0a0b0c0d0e0f1015"

	h := draftSaveHarnessWith(t, func(h *harness) {
		h.mgr.cfg.AttachmentMaxBytes = 1024
		h.mgr.cfg.DraftAutosaveBytes = 10 << 20
	})

	if err := h.mgr.cfg.Paths.SaveUpload(h.key.Hash(),
		store.Upload{ID: uploadID, Name: "big.bin"}, []byte(strings.Repeat("z", 4096))); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	saved := h.saveOne(&DraftSave{
		Key:         "k1",
		Message:     draftMessage(),
		Attachments: []DraftAttachment{{UploadID: uploadID}},
		Full:        false,
	})

	if !saved.OmittedAttachments {
		t.Errorf("OmittedAttachments = false, want true (over attachment_mb on autosave)")
	}

	raw := string(serverDrafts(t, h)[saved.UID])
	if strings.Contains(raw, "big.bin") {
		t.Errorf("over-limit autosave embedded the attachment")
	}
}

// TestDraftSaveDistinctIDs proves two distinct drafts never share a Message-ID:
// the §12.1 "one message that changes" and the verified delete's identity check
// both depend on an id naming exactly one draft (024 review B1).
func TestDraftSaveDistinctIDs(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})

	m := draftMessage()
	m.Subject = "A second, unrelated draft"

	second := h.saveOne(&DraftSave{Key: "k2", Message: m, Full: true})

	if first.MessageID == "" || second.MessageID == "" {
		t.Fatalf("MessageIDs = %q and %q, want both set", first.MessageID, second.MessageID)
	}

	if first.MessageID == second.MessageID {
		t.Fatalf("two drafts share MessageID %q; the verified delete would be blind", first.MessageID)
	}

	if got := len(serverDrafts(t, h)); got != 2 {
		t.Errorf("server drafts = %d, want 2", got)
	}
}

// TestDraftSaveIDsVaryWithoutInjectedRand proves the fallback ID source varies
// too, so a worker built with no random source (an older harness, or a caller
// that forgets to inject one) still mints one id per draft (024 review B1).
//
// It asserts the property the fallback reader exists for, not just the one
// compose's own counter already gives: ids from one worker are distinct, and two
// workers seeded from different keys mint disjoint ids. A degenerate reader
// (compose.NewIDs(bytes.NewReader(nil))) still varies within one source via its
// "fallback<seq>" counter, so the first assertion alone would not pin the reader
// — the second one does (024 review, non-blocking note 1).
func TestDraftSaveIDsVaryWithoutInjectedRand(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	cfg := h.mgr.cfg
	cfg.Rand = nil

	mint := func(params StartParams) map[string]bool {
		seen := make(map[string]bool)

		w := newWorker(cfg, params, nil)

		for i := 0; i < 8; i++ {
			id := w.ids.MessageID("example.test")
			if id == "" {
				t.Fatal("fallback ID source minted an empty Message-ID")
			}

			if seen[id] {
				t.Fatalf("fallback ID source repeated %q", id)
			}

			seen[id] = true
		}

		return seen
	}

	first := mint(h.params())

	// A second worker, seeded from a different key, must not replay the first
	// one's stream: the seed is what makes the fallback vary between workers.
	other := h.params()
	other.UserKey.Username = draftAddr("other")

	for id := range mint(other) {
		if first[id] {
			t.Fatalf("two workers minted the same fallback Message-ID %q", id)
		}
	}
}

// TestDraftSaveCannotDeleteAnotherDraft proves the P1 guard bites: with two
// drafts on the server, saving B with a replace claim that names A must keep A.
// With one shared Message-ID (the 024 review B1 fallback) the guard is vacuous.
func TestDraftSaveCannotDeleteAnotherDraft(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	aID := h.saveOne(&DraftSave{Key: "a", Message: draftMessage(), Full: true})

	bMsg := draftMessage()
	bMsg.Subject = "Draft B"

	bID := h.saveOne(&DraftSave{Key: "b", Message: bMsg, MessageID: "draft-b@" + "example.test", Full: true})

	if aID.MessageID == bID.MessageID {
		t.Fatalf("drafts A and B share MessageID %q", aID.MessageID)
	}

	// B saves again, but claims A's UID while still carrying B's id: the mismatch
	// is the conflict path and A must survive.
	bMsg.Subject = "Draft B edited"

	saved := h.saveOne(&DraftSave{
		Key: "b", Message: bMsg, Full: true, MessageID: bID.MessageID,
		Replace: DraftIdentity{UID: aID.UID, UIDValidity: aID.UIDValidity, MessageID: aID.MessageID},
	})

	if !saved.Duplicate {
		t.Errorf("Duplicate = false, want true (A is not B's copy)")
	}

	drafts := serverDrafts(t, h)

	if _, ok := drafts[aID.UID]; !ok {
		t.Errorf("draft A was deleted by a save of draft B: %v", keysOf(drafts))
	}

	if _, ok := drafts[saved.UID]; !ok {
		t.Errorf("the new copy of B is missing: %v", keysOf(drafts))
	}
}

// TestDraftSaveRejectsMissingUpload proves a save referencing a swept upload is
// refused without appending (SPEC §12.1).
func TestDraftSaveRejectsMissingUpload(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	res := h.submitDraft(NewDraftSaveJob(&DraftSave{
		Key:         "k1",
		Message:     draftMessage(),
		Attachments: []DraftAttachment{{UploadID: "0a0b0c0d0e0f1013"}},
		Full:        true,
	}))

	if !errors.Is(res.Err, ErrDraftUploadMissing) {
		t.Fatalf("save error = %v, want ErrDraftUploadMissing", res.Err)
	}

	if got := len(serverDrafts(t, h)); got != 0 {
		t.Errorf("server drafts = %d, want 0", got)
	}
}

// TestDraftDiscardDeletesOnlyOwnCopy proves a discard deletes the save's own copy
// and leaves another client's draft alone (SPEC §12.1, plan §5).
func TestDraftDiscardDeletesOnlyOwnCopy(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	// Another client's draft.
	otherRaw := []byte("From: " + draftAddr("other") + "\r\n" +
		"To: " + draftAddr("ann") + "\r\n" +
		"Subject: Theirs\r\n" +
		"Message-ID: <theirs@" + "example.test>\r\n" +
		"\r\n" +
		"body\r\n")

	otherUID := h.mail.Append("Drafts", otherRaw, "\\Draft")

	ours := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})

	// Discard claims the other client's UID but our own Message-ID (a stale UID
	// pointing at someone else's copy): the verified-delete must see the mismatch
	// and leave their copy alone.
	res := h.submitDraft(NewDraftDiscardJob(DraftIdentity{
		UID: uint32(otherUID), UIDValidity: ours.UIDValidity, MessageID: ours.MessageID,
	}))
	if res.Err != nil {
		t.Fatalf("discard error = %v", res.Err)
	}

	if got := len(serverDrafts(t, h)); got != 2 {
		t.Errorf("server drafts = %d, want 2 (the other copy survived)", got)
	}

	// Discard of our own copy deletes exactly it.
	res = h.submitDraft(NewDraftDiscardJob(DraftIdentity{
		UID: ours.UID, UIDValidity: ours.UIDValidity, MessageID: ours.MessageID,
	}))
	if res.Err != nil {
		t.Fatalf("discard(own) error = %v", res.Err)
	}

	drafts := serverDrafts(t, h)
	if len(drafts) != 1 {
		t.Fatalf("server drafts = %d, want 1 (only the other copy)", len(drafts))
	}

	if _, ok := drafts[uint32(otherUID)]; !ok {
		t.Errorf("the other copy was deleted: %v", keysOf(drafts))
	}
}

// TestDraftParseBack proves a saved draft parses back into compose state through
// its cache row: recipients, subject, body and attachment refs (SPEC §12.1).
func TestDraftParseBack(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	hash := h.key.Hash()
	uploadID := "0a0b0c0d0e0f1014"

	if err := h.mgr.cfg.Paths.SaveUpload(hash, store.Upload{ID: uploadID, Name: "notes.txt", Type: "text/plain"}, []byte("notes")); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	saved := h.saveOne(&DraftSave{
		Key:         "k1",
		Message:     draftMessage(),
		Attachments: []DraftAttachment{{UploadID: uploadID}},
		Full:        true,
	})

	// The save requested an immediate sync (SPEC §12.1: the draft shows without
	// an optimistic row). Wait for the passes to ingest the appended draft rather
	// than guessing: each pass records one OnSyncResult, so consume records until
	// Drafts has the row (bounded, so a real bug fails fast instead of hanging).
	var msgs []store.CachedMessage

	for attempt := 0; attempt < 4; attempt++ {
		h.nextSync()

		msgs = h.cacheMessages("Drafts")
		if len(msgs) == 1 {
			break
		}
	}

	if len(msgs) != 1 {
		t.Fatalf("cached drafts = %d, want 1", len(msgs))
	}

	res := h.submitDraft(NewDraftReadJob(msgs[0].ID, ""))
	if res.Err != nil {
		t.Fatalf("read-draft error = %v", res.Err)
	}

	if res.Draft == nil || res.Draft.Parsed == nil {
		t.Fatal("read-draft returned no parsed state")
	}

	parsed := res.Draft.Parsed

	if parsed.Message.Subject != "Draft subject" {
		t.Errorf("Subject = %q, want %q", parsed.Message.Subject, "Draft subject")
	}

	if got := parsed.Message.To; len(got) != 1 || got[0].Addr != draftAddr("bob") {
		t.Errorf("To = %+v, want bob", got)
	}

	if !strings.Contains(parsed.Message.Body.HTML, "Draft body") {
		t.Errorf("HTML = %q, want the draft body", parsed.Message.Body.HTML)
	}

	if parsed.Message.MessageID != saved.MessageID {
		t.Errorf("MessageID = %q, want the saved %q", parsed.Message.MessageID, saved.MessageID)
	}

	if res.Draft.UID != saved.UID || res.Draft.UIDValidity != saved.UIDValidity {
		t.Errorf("parse-back identity = %d / %d, want saved %d / %d",
			res.Draft.UID, res.Draft.UIDValidity, saved.UID, saved.UIDValidity)
	}

	if len(parsed.Attachments) != 1 || parsed.Attachments[0].Filename != "notes.txt" {
		t.Errorf("attachments = %+v, want notes.txt", parsed.Attachments)
	}

	// The reopened draft carries the in-place part as a stable upload ref, so a
	// later full save re-embeds it instead of dropping it (037 B3).
	if parsed.Attachments[0].UploadID == "" {
		t.Errorf("reopened attachment has no upload id: %+v", parsed.Attachments[0])
	}

	if _, data, err := h.mgr.cfg.Paths.LoadUpload(hash, parsed.Attachments[0].UploadID); err != nil || string(data) != "notes" {
		t.Errorf("materialized upload = %q, %v; want the attachment bytes", data, err)
	}
}

// TestDraftParseBackPlainText proves a plain-text draft reopens with its text
// intact instead of an empty body (037 B3).
func TestDraftParseBackPlainText(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	m := draftMessage()
	m.Body = compose.Body{Text: "line one\nline two", Plain: true}

	h.saveOne(&DraftSave{Key: "k1", Message: m, Full: true})

	var msgs []store.CachedMessage
	for attempt := 0; attempt < 4; attempt++ {
		h.nextSync()

		msgs = h.cacheMessages("Drafts")
		if len(msgs) == 1 {
			break
		}
	}

	if len(msgs) != 1 {
		t.Fatalf("cached drafts = %d, want 1", len(msgs))
	}

	res := h.submitDraft(NewDraftReadJob(msgs[0].ID, ""))
	if res.Err != nil {
		t.Fatalf("read-draft error = %v", res.Err)
	}

	parsed := res.Draft.Parsed
	if !parsed.Message.Body.Plain || !strings.Contains(parsed.Message.Body.Text, "line one") ||
		!strings.Contains(parsed.Message.Body.Text, "line two") {
		t.Errorf("plain body = %+v, want the draft text in plain mode", parsed.Message.Body)
	}
}

// TestDraftParseBackPendingAttachments proves a size-gated autosave's omitted
// attachment reopens as a pending upload, so the badge survives and the next
// full save has the bytes (037 B4).
func TestDraftParseBackPendingAttachments(t *testing.T) {
	t.Parallel()

	h := draftSaveHarnessWith(t, func(h *harness) {
		h.mgr.cfg.DraftAutosaveBytes = 1
	})

	uploadID := "0a0b0c0d0e0f1015"
	if err := h.mgr.cfg.Paths.SaveUpload(h.key.Hash(),
		store.Upload{ID: uploadID, Name: "big.bin", Type: "application/octet-stream"}, []byte("pending bytes")); err != nil {
		t.Fatalf("SaveUpload: %v", err)
	}

	saved := h.saveOne(&DraftSave{
		Key:         "k1",
		Message:     draftMessage(),
		Attachments: []DraftAttachment{{UploadID: uploadID}},
		Full:        false,
	})
	if !saved.OmittedAttachments {
		t.Fatal("autosave did not omit the over-gate attachment")
	}

	var msgs []store.CachedMessage
	for attempt := 0; attempt < 4; attempt++ {
		h.nextSync()

		msgs = h.cacheMessages("Drafts")
		if len(msgs) == 1 {
			break
		}
	}

	if len(msgs) != 1 {
		t.Fatalf("cached drafts = %d, want 1", len(msgs))
	}

	res := h.submitDraft(NewDraftReadJob(msgs[0].ID, ""))
	if res.Err != nil {
		t.Fatalf("read-draft error = %v", res.Err)
	}

	parsed := res.Draft.Parsed
	if len(parsed.PendingAttachments) != 1 || parsed.PendingAttachments[0].UploadID != uploadID {
		t.Errorf("reopened pending = %+v, want the omitted upload", parsed.PendingAttachments)
	}
}

// TestDraftReadForeignIsNotFound proves a parse-back of a message outside the
// user's Drafts folder is ErrDraftNotFound (so the API answers 404, P4).
func TestDraftReadForeignIsNotFound(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)
	h.mail.Append("INBOX", rawMessage("<m1@"+"test>", "One", "", ""))
	h.settle()

	msgs := h.cacheMessages("INBOX")
	if len(msgs) != 1 {
		t.Fatalf("cached inbox messages = %d, want 1", len(msgs))
	}

	res := h.submitDraft(NewDraftReadJob(msgs[0].ID, ""))
	if !errors.Is(res.Err, ErrDraftNotFound) {
		t.Fatalf("read-draft(inbox message) = %v, want ErrDraftNotFound", res.Err)
	}
}

// TestDraftSaveRequiresFrom is the P4 guard: the built message's From is whatever
// the API filled, never a client header. It proves a save is refused when the
// From is unset (nothing to spoof); the API-level assertion that From comes from
// the account is TestDraftSaveReturnsIdentity.
func TestDraftSaveRequiresFrom(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	m := draftMessage()
	m.From = compose.Address{}

	res := h.submitDraft(NewDraftSaveJob(&DraftSave{Key: "k1", Message: m, Full: true}))
	if !errors.Is(res.Err, compose.ErrNoSender) {
		t.Fatalf("save with no From = %v, want compose.ErrNoSender", res.Err)
	}
}

// hasFlag reports whether a flag list contains f, case-insensitively.
func hasFlag(flags []imapc.Flag, f imapc.Flag) bool {
	for _, got := range flags {
		if strings.EqualFold(string(got), string(f)) {
			return true
		}
	}

	return false
}

// keysOf returns a map's UID keys for error messages.
func keysOf(m map[uint32][]byte) []uint32 {
	out := make([]uint32, 0, len(m))
	for k := range m {
		out = append(out, k)
	}

	return out
}

// TestDraftSaveKeepsBccOnDraftsCopy proves the Drafts copy carries Bcc, which
// SPEC §12.2 requires ("Bcc appears only on the Drafts and Sent copies"). Without
// this assertion the worker's IncludeBcc: true is unpinned (024 review note 2).
func TestDraftSaveKeepsBccOnDraftsCopy(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	m := draftMessage()
	m.Bcc = []compose.Address{{Name: "Erin", Addr: draftAddr("erin")}}

	saved := h.saveOne(&DraftSave{Key: "k1", Message: m, Full: true})

	raw := string(serverDrafts(t, h)[saved.UID])
	if !strings.Contains(raw, "Bcc:") || !strings.Contains(raw, draftAddr("erin")) {
		t.Errorf("Drafts copy has no Bcc header: %q", raw)
	}
}

// TestDraftSaveKeepsReplyThreading proves a reply draft keeps its In-Reply-To and
// References through save and parse-back, so a saved reply is still threaded
// (SPEC §12.2; plan-review note 1).
func TestDraftSaveKeepsReplyThreading(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	m := draftMessage()
	m.InReplyTo = "parent@" + "example.test"
	m.References = []string{"root@" + "example.test", "parent@" + "example.test"}

	saved := h.saveOne(&DraftSave{Key: "k1", Message: m, Full: true})

	if got := string(serverDrafts(t, h)[saved.UID]); !strings.Contains(got, "In-Reply-To: <parent@"+"example.test>") {
		t.Fatalf("Drafts copy has no In-Reply-To: %q", got)
	}

	// Ingest the appended copy, then parse it back and check the threading.
	var msgs []store.CachedMessage

	for attempt := 0; attempt < 4; attempt++ {
		h.nextSync()

		msgs = h.cacheMessages("Drafts")
		if len(msgs) == 1 {
			break
		}
	}

	if len(msgs) != 1 {
		t.Fatalf("cached drafts = %d, want 1", len(msgs))
	}

	res := h.submitDraft(NewDraftReadJob(msgs[0].ID, ""))
	if res.Err != nil || res.Draft == nil || res.Draft.Parsed == nil {
		t.Fatalf("read-draft = %+v / %v", res.Draft, res.Err)
	}

	parsed := res.Draft.Parsed.Message

	if parsed.InReplyTo != m.InReplyTo {
		t.Errorf("InReplyTo = %q, want %q", parsed.InReplyTo, m.InReplyTo)
	}

	if len(parsed.References) != 2 {
		t.Errorf("References = %v, want the two", parsed.References)
	}
}

// TestDraftSaveRejectsBadUploadID proves a malformed attachment reference (an id
// that is not the hex uploads mint) is a malformed request, not a mail-server
// failure, so the API can answer 400 rather than an opaque 502 (024 review
// note 3).
func TestDraftSaveRejectsBadUploadID(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	res := h.submitDraft(NewDraftSaveJob(&DraftSave{
		Key:         "k1",
		Message:     draftMessage(),
		Attachments: []DraftAttachment{{UploadID: "../../etc/passwd"}},
		Full:        true,
	}))

	if !errors.Is(res.Err, ErrDraftUploadInvalid) {
		t.Fatalf("save error = %v, want ErrDraftUploadInvalid", res.Err)
	}

	if got := len(serverDrafts(t, h)); got != 0 {
		t.Errorf("server drafts = %d, want 0", got)
	}
}

// TestDraftSaveMaxLengthMessageID proves the accepted Message-ID bound holds end
// to end on the server: an id at compose.MaxMessageIDLen is saved, read back by
// the verified delete and replaced, so the second save reports Duplicate=false and
// the Drafts folder still holds one copy. The old bound accepted ids the header
// folded, so the delete never matched and each save appended another draft (024
// review B5).
func TestDraftSaveMaxLengthMessageID(t *testing.T) {
	t.Parallel()

	const suffix = "@" + "example.test"

	// Just under the bound is the interesting case, and exactly at it is the
	// requirement; assert the maximum itself.
	id := strings.Repeat("a", compose.MaxMessageIDLen-len(suffix)) + suffix

	if len(id) != compose.MaxMessageIDLen {
		t.Fatalf("test id is %d octets, want %d", len(id), compose.MaxMessageIDLen)
	}

	h := draftSaveHarness(t)

	first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true, MessageID: id})

	if first.MessageID != id {
		t.Fatalf("first save MessageID = %d octets, want the %d-octet id unchanged",
			len(first.MessageID), len(id))
	}

	m := draftMessage()
	m.Body = compose.Body{HTML: "<p>Edited</p>"}

	second := h.saveOne(&DraftSave{
		Key: "k1", Message: m, Full: true, MessageID: id,
		Replace: DraftIdentity{UID: first.UID, UIDValidity: first.UIDValidity, MessageID: id},
	})

	if second.Duplicate {
		t.Error("second save reported Duplicate=true: the verified delete could not match the id")
	}

	if drafts := serverDrafts(t, h); len(drafts) != 1 {
		t.Errorf("server drafts = %d, want 1 (one message that changes)", len(drafts))
	}
}

// TestDraftSaveRejectsOverBoundMessageID proves an id one octet past the bound is
// refused before any append, so a save can never write a draft the verified
// delete could not read back (024 review B5).
func TestDraftSaveRejectsOverBoundMessageID(t *testing.T) {
	t.Parallel()

	const suffix = "@" + "example.test"

	id := strings.Repeat("a", compose.MaxMessageIDLen-len(suffix)+1) + suffix

	h := draftSaveHarness(t)

	res := h.submitDraft(NewDraftSaveJob(&DraftSave{
		Key: "k1", Message: draftMessage(), Full: true, MessageID: id,
	}))

	if !errors.Is(res.Err, compose.ErrBadMessageID) {
		t.Fatalf("save error = %v, want ErrBadMessageID", res.Err)
	}

	if drafts := serverDrafts(t, h); len(drafts) != 0 {
		t.Errorf("server drafts = %d, want 0 (nothing appended)", len(drafts))
	}
}

// TestDraftSaveRejectsUnreadableMessageID proves the writer half of 024 review
// B6: an id carrying an RFC 5322 special outside a literal is refused before any
// append, because the header parser would read it back as "" and the verified
// delete would then keep the old copy on every save. The api tier refuses the same
// shapes at the validator (TestDraftSaveRejectsJunkMessageID).
func TestDraftSaveRejectsUnreadableMessageID(t *testing.T) {
	t.Parallel()

	refused := []string{
		"a(b)" + "@" + "example.test",
		"a," + "@" + "example.test",
		"a:" + "@" + "example.test",
		"a;" + "@" + "example.test",
		"draft" + "@" + "b(c",
		"draft" + "@" + "b,c",
	}

	for _, id := range refused {
		id := id

		t.Run(id, func(t *testing.T) {
			t.Parallel()

			h := draftSaveHarness(t)

			res := h.submitDraft(NewDraftSaveJob(&DraftSave{
				Key: "k1", Message: draftMessage(), Full: true, MessageID: id,
			}))

			if !errors.Is(res.Err, compose.ErrBadMessageID) {
				t.Fatalf("save error = %v, want ErrBadMessageID", res.Err)
			}

			if drafts := serverDrafts(t, h); len(drafts) != 0 {
				t.Errorf("server drafts = %d, want 0 (nothing appended)", len(drafts))
			}
		})
	}
}

// TestDraftSaveAcceptedMessageIDsReplaceEndToEnd is the worker half of 024 review
// B6's reverse direction: an id the API validator accepts is written by the worker,
// read back by the verified delete off the real (fake) server, and replaced — so
// the second save reports Duplicate=false and the Drafts folder holds one copy.
// Before the fix the specials ("(", ",", ":") were accepted by the validator, the
// header parser read the id back as "", and every save appended a copy.
//
// The address-literal row is the B4 guard: a literal From mints
// "<token>@[127.0.0.1]", so the specials inside the brackets stay legal.
func TestDraftSaveAcceptedMessageIDsReplaceEndToEnd(t *testing.T) {
	t.Parallel()

	accepted := []string{
		"draft@" + "example.test",
		"draft@" + "mailhost",
		"draft@" + "bücher.example",
		"draft@" + "[127.0.0.1]",
		"draft@" + "[IPv6:::1]",
		"a.b@" + "c.d",
		"a!b$c%d&e'f*g+h-i@" + "k.example",
	}

	for _, id := range accepted {
		id := id

		t.Run(id, func(t *testing.T) {
			t.Parallel()

			h := draftSaveHarness(t)

			first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true, MessageID: id})

			if first.MessageID != id {
				t.Fatalf("first save MessageID = %q, want the supplied %q", first.MessageID, id)
			}

			m := draftMessage()
			m.Body = compose.Body{HTML: "<p>Edited</p>"}

			second := h.saveOne(&DraftSave{
				Key: "k1", Message: m, Full: true, MessageID: id,
				Replace: DraftIdentity{UID: first.UID, UIDValidity: first.UIDValidity, MessageID: id},
			})

			if second.Duplicate {
				t.Error("second save reported Duplicate=true: the verified delete could not read the id back")
			}

			if drafts := serverDrafts(t, h); len(drafts) != 1 {
				t.Errorf("server drafts = %d, want 1 (one message that changes)", len(drafts))
			}
		})
	}
}

// openDraftRow ingests the single saved draft and opens it by row id, so its
// body is cached, and returns that row id.
func (h *harness) openDraftRow(messageID string) int64 {
	h.t.Helper()

	var msgs []store.CachedMessage
	for attempt := 0; attempt < 4; attempt++ {
		h.nextSync()

		msgs = h.cacheMessages("Drafts")
		if len(msgs) == 1 {
			break
		}
	}

	if len(msgs) != 1 {
		h.t.Fatalf("cached drafts = %d, want 1", len(msgs))
	}

	if res := h.submitDraft(NewDraftReadJob(msgs[0].ID, messageID)); res.Err != nil {
		h.t.Fatalf("read-draft error = %v", res.Err)
	}

	return msgs[0].ID
}

// TestDraftReadStaleRowOpensLiveCopy proves a row left over from before a later
// save (another tab, another client, or a sync not yet run) still opens the
// draft, with the live copy's content and identity.
func TestDraftReadStaleRowOpensLiveCopy(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})
	row := h.openDraftRow(first.MessageID)

	m := draftMessage()
	m.Subject = "Second subject"
	second := h.saveOne(&DraftSave{
		Key: "k1", Message: m, Full: true, MessageID: first.MessageID,
		Replace: DraftIdentity{UID: first.UID, UIDValidity: first.UIDValidity, MessageID: first.MessageID},
	})

	// The stale row id, and one the cache no longer holds.
	for _, id := range []int64{row, row + 1000} {
		res := h.submitDraft(NewDraftReadJob(id, first.MessageID))
		if res.Err != nil {
			t.Fatalf("read-draft(row %d) error = %v", id, res.Err)
		}

		if got := res.Draft.Parsed.Message.Subject; got != "Second subject" {
			t.Errorf("row %d Subject = %q, want the live copy's", id, got)
		}

		if res.Draft.UID != second.UID || res.Draft.UIDValidity != second.UIDValidity {
			t.Errorf("row %d identity = %d / %d, want %d / %d",
				id, res.Draft.UID, res.Draft.UIDValidity, second.UID, second.UIDValidity)
		}
	}
}

// TestDraftReadKeepsClickedCopy proves that of two copies under one Message-ID
// (the two-clients conflict) the row's own copy opens, not the newest.
func TestDraftReadKeepsClickedCopy(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	first := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})
	row := h.openDraftRow(first.MessageID)

	m := draftMessage()
	m.Subject = "Second subject"
	h.saveOne(&DraftSave{Key: "k2", Message: m, Full: true, MessageID: first.MessageID})

	res := h.submitDraft(NewDraftReadJob(row, first.MessageID))
	if res.Err != nil {
		t.Fatalf("read-draft error = %v", res.Err)
	}

	if res.Draft.UID != first.UID {
		t.Errorf("UID = %d, want the clicked copy %d", res.Draft.UID, first.UID)
	}
}

// TestDraftReadGoneDraftIsNotFound proves a draft deleted from the server is
// ErrDraftNotFound even while the cache still holds its row and body, and that a
// Message-ID matching only part of a draft's finds nothing.
func TestDraftReadGoneDraftIsNotFound(t *testing.T) {
	t.Parallel()

	h := draftSaveHarness(t)

	saved := h.saveOne(&DraftSave{Key: "k1", Message: draftMessage(), Full: true})
	row := h.openDraftRow(saved.MessageID)

	if res := h.submitDraft(NewDraftReadJob(row, saved.MessageID[1:])); !errors.Is(res.Err, ErrDraftNotFound) {
		t.Errorf("read-draft(partial id) = %v, want ErrDraftNotFound", res.Err)
	}

	claim := DraftIdentity{UID: saved.UID, UIDValidity: saved.UIDValidity, MessageID: saved.MessageID}
	if res := h.submitDraft(NewDraftDiscardJob(claim)); res.Err != nil {
		t.Fatalf("discard error = %v", res.Err)
	}

	if res := h.submitDraft(NewDraftReadJob(row, saved.MessageID)); !errors.Is(res.Err, ErrDraftNotFound) {
		t.Fatalf("read-draft(deleted) = %v, want ErrDraftNotFound", res.Err)
	}
}
