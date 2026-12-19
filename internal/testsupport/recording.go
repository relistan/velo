package testsupport

import (
	"context"
	"log/slog"
	"strings"
	"sync"
)

// Entry is one captured slog record: its level, message and flattened
// attributes.
type Entry struct {
	Level   slog.Level
	Message string
	Attrs   map[string]string
}

// state is the storage shared by a handler and every handler derived from it
// via WithAttrs/WithGroup, so records logged through a derived logger are
// still visible on the original handler.
type state struct {
	mu      sync.Mutex
	entries []Entry
}

// RecordingHandler is a slog.Handler that keeps every record in memory so a
// test can assert on what was logged. It is safe for concurrent use.
type RecordingHandler struct {
	state  *state
	attrs  []slog.Attr
	groups []string
}

// NewRecordingHandler returns an empty handler ready to be wrapped in a
// slog.Logger.
func NewRecordingHandler() *RecordingHandler {
	return &RecordingHandler{state: &state{}}
}

// Enabled reports every level as enabled so no record is filtered out.
func (h *RecordingHandler) Enabled(context.Context, slog.Level) bool {
	return true
}

// Handle captures the record together with the handler's accumulated attrs.
func (h *RecordingHandler) Handle(_ context.Context, r slog.Record) error {
	attrs := make(map[string]string, len(h.attrs)+r.NumAttrs())

	prefix := ""
	if len(h.groups) > 0 {
		prefix = strings.Join(h.groups, ".") + "."
	}

	for _, a := range h.attrs {
		attrs[prefix+a.Key] = a.Value.String()
	}

	r.Attrs(func(a slog.Attr) bool {
		attrs[prefix+a.Key] = a.Value.String()
		return true
	})

	h.state.mu.Lock()
	h.state.entries = append(h.state.entries, Entry{
		Level:   r.Level,
		Message: r.Message,
		Attrs:   attrs,
	})
	h.state.mu.Unlock()

	return nil
}

// WithAttrs returns a child handler carrying the given attrs and sharing the
// parent's storage.
func (h *RecordingHandler) WithAttrs(attrs []slog.Attr) slog.Handler {
	base := make([]slog.Attr, len(h.attrs), len(h.attrs)+len(attrs))
	copy(base, h.attrs)
	base = append(base, attrs...)

	return &RecordingHandler{
		state:  h.state,
		attrs:  base,
		groups: append([]string(nil), h.groups...),
	}
}

// WithGroup returns a child handler with the given group appended.
func (h *RecordingHandler) WithGroup(name string) slog.Handler {
	if name == "" {
		return h
	}

	return &RecordingHandler{
		state:  h.state,
		attrs:  append([]slog.Attr(nil), h.attrs...),
		groups: append(append([]string(nil), h.groups...), name),
	}
}

// Entries returns a deep copy of everything captured so far. The caller owns
// the result and may keep it.
func (h *RecordingHandler) Entries() []Entry {
	h.state.mu.Lock()
	defer h.state.mu.Unlock()

	out := make([]Entry, len(h.state.entries))
	for i, e := range h.state.entries {
		attrs := make(map[string]string, len(e.Attrs))
		for k, v := range e.Attrs {
			attrs[k] = v
		}
		out[i] = Entry{Level: e.Level, Message: e.Message, Attrs: attrs}
	}

	return out
}

// Messages returns just the messages of the captured records, in order.
func (h *RecordingHandler) Messages() []string {
	h.state.mu.Lock()
	defer h.state.mu.Unlock()

	out := make([]string, len(h.state.entries))
	for i, e := range h.state.entries {
		out[i] = e.Message
	}

	return out
}

// Text renders the captured records as newline-joined "message key=value ..."
// lines, so a test can search the whole log with strings.Contains.
func (h *RecordingHandler) Text() string {
	entries := h.Entries()
	lines := make([]string, 0, len(entries))

	for _, e := range entries {
		var b strings.Builder
		b.WriteString(e.Message)
		for k, v := range e.Attrs {
			b.WriteString(" ")
			b.WriteString(k)
			b.WriteString("=")
			b.WriteString(v)
		}
		lines = append(lines, b.String())
	}

	return strings.Join(lines, "\n")
}

// Contains reports whether the rendered log text contains sub.
func (h *RecordingHandler) Contains(sub string) bool {
	return strings.Contains(h.Text(), sub)
}
