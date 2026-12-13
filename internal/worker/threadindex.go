package worker

import (
	"context"
	"fmt"
	"time"

	"velo/internal/store"
	"velo/internal/thread"
)

// storeIndex adapts the cache to thread.Index: it answers ByRef and
// NewestBySubjectAndParticipant from thread_refs and threads so the pure
// threading algorithm can run against persisted conversations (plan 2.7). It is
// read-only; the ingest primitive owns the writes.
//
// Every lookup returns its error through the index's lastErr, because
// thread.Index's methods have no error channel. The caller checks lastErr after
// Assign returns and aborts the pass rather than threading against a broken
// cache.
type storeIndex struct {
	ctx   context.Context
	cache *store.Cache
	err   error
}

// newStoreIndex returns an index bound to the cache and ctx.
func newStoreIndex(ctx context.Context, cache *store.Cache) *storeIndex {
	return &storeIndex{ctx: ctx, cache: cache}
}

// ByRef returns the thread a Message-ID maps to (thread.Index).
func (s *storeIndex) ByRef(id string) (thread.Thread, bool) {
	if s.err != nil {
		return thread.Thread{}, false
	}

	t, ok, err := s.cache.ThreadByRef(s.ctx, id)
	if err != nil {
		s.err = err

		return thread.Thread{}, false
	}

	return toThread(t), ok
}

// NewestBySubjectAndParticipant returns the newest matching thread (thread.Index).
func (s *storeIndex) NewestBySubjectAndParticipant(
	subjectNorm string, participants []string, since time.Time,
) (thread.Thread, bool) {
	if s.err != nil {
		return thread.Thread{}, false
	}

	t, ok, err := s.cache.NewestThreadBySubjectParticipant(s.ctx, subjectNorm, participants, since)
	if err != nil {
		s.err = err

		return thread.Thread{}, false
	}

	return toThread(t), ok
}

// Err returns the first lookup error, if any.
func (s *storeIndex) Err() error { return s.err }

// toThread converts a store thread to the pure package's view.
func toThread(t store.Thread) thread.Thread {
	return thread.Thread{
		ID:           t.ID,
		Key:          t.Key,
		SubjectNorm:  t.SubjectNorm,
		LastDate:     t.LastDate,
		MessageCount: t.MessageCount,
	}
}

// fromThread converts a pure thread to a store thread.
func fromThread(t thread.Thread) store.Thread {
	return store.Thread{
		ID:           t.ID,
		Key:          t.Key,
		SubjectNorm:  t.SubjectNorm,
		LastDate:     t.LastDate,
		MessageCount: t.MessageCount,
	}
}

// ingestAssignment adapts one thread.Assignment and header onto the store's
// ingest shape and commits it, returning the message row id and whether the
// message was new to the cache. The address-counter directions are decided by
// the store from the message's *folder set* (SPEC §12.4/§12.5), so a sent
// message that also lives in All Mail still credits recipients, and a spam
// message in Junk and All Mail never poisons autocomplete — no matter which
// folder sync reaches first (plan-review note 1).
func (w *worker) ingestAssignment(
	ctx context.Context, m store.CachedMessage,
	a thread.Assignment, parts []store.Part, now time.Time,
) (int64, bool, error) {
	from := []store.Address{}
	if m.FromAddr != "" {
		from = append(from, store.Address{Name: m.FromName, Addr: m.FromAddr})
	}

	in := store.IngestMessage{
		Message: m,
		Thread:  fromThread(a.Thread),
		New:     a.IsNew,
		Merge:   a.Merge,
		Refs:    a.Refs,
		Parts:   parts,
		From:    from,
		To:      m.To,
		Cc:      m.Cc,
		Now:     now,
	}

	id, isNew, err := w.cache.IngestMessage(ctx, in)
	if err != nil {
		return 0, false, fmt.Errorf("worker: ingest message: %w", err)
	}

	return id, isNew, nil
}

// roleIs reports whether a folder's optional role equals want.
func roleIs(role *string, want string) bool {
	return role != nil && *role == want
}
