package thread

import "time"

// MaxMessages is the conversation cap from SPEC §10 rule 6: a conversation
// holds at most this many messages, and the next one starts a new conversation.
// A merge is identity repair and may carry a thread past the cap (plan 2.5).
const MaxMessages = 100

// ReplyWindow is rule 5's activity window: a reference-less reply joins a
// conversation only if it was active within this long before now.
const ReplyWindow = 14 * 24 * time.Hour

// Header is what ingress knows about one message (plan 2.1). Subject is
// already decoded UTF-8; addresses are bare lowercase addr strings (plan 2.3).
type Header struct {
	MessageID  string
	InReplyTo  []string
	References []string
	Subject    string
	Date       time.Time
	From       string
	To, Cc     []string
}

// Thread is the read-only view of one existing conversation. ID is the store
// row id, and also creation order: id order equals creation order among live
// rows because inserts always take max(live)+1 (plan review note 4), so the
// smaller id is the older thread for merges. LastDate and MessageCount are
// advisory; the caller owns persistence and recomputes both.
type Thread struct {
	ID           int64
	Key          string
	SubjectNorm  string
	LastDate     time.Time
	MessageCount int
}

// Index is a read-only view over known conversations (plan 2.1). The caller
// (012) implements it over the cache; tests use an in-memory one. It is queried
// per message, and Assign for message N must see the effects of message N-1;
// the caller applies each assignment inside the ingest transaction before
// assigning the next. There is no locking here.
type Index interface {
	// ByRef returns the thread a Message-ID maps to, if any (first seen wins).
	ByRef(id string) (Thread, bool)
	// NewestBySubjectAndParticipant returns the newest thread whose normalized
	// subject matches, that shares a participant, and whose LastDate is not
	// before since. "Newest" is the greatest LastDate, ties going to the
	// greater id (plan 2.5, rule 5).
	NewestBySubjectAndParticipant(subjectNorm string, participants []string, since time.Time) (Thread, bool)
}

// Assignment is the decision for one message (plan 2.1).
type Assignment struct {
	// Thread is the existing thread to join, or a new one (Key, SubjectNorm
	// and RootID filled) when IsNew.
	Thread Thread
	// IsNew reports that the caller must create Thread.
	IsNew bool
	// RootID is set when IsNew: the Message-ID the key hashes.
	RootID string
	// Merge lists losing thread ids; the winner is Thread.ID. The caller
	// re-points each loser's refs to the winner and deletes the loser.
	Merge []int64
	// Refs are additional ids the caller may record against the winner, each
	// only if unmapped (first seen wins, plan 2.4). The message's own id is
	// not included: the caller always maps it itself.
	Refs []string
}

// Assign decides how one message joins the conversation model (SPEC §10 rules
// 1–7, plan 2.5). It performs no I/O and reads no clock: now is the caller's.
//
// The reference ids are the message's own id first, then In-Reply-To, then the
// last 20 of References. A referenced thread is a candidate only when its
// normalized subject matches; several candidates with one subject merge into
// the oldest. With no candidate, a reference-less reply prefix joins the newest
// same-subject, same-participant thread active within ReplyWindow. A duplicate
// copy (the message's own Message-ID already maps to a thread) joins that
// thread unconditionally. The cap precedes join for new mail: a full thread
// starts a new conversation, but a merge may push a thread past the cap.
func Assign(h Header, idx Index, now time.Time) Assignment {
	norm, hadReplyPrefix := NormalizeSubject(h.Subject)

	refIDs := ReferenceSet(h)
	own := refIDs[0]
	extra := refIDs[1:]

	// A duplicate copy — the same Message-ID in another folder — is the same
	// message, not new mail. It joins the thread its id already maps to
	// unconditionally, whatever its subject says and even when that thread is
	// at the cap, and its own mapping is unchanged (plan 2.4).
	if t, ok := idx.ByRef(own); ok {
		return Assignment{Thread: t, IsNew: false, Refs: extra}
	}

	matching := matchingThreads(refIDs, norm, idx)

	if len(matching) > 0 {
		winner, losers := oldest(matching)

		if len(losers) == 0 && winner.MessageCount >= MaxMessages {
			return newAssignment(h, norm, own, extra)
		}

		return Assignment{
			Thread: winner,
			IsNew:  false,
			Merge:  loserIDs(losers),
			Refs:   extra,
		}
	}

	// Rule 5: a reference-less reply may join by subject and participant.
	if len(extra) == 0 && hadReplyPrefix {
		if t, ok := idx.NewestBySubjectAndParticipant(norm, participants(h), now.Add(-ReplyWindow)); ok &&
			t.MessageCount < MaxMessages {
			return Assignment{Thread: t, IsNew: false, Refs: extra}
		}
	}

	return newAssignment(h, norm, own, extra)
}

// newAssignment builds the create decision: a fresh thread rooted at this
// message. The key is computed here and never recomputed afterwards, which is
// what keeps thread URLs stable across merges and late parents (plan 2.2).
func newAssignment(h Header, norm, rootID string, refs []string) Assignment {
	return Assignment{
		Thread: Thread{
			Key:          Key(rootID),
			SubjectNorm:  norm,
			LastDate:     h.Date,
			MessageCount: 1,
		},
		IsNew:  true,
		RootID: rootID,
		Refs:   refs,
	}
}

// matchingThreads returns the distinct threads referenced by ids whose
// normalized subject equals norm, in reference-id order.
func matchingThreads(refIDs []string, norm string, idx Index) []Thread {
	seen := make(map[int64]struct{}, len(refIDs))

	var out []Thread

	for _, id := range refIDs {
		t, ok := idx.ByRef(id)
		if !ok || t.SubjectNorm != norm {
			continue
		}

		if _, dup := seen[t.ID]; dup {
			continue
		}

		seen[t.ID] = struct{}{}

		out = append(out, t)
	}

	return out
}

// oldest splits candidates into the winner (smallest id) and the losers.
func oldest(threads []Thread) (winner Thread, losers []Thread) {
	winner = threads[0]
	losers = make([]Thread, 0, len(threads)-1)

	for _, t := range threads[1:] {
		if t.ID < winner.ID {
			losers = append(losers, winner)
			winner = t

			continue
		}

		losers = append(losers, t)
	}

	return winner, losers
}

func loserIDs(losers []Thread) []int64 {
	if len(losers) == 0 {
		return nil
	}

	ids := make([]int64, len(losers))
	for i, t := range losers {
		ids[i] = t.ID
	}

	return ids
}
