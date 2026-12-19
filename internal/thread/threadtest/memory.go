// Package threadtest provides an in-memory thread.Index and the header-set
// corpus loader used to exercise the threading algorithm (plan §5). It is
// maintained like production code: the same corpus runs here in the unit tier
// and, when ingest wires threading in, against the store-backed index.
//
// The index obeys the caller-side semantics SPEC §10 rule 7 needs: the
// message's own Message-ID is always mapped, extra refs are inserted first
// seen wins, and a merge re-points the losing thread's refs to the winner.
package threadtest

import (
	"strings"
	"time"

	"velo/internal/thread"
)

// Index is an in-memory thread.Index plus the write path the ingest worker will
// own. It assigns thread ids in creation order, so the smaller id is the older
// thread for merges.
type Index struct {
	threads map[int64]*thread.Thread
	refs    map[string]int64
	parts   map[int64]map[string]struct{}
	nextID  int64
}

// New returns an empty index.
func New() *Index {
	return &Index{
		threads: make(map[int64]*thread.Thread),
		refs:    make(map[string]int64),
		parts:   make(map[int64]map[string]struct{}),
		nextID:  1,
	}
}

// ByRef returns the thread a Message-ID maps to (thread.Index).
func (m *Index) ByRef(id string) (thread.Thread, bool) {
	threadID, ok := m.refs[id]
	if !ok {
		return thread.Thread{}, false
	}

	return *m.threads[threadID], true
}

// NewestBySubjectAndParticipant returns the newest thread with the same
// normalized subject, a shared participant and activity not before since
// (thread.Index). Ties go to the greater id.
func (m *Index) NewestBySubjectAndParticipant(subjectNorm string, participants []string, since time.Time) (thread.Thread, bool) {
	var (
		best    thread.Thread
		bestSet bool
	)

	for id, t := range m.threads {
		if t.SubjectNorm != subjectNorm || t.LastDate.Before(since) {
			continue
		}

		if !sharesParticipant(m.parts[id], participants) {
			continue
		}

		if !bestSet || t.LastDate.After(best.LastDate) ||
			(t.LastDate.Equal(best.LastDate) && id > best.ID) {
			best = *t
			bestSet = true
		}
	}

	return best, bestSet
}

// Assign runs thread.Assign and applies the result, returning the assignment and
// the id of the thread the message joined. Apply keeps the index fresh so the
// next Assign sees this message's effect, as ingest will (plan §3).
func (m *Index) Assign(h thread.Header, now time.Time) (thread.Assignment, int64) {
	a := thread.Assign(h, m, now)

	id := m.Apply(h, a)

	return a, id
}

// ThreadByID returns a copy of the thread row, if it still exists.
func (m *Index) ThreadByID(id int64) (thread.Thread, bool) {
	t, ok := m.threads[id]
	if !ok {
		return thread.Thread{}, false
	}

	return *t, true
}

// Ref returns the thread a Message-ID maps to.
func (m *Index) Ref(id string) (int64, bool) {
	threadID, ok := m.refs[id]

	return threadID, ok
}

// Apply applies an assignment, returning the id of the thread the message
// joined. It performs the caller-side writes ingest will own: create or update
// the row, re-point a merged loser's refs and participants onto the winner,
// always map the message's own id, and insert extra refs first seen wins.
//
// A duplicate copy — a message whose own id is already mapped — does not add to
// the thread's MessageCount: SPEC §10 counts copies as one message, so a full
// conversation does not read 101 and split the next genuinely new message a
// message early.
func (m *Index) Apply(h thread.Header, a thread.Assignment) int64 {
	own := thread.MessageID(h)
	_, duplicate := m.refs[own]

	var winnerID int64

	if a.IsNew {
		winnerID = m.nextID
		m.nextID++

		created := a.Thread
		created.ID = winnerID
		m.threads[winnerID] = &created
	} else {
		winnerID = a.Thread.ID
	}

	for _, loser := range a.Merge {
		m.merge(loser, winnerID)
	}

	if !a.IsNew && !duplicate {
		t := m.threads[winnerID]
		t.MessageCount++

		if h.Date.After(t.LastDate) {
			t.LastDate = h.Date
		}
	}

	m.addParticipants(winnerID, h)

	// The message's own id is always mapped; an existing mapping is never
	// overwritten (plan 2.4).
	if _, ok := m.refs[own]; !ok {
		m.refs[own] = winnerID
	}

	for _, id := range a.Refs {
		if _, ok := m.refs[id]; !ok {
			m.refs[id] = winnerID
		}
	}

	return winnerID
}

// merge folds loser into winner: its refs and participants move, and its row is
// deleted. The winner's key and id never change (plan 2.2).
func (m *Index) merge(loser, winner int64) {
	if loser == winner {
		return
	}

	for ref, threadID := range m.refs {
		if threadID == loser {
			m.refs[ref] = winner
		}
	}

	if t, ok := m.threads[loser]; ok {
		m.threads[winner].MessageCount += t.MessageCount

		if t.LastDate.After(m.threads[winner].LastDate) {
			m.threads[winner].LastDate = t.LastDate
		}
	}

	for p := range m.parts[loser] {
		if m.parts[winner] == nil {
			m.parts[winner] = make(map[string]struct{})
		}

		m.parts[winner][p] = struct{}{}
	}

	delete(m.parts, loser)
	delete(m.threads, loser)
}

func (m *Index) addParticipants(id int64, h thread.Header) {
	if m.parts[id] == nil {
		m.parts[id] = make(map[string]struct{})
	}

	for _, p := range headerParticipants(h) {
		m.parts[id][p] = struct{}{}
	}
}

func sharesParticipant(set map[string]struct{}, want []string) bool {
	for _, p := range want {
		if _, ok := set[p]; ok {
			return true
		}
	}

	return false
}

// headerParticipants is a test-side copy of the participant set. It mirrors the
// algorithm's notion (lowercase sender + recipients) without exporting the
// package's internal helper.
func headerParticipants(h thread.Header) []string {
	seen := make(map[string]struct{}, 2+len(h.To)+len(h.Cc))

	out := make([]string, 0, 2+len(h.To)+len(h.Cc))

	add := func(a string) {
		a = strings.TrimSpace(a)
		if a == "" {
			return
		}

		if _, ok := seen[a]; ok {
			return
		}

		seen[a] = struct{}{}

		out = append(out, a)
	}

	add(strings.ToLower(h.From))

	for _, a := range h.To {
		add(strings.ToLower(a))
	}

	for _, a := range h.Cc {
		add(strings.ToLower(a))
	}

	return out
}

// LiveThreads returns the number of threads currently in the index.
func (m *Index) LiveThreads() int {
	return len(m.threads)
}
