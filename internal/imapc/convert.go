package imapc

import (
	"bytes"
	"encoding/base64"
	"errors"
	"fmt"
	"io"
	"mime/quotedprintable"
	"sort"
	"strings"

	"github.com/emersion/go-imap/v2"
	"github.com/emersion/go-imap/v2/imapclient"
	gomail "net/mail"
	"net/textproto"
)

// This file is the only place that touches go-imap's response types: the
// Session's real methods call these helpers to translate library values into
// Velo's types and to collapse library errors into the package's sentinels.
// Every helper is pure, so the mapping is table-testable without a server
// (plan §5).

// mapError collapses a go-imap command error into a Velo sentinel. A server
// NO/BAD becomes ErrServerRefused (wrapping ctx); folder-specific response
// codes become ErrFolderNotFound/ErrFolderExists. Transport and context errors
// pass through unchanged so netguard sentinels and cancellation survive. The
// wrap is for logs only: callers match the sentinel and never render the chain
// (P2, plan §2.3).
func mapError(err error) error {
	if err == nil {
		return nil
	}

	var imapErr *imap.Error
	if !errors.As(err, &imapErr) {
		if isMalformedResponse(err) {
			return fmt.Errorf("%w: %w", ErrMalformedResponse, err)
		}

		return err
	}

	switch imapErr.Code {
	case imap.ResponseCodeNonExistent, imap.ResponseCodeTryCreate:
		return fmt.Errorf("%w: %w", ErrFolderNotFound, err)
	case imap.ResponseCodeAlreadyExists:
		return fmt.Errorf("%w: %w", ErrFolderExists, err)
	}

	return fmt.Errorf("%w: %w", ErrServerRefused, err)
}

// isMalformedResponse reports whether err is a go-imap wire decode failure. The
// library reports a BODYSTRUCTURE it cannot parse as a plain error whose text
// carries the "imapwire:" and "in response-data:" prefixes (for example
// `expected '(', got "N"` when a server sends NIL where a list is required);
// there is no typed error to match (velo-4og).
func isMalformedResponse(err error) bool {
	msg := err.Error()

	return strings.Contains(msg, "imapwire:") ||
		strings.HasPrefix(msg, "in response-data:") ||
		strings.HasPrefix(msg, "in response:")
}

// fromUIDSet converts a Velo UIDSet into a go-imap UIDSet.
func fromUIDSet(set UIDSet) imap.UIDSet {
	var out imap.UIDSet

	for _, r := range set {
		switch {
		case r.Start == 0 && r.Stop == 0:
			out.AddNum(0) // "*"
		case r.Stop == 0:
			out.AddRange(imap.UID(r.Start), 0) // n:*
		case r.Start == r.Stop:
			out.AddNum(imap.UID(r.Start))
		default:
			out.AddRange(imap.UID(r.Start), imap.UID(r.Stop))
		}
	}

	return out
}

// toUIDSet converts a go-imap UIDSet into a Velo UIDSet, preserving ranges.
func toUIDSet(set imap.UIDSet) UIDSet {
	out := make(UIDSet, 0, len(set))
	for _, r := range set {
		out = append(out, UIDRange{Start: UID(r.Start), Stop: UID(r.Stop)})
	}

	return out
}

// fromFlags converts Velo flags into go-imap flags.
func fromFlags(flags []Flag) []imap.Flag {
	if flags == nil {
		return nil
	}

	out := make([]imap.Flag, len(flags))
	for i, f := range flags {
		out[i] = imap.Flag(f)
	}

	return out
}

// toFlags converts go-imap flags into sorted Velo flags.
func toFlags(flags []imap.Flag) []Flag {
	if flags == nil {
		return nil
	}

	out := make([]Flag, len(flags))
	for i, f := range flags {
		out[i] = Flag(f)
	}

	sort.Slice(out, func(i, j int) bool { return out[i] < out[j] })

	return out
}

// toFolder converts LIST data into a Folder.
func toFolder(data *imap.ListData) Folder {
	f := Folder{Name: data.Mailbox, Delimiter: data.Delim}
	for _, attr := range data.Attrs {
		f.Attributes = append(f.Attributes, string(attr))
	}

	sort.Strings(f.Attributes)

	return f
}

// toSelectData converts SELECT data into Velo's SelectData.
func toSelectData(data *imap.SelectData) SelectData {
	return SelectData{
		Flags:          toFlags(data.Flags),
		PermanentFlags: toFlags(data.PermanentFlags),
		NumMessages:    data.NumMessages,
		UIDNext:        UID(data.UIDNext),
		UIDValidity:    data.UIDValidity,
		HighestModSeq:  data.HighestModSeq,
		ReadOnly:       data.ReadOnly,
	}
}

// toStatusData converts STATUS data into Velo's StatusData.
func toStatusData(data *imap.StatusData) StatusData {
	return StatusData{
		Mailbox:       data.Mailbox,
		NumMessages:   data.NumMessages,
		NumUnseen:     data.NumUnseen,
		UIDNext:       UID(data.UIDNext),
		UIDValidity:   data.UIDValidity,
		HighestModSeq: data.HighestModSeq,
	}
}

// toEnvelope converts a go-imap envelope into Velo's Envelope.
func toEnvelope(env *imap.Envelope) *Envelope {
	if env == nil {
		return nil
	}

	return &Envelope{
		Date:      env.Date,
		Subject:   env.Subject,
		From:      toAddresses(env.From),
		Sender:    toAddresses(env.Sender),
		ReplyTo:   toAddresses(env.ReplyTo),
		To:        toAddresses(env.To),
		Cc:        toAddresses(env.Cc),
		Bcc:       toAddresses(env.Bcc),
		InReplyTo: append([]string(nil), env.InReplyTo...),
		MessageID: env.MessageID,
	}
}

// toAddresses converts go-imap addresses.
func toAddresses(addrs []imap.Address) []Address {
	if len(addrs) == 0 {
		return nil
	}

	out := make([]Address, len(addrs))
	for i, a := range addrs {
		out[i] = Address{Name: a.Name, Mailbox: a.Mailbox, Host: a.Host}
	}

	return out
}

// toBodyStructure summarises a go-imap body structure by walking it.
func toBodyStructure(bs imap.BodyStructure) *BodyStructure {
	if bs == nil {
		return nil
	}

	out := &BodyStructure{MediaType: bs.MediaType()}
	bs.Walk(func(path []int, part imap.BodyStructure) bool {
		p := BodyPart{Path: append([]int(nil), path...), MediaType: part.MediaType()}

		if single, ok := part.(*imap.BodyStructureSinglePart); ok {
			p.Params = single.Params
			p.Size = single.Size
			p.Encoding = single.Encoding
			p.Filename = single.Filename()
			p.ContentID = strings.Trim(single.ID, "<>")

			if d := single.Disposition(); d != nil {
				p.Disposition = d.Value
			}
		} else if multi, ok := part.(*imap.BodyStructureMultiPart); ok {
			if d := multi.Disposition(); d != nil {
				p.Disposition = d.Value
			}
		}

		out.Parts = append(out.Parts, p)

		return true
	})

	return out
}

// toMessage converts a fetched message buffer into Velo's Message. bodySection
// and refsSection are the exact sections requested, so the right bytes are
// picked out of a buffer that may carry several sections.
func toMessage(
	buf *imapclient.FetchMessageBuffer,
	bodySection, partSection, partMIMESection, refsSection, headerSection *imap.FetchItemBodySection,
) Message {
	msg := Message{
		UID:          UID(buf.UID),
		SeqNum:       buf.SeqNum,
		ModSeq:       buf.ModSeq,
		Flags:        toFlags(buf.Flags),
		InternalDate: buf.InternalDate,
		Size:         buf.RFC822Size,
		Envelope:     toEnvelope(buf.Envelope),
		Body:         toBodyStructure(buf.BodyStructure),
	}

	if bodySection != nil {
		msg.BodyBytes = append([]byte(nil), buf.FindBodySection(bodySection)...)
	}

	if partSection != nil {
		partBody := buf.FindBodySection(partSection)
		partHeader := []byte(nil)
		if partMIMESection != nil {
			partHeader = buf.FindBodySection(partMIMESection)
		}

		msg.PartMIME = partEntity(partHeader, partBody)
		msg.PartBytes = decodePartBody(msg.PartMIME)
	}

	if headerSection != nil {
		msg.HeaderBytes = append([]byte(nil), buf.FindBodySection(headerSection)...)
	}

	if refsSection != nil {
		msg.References = parseHeaderValues(buf.FindBodySection(refsSection), "References")
	}

	return msg
}

// partEntity rebuilds a part's full MIME entity from the BODY[part] body and
// the BODY[part.MIME] header block. Multipart parts already include their
// headers in BODY[part]; a non-multipart message's part 1 does not, so the
// separate header block is prepended there (036 B6).
func partEntity(header, body []byte) []byte {
	if len(body) == 0 {
		return append([]byte(nil), header...)
	}

	if len(header) == 0 || bodyCarriesMIMEHeaders(body) {
		return append([]byte(nil), body...)
	}

	entity := make([]byte, 0, len(header)+2+len(body))
	entity = append(entity, bytes.TrimRight(header, "\r\n")...)
	entity = append(entity, '\r', '\n', '\r', '\n')

	return append(entity, body...)
}

// bodyCarriesMIMEHeaders reports whether BODY[part] already included the part's
// headers, as it does for a part of a multipart message. A non-multipart
// message's part 1 is only the body, so its headers must be prepended.
func bodyCarriesMIMEHeaders(body []byte) bool {
	msg, err := gomail.ReadMessage(bytes.NewReader(body))
	if err != nil {
		return false
	}

	for _, name := range []string{"Content-Type", "Content-Transfer-Encoding", "Content-Disposition", "Content-ID", "MIME-Version"} {
		if msg.Header.Get(name) != "" {
			return true
		}
	}

	return false
}

// decodePartBody strips a MIME entity's header block and decodes its body from
// Content-Transfer-Encoding (base64 or quoted-printable) so a download serves the
// original bytes. A body that cannot be decoded is returned as-is.
func decodePartBody(entity []byte) []byte {
	if len(entity) == 0 {
		return nil
	}

	msg, err := gomail.ReadMessage(bytes.NewReader(entity))
	if err != nil {
		return append([]byte(nil), entity...)
	}

	body, err := io.ReadAll(msg.Body)
	if err != nil {
		return nil
	}

	return decodeTransfer(msg.Header, body)
}

// headerGetter is the Get method net/mail.Header and textproto.MIMEHeader share.
type headerGetter interface{ Get(string) string }

// decodeTransfer reverses a body's Content-Transfer-Encoding.
func decodeTransfer(h headerGetter, body []byte) []byte {
	switch strings.ToLower(strings.TrimSpace(h.Get("Content-Transfer-Encoding"))) {
	case "base64":
		clean := make([]byte, 0, len(body))
		for _, b := range body {
			if b != '\r' && b != '\n' && b != ' ' && b != '\t' {
				clean = append(clean, b)
			}
		}

		out, err := base64.StdEncoding.DecodeString(string(clean))
		if err != nil {
			return body
		}

		return out
	case "quoted-printable":
		out, err := io.ReadAll(quotedprintable.NewReader(bytes.NewReader(body)))
		if err != nil {
			return body
		}

		return out
	default:
		return body
	}
}

// parseHeaderValues extracts the unfolded values of one header field from a raw
// header block (as returned by BODY.PEEK[HEADER.FIELDS (...)]). Continuation
// lines are joined with a space; the result is the header's logical value.
func parseHeaderValues(raw []byte, field string) []string {
	if len(raw) == 0 {
		return nil
	}

	msg, err := gomail.ReadMessage(bytes.NewReader(raw))
	if err != nil {
		return nil
	}

	values := msg.Header[textproto.CanonicalMIMEHeaderKey(field)]
	if len(values) == 0 {
		return nil
	}

	out := make([]string, 0, len(values))
	for _, v := range values {
		if v != "" {
			out = append(out, v)
		}
	}

	return out
}

// toSearchCriteria converts Velo's criteria into go-imap's.
func toSearchCriteria(c *SearchCriteria) *imap.SearchCriteria {
	if c == nil {
		return &imap.SearchCriteria{}
	}

	out := &imap.SearchCriteria{
		Flag:    fromFlags(c.Flags),
		NotFlag: fromFlags(c.NotFlags),
		Since:   c.Since,
		Before:  c.Before,
		Larger:  c.Larger,
		Smaller: c.Smaller,
		Text:    append([]string(nil), c.Text...),
		Body:    append([]string(nil), c.Body...),
	}
	if !c.UIDs.IsEmpty() {
		out.UID = []imap.UIDSet{fromUIDSet(c.UIDs)}
	}

	for _, h := range c.Header {
		out.Header = append(out.Header, imap.SearchCriteriaHeaderField{Key: h.Key, Value: h.Value})
	}

	for i := range c.Not {
		out.Not = append(out.Not, *toSearchCriteria(&c.Not[i]))
	}

	for i := range c.Or {
		out.Or = append(out.Or, [2]imap.SearchCriteria{
			*toSearchCriteria(&c.Or[i][0]),
			*toSearchCriteria(&c.Or[i][1]),
		})
	}

	return out
}
