package api

import (
	"encoding/json"
	"log/slog"
	"net/http"
	"time"

	"velo/internal/events"
)

// This file is the event-stream end of the §14.3 wire (plan §2): one
// authenticated Server-Sent Events stream per browser, carrying only hints.
//
// The handler subscribes to the hub for the session's user, writes each event as
// an `event:`/`data:` frame and flushes it, and sends a `: keep-alive` comment
// every 25 s from the injected clock so proxies do not idle-close the stream. It
// touches the user's worker on subscribe and on each keep-alive tick, because
// an open stream counts as activity (SPEC §7) and must not let the worker
// idle-stop. It returns on client disconnect, hub close (shutdown) or write
// failure, and it stops its keep-alive timer and unsubscribes on every exit
// path.

// keepAliveInterval is the SPEC §14.3 comment cadence (plan §2).
const keepAliveInterval = 25 * time.Second

// serveEvents answers GET /api/events (SPEC §14.3). Authentication runs first, so
// a signed-out request is the normal 401 JSON envelope before any streaming
// header — EventSource cannot read that status, and the browser just reconnects.
func (s *server) serveEvents(w http.ResponseWriter, r *http.Request) {
	if !methodAllowed(r, http.MethodGet) {
		s.writeMethodNotAllowed(w, r, http.MethodGet)

		return
	}

	sess, _, ok := s.withSession(w, r)
	if !ok {
		return
	}

	if s.deps.Events == nil {
		writeFailure(w, s.apiLogger(), Failure{
			Status: http.StatusServiceUnavailable, Code: "unavailable",
			Message: "The event stream is unavailable.",
		})

		return
	}

	// Subscribe before writing any streaming header, so the moment a client sees
	// the response headers the subscription exists (a publish cannot beat it) and
	// a failed writer still unsubscribes via defer.
	ch, cancel := s.deps.Events.Subscribe(sess.userID)
	defer cancel()

	// An open stream counts as activity (SPEC §7): touch the worker on
	// subscribe and on every keep-alive tick below, so a tab left open on the
	// inbox never lets the worker idle-stop and take IMAP push with it.
	s.deps.Workers.Touch(sess.userID)

	// Proxies buffer as well as idle-close, so disable caching and nginx's
	// buffering alongside the keep-alive comments (plan §3, SPEC §17).
	h := w.Header()
	h.Set("Content-Type", "text/event-stream")
	h.Set("Cache-Control", "no-cache")
	h.Set("X-Accel-Buffering", "no")
	w.WriteHeader(http.StatusOK)

	rc := http.NewResponseController(w)
	_ = rc.Flush()

	timer := s.deps.Clock.NewTimer(keepAliveInterval)
	defer timer.Stop()

	ctx := r.Context()

	for {
		select {
		case <-ctx.Done():
			return
		case ev, ok := <-ch:
			if !ok {
				// The hub closed: shutdown is draining, so end the stream.
				return
			}

			if !writeEventFrame(w, rc, s.apiLogger(), ev) {
				return
			}
		case <-timer.Chan():
			s.deps.Workers.Touch(sess.userID)

			if _, err := w.Write([]byte(": keep-alive\n\n")); err != nil {
				return
			}

			if err := rc.Flush(); err != nil {
				return
			}

			timer.Reset(keepAliveInterval)
		}
	}
}

// writeEventFrame writes one `event:`/`data:` frame and flushes it, reporting
// whether the write succeeded. A payload that cannot be marshalled is logged and
// skipped rather than ending the stream (events are hints).
func writeEventFrame(w http.ResponseWriter, rc *http.ResponseController, log *slog.Logger, ev events.Event) bool {
	data, err := json.Marshal(ev.Data)
	if err != nil {
		log.Error("api: marshal event", "event", ev.Name, "error", err)

		return true
	}

	frame := make([]byte, 0, len(ev.Name)+len(data)+16)
	frame = append(frame, "event: "...)
	frame = append(frame, ev.Name...)
	frame = append(frame, "\ndata: "...)
	frame = append(frame, data...)
	frame = append(frame, "\n\n"...)

	if _, err := w.Write(frame); err != nil {
		return false
	}

	return rc.Flush() == nil
}
