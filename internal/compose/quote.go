package compose

import (
	"html"
	"strings"

	"velo/internal/thread"
)

// attributionFormat is the citation line's date layout (Gmail's).
const attributionFormat = "Mon, 2 Jan 2006 at 15:04"

// attribution returns the Gmail-style citation line for o, e.g.
// "On Tue, 3 Mar 2026 at 14:02, Ann Lee <a@b.c> wrote:". The date is formatted
// in the original's zone; an empty display name leaves a bare <addr>.
func attribution(o Original) string {
	return "On " + o.Date.Format(attributionFormat) + ", " + displayAddress(o.From) + " wrote:"
}

// displayAddress renders "Name <addr>" or, with no name, "<addr>".
func displayAddress(a Address) string {
	if a.Name == "" {
		return "<" + a.Addr + ">"
	}

	return a.Name + " <" + a.Addr + ">"
}

// ReplyQuote builds the quoted-reply body: the attribution line and the
// original below a blockquote, as Gmail does. It returns the HTML for the
// editor and the text/plain form; the text is HTMLToText of the HTML, so the two
// always agree (§5).
func ReplyQuote(o Original) (string, string) {
	var b strings.Builder

	b.WriteString(`<div><br></div><div class="gmail_quote">`)
	b.WriteString(`<div class="gmail_attr">`)
	b.WriteString(html.EscapeString(attribution(o)))
	b.WriteString(`</div><blockquote class="gmail_quote" type="cite">`)
	b.WriteString(o.HTML)
	b.WriteString(`</blockquote></div>`)

	h := b.String()

	return h, HTMLToText(h)
}

// ForwardBlock builds the forwarded-message block: Gmail's "Forwarded message"
// header lines, a blank line, then the original body, all in one
// div.gmail_forward with <br> breaks so 026 can seed the editor. The text form
// is HTMLToText of the HTML.
func ForwardBlock(o Original) (string, string) {
	lines := []string{
		"---------- Forwarded message ---------",
		"From: " + displayAddress(o.From),
		"Date: " + o.Date.Format(attributionFormat),
		"Subject: " + o.Subject,
	}

	if len(o.To) > 0 {
		lines = append(lines, "To: "+addressList(o.To))
	}

	if len(o.Cc) > 0 {
		lines = append(lines, "Cc: "+addressList(o.Cc))
	}

	var b strings.Builder

	b.WriteString(`<div class="gmail_forward">`)

	for i, line := range lines {
		if i > 0 {
			b.WriteString(`<br>`)
		}

		b.WriteString(html.EscapeString(line))
	}

	b.WriteString(`<p></p>`)
	b.WriteString(o.HTML)
	b.WriteString(`</div>`)

	h := b.String()

	return h, HTMLToText(h)
}

// addressList renders a comma-separated address list for a header line.
func addressList(addrs []Address) string {
	parts := make([]string, len(addrs))
	for i, a := range addrs {
		parts[i] = displayAddress(a)
	}

	return strings.Join(parts, ", ")
}

// ReplySubject returns s with a "Re:" prefix unless it already leads with a
// reply token. "Fwd: x" becomes "Re: Fwd: x"; an empty subject becomes "Re:".
func ReplySubject(s string) string {
	if s == "" {
		return "Re:"
	}

	if thread.LeadingPrefix(s) == thread.PrefixReply {
		return s
	}

	return "Re: " + s
}

// ForwardSubject returns s with a "Fwd:" prefix unless it already leads with a
// forward token. An empty subject becomes "Fwd:".
func ForwardSubject(s string) string {
	if s == "" {
		return "Fwd:"
	}

	if thread.LeadingPrefix(s) == thread.PrefixForward {
		return s
	}

	return "Fwd: " + s
}

// Reply builds the compose Message for a reply to o: recipients, subject,
// threading headers and the quoted body. With opts.All it also fills Cc from
// the original's To and Cc, minus the user and minus To.
func Reply(o Original, opts ReplyOptions) Message {
	me := newAddressSet(opts.Me)

	primary := o.ReplyTo
	if primary.Addr == "" {
		primary = o.From
	}

	// A reply to the user's own message goes to the first non-me recipient.
	if me.has(primary) {
		if first, ok := firstNonMe(append(append([]Address{}, o.To...), o.Cc...), me); ok {
			primary = first
		}
	}

	m := Message{
		From:       opts.From,
		To:         []Address{primary},
		Subject:    ReplySubject(o.Subject),
		InReplyTo:  o.MessageID,
		References: replyReferences(o),
	}

	if opts.All {
		m.Cc = replyCc(o, me, primary)
	}

	m.Body.HTML, m.Body.Text = ReplyQuote(o)

	return m
}

// replyReferences is the parent's References plus its Message-ID, deduped and
// trimmed to the newest 20.
func replyReferences(o Original) []string {
	refs := append([]string{}, o.References...)
	if o.MessageID != "" {
		refs = append(refs, o.MessageID)
	}

	return dedupeNewest(refs, 20)
}

// replyCc is the original's To and Cc minus the user and the primary recipient.
func replyCc(o Original, me *addressSet, primary Address) []Address {
	var out []Address

	seen := newAddressSet(nil)
	seen.add(primary.Addr)

	for _, a := range append(append([]Address{}, o.To...), o.Cc...) {
		if a.Addr == "" || me.has(a) || seen.has(a) {
			continue
		}

		seen.add(a.Addr)

		out = append(out, a)
	}

	return out
}

// Forward builds the compose Message for a forward of o: subject, the forwarded
// block and the original's non-inline attachments. It sets no recipients. The
// attachments are part refs, so it cannot go straight to Build.
//
// It records the original's Message-ID in ForwardedFrom (not InReplyTo: a
// forward is not a reply, so it inherits no thread and the original gets
// $Forwarded, not \Answered, when the message is sent — SPEC §12.4).
func Forward(o Original, opts ForwardOptions) Message {
	m := Message{
		From:          opts.From,
		Subject:       ForwardSubject(o.Subject),
		ForwardedFrom: o.MessageID,
	}

	m.Body.HTML, m.Body.Text = ForwardBlock(o)

	for _, p := range o.Parts {
		if p.Inline {
			continue
		}

		ct := p.ContentType
		if ct == "" {
			ct = "application/octet-stream"
		}

		m.Attachments = append(m.Attachments, Attachment{
			Filename:    p.Filename,
			ContentType: ct,
			Ref:         &PartRef{MessageRowID: p.MessageRowID, Part: p.Part},
		})
	}

	return m
}

// dedupeNewest removes duplicates (keeping first-seen order) and trims to the
// newest n entries.
func dedupeNewest(items []string, n int) []string {
	seen := make(map[string]struct{}, len(items))
	out := make([]string, 0, len(items))

	for _, s := range items {
		if s == "" {
			continue
		}

		if _, ok := seen[s]; ok {
			continue
		}

		seen[s] = struct{}{}

		out = append(out, s)
	}

	if n > 0 && len(out) > n {
		out = out[len(out)-n:]
	}

	return out
}

// addressSet is a set of bare addresses, used to subtract the user from reply
// recipients.
type addressSet struct {
	m map[string]struct{}
}

func newAddressSet(addrs []Address) *addressSet {
	s := &addressSet{m: make(map[string]struct{}, len(addrs))}

	for _, a := range addrs {
		s.add(a.Addr)
	}

	return s
}

func (s *addressSet) add(addr string) {
	if addr != "" {
		s.m[strings.ToLower(addr)] = struct{}{}
	}
}

func (s *addressSet) has(a Address) bool {
	_, ok := s.m[strings.ToLower(a.Addr)]

	return ok
}

// firstNonMe returns the first address that is not the user.
func firstNonMe(addrs []Address, me *addressSet) (Address, bool) {
	for _, a := range addrs {
		if a.Addr != "" && !me.has(a) {
			return a, true
		}
	}

	return Address{}, false
}
