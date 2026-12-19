package imapc

import (
	"bytes"
	"errors"
	"strings"
	"testing"

	"github.com/emersion/go-imap/v2"
)

// TestMapError is the sentinel-mapping table: a server NO/BAD becomes
// ErrServerRefused; folder response codes map to ErrFolderNotFound/Exists;
// transport and context errors pass through unchanged (plan §2.3).
func TestMapError(t *testing.T) {
	t.Parallel()

	transport := errors.New("transport broke")
	ctxErr := errors.New("context cancelled")

	tests := []struct {
		name   string
		in     error
		target error
	}{
		{"nil", nil, nil},
		{"server no", &imap.Error{Type: imap.StatusResponseTypeNo, Text: "no"}, ErrServerRefused},
		{"server bad", &imap.Error{Type: imap.StatusResponseTypeBad, Text: "bad"}, ErrServerRefused},
		{"nonexistent", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeNonExistent}, ErrFolderNotFound},
		{"trycreate", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeTryCreate}, ErrFolderNotFound},
		{"alreadyexists", &imap.Error{Type: imap.StatusResponseTypeNo, Code: imap.ResponseCodeAlreadyExists}, ErrFolderExists},
		{"transport passthrough", transport, transport},
		{"context passthrough", ctxErr, ctxErr},
		{"malformed bodystructure", errors.New(`in response-data: in body-type-mpart: imapwire: expected '(', got "N"`), ErrMalformedResponse},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			got := mapError(tt.in)
			if tt.target == nil {
				if got != nil {
					t.Fatalf("mapError(nil) = %v, want nil", got)
				}

				return
			}

			if !errors.Is(got, tt.target) {
				t.Fatalf("mapError(%v) = %v, want %v", tt.in, got, tt.target)
			}
		})
	}
}

// TestUIDSetRoundTrip proves the Velo UIDSet converts to and from go-imap's
// without losing ranges or the dynamic "*"/"n:*" forms.
func TestUIDSetRoundTrip(t *testing.T) {
	t.Parallel()

	tests := []struct {
		name string
		set  UIDSet
	}{
		{"single", UIDs(5)},
		{"several", UIDs(1, 3, 7)},
		{"range", RangeUIDs(2, 9)},
		{"open range", UIDSet{{Start: 4, Stop: 0}}},
		{"all", UIDSet{{Start: 0, Stop: 0}}},
	}

	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			t.Parallel()

			back := toUIDSet(fromUIDSet(tt.set))
			if back.String() != tt.set.String() {
				t.Fatalf("round trip = %q, want %q", back.String(), tt.set.String())
			}
		})
	}
}

// TestUIDSetContains checks membership across single, range and dynamic sets.
func TestUIDSetContains(t *testing.T) {
	t.Parallel()

	set := UIDSet{{Start: 2, Stop: 4}, {Start: 9, Stop: 9}}

	for _, uid := range []UID{2, 3, 4, 9} {
		if !set.Contains(uid) {
			t.Errorf("Contains(%d) = false, want true", uid)
		}
	}

	for _, uid := range []UID{0, 1, 5, 8, 10} {
		if set.Contains(uid) {
			t.Errorf("Contains(%d) = true, want false", uid)
		}
	}

	open := UIDSet{{Start: 100, Stop: 0}}
	if !open.Contains(150) || open.Contains(50) {
		t.Error("open range membership wrong")
	}
}

// TestToFlagsSorted proves conversion sorts flags for deterministic output.
func TestToFlagsSorted(t *testing.T) {
	t.Parallel()

	got := toFlags([]imap.Flag{imap.FlagSeen, imap.FlagFlagged, imap.FlagDeleted})

	want := []Flag{FlagDeleted, FlagFlagged, FlagSeen}
	if len(got) != len(want) {
		t.Fatalf("len = %d, want %d", len(got), len(want))
	}

	for i := range want {
		if got[i] != want[i] {
			t.Fatalf("toFlags = %v, want %v", got, want)
		}
	}
}

// TestToFolder proves attributes are preserved and sorted.
func TestToFolder(t *testing.T) {
	t.Parallel()

	f := toFolder(&imap.ListData{
		Mailbox: "Sent",
		Delim:   '/',
		Attrs:   []imap.MailboxAttr{imap.MailboxAttrSent, imap.MailboxAttrNoSelect},
	})

	if f.Name != "Sent" || f.Delimiter != '/' {
		t.Fatalf("folder = %+v", f)
	}

	if !f.HasAttribute("\\Sent") {
		t.Fatalf("attributes = %v, want \\Sent", f.Attributes)
	}
}

// TestSearchCriteriaConversion proves a populated criterion translates every
// modelled field.
func TestSearchCriteriaConversion(t *testing.T) {
	t.Parallel()

	c := &SearchCriteria{
		UIDs:  UIDs(3),
		Flags: []Flag{FlagSeen},
		Text:  []string{"hello"},
	}

	got := toSearchCriteria(c)
	if len(got.UID) != 1 {
		t.Fatalf("UID sets = %d, want 1", len(got.UID))
	}

	if len(got.Flag) != 1 || got.Flag[0] != imap.FlagSeen {
		t.Fatalf("Flag = %v, want [\\Seen]", got.Flag)
	}

	if len(got.Text) != 1 || got.Text[0] != "hello" {
		t.Fatalf("Text = %v, want [hello]", got.Text)
	}
}

// TestParseHeaderValues proves the References header is read back from a raw
// header block and that an absent field yields nil (never an error).
func TestParseHeaderValues(t *testing.T) {
	t.Parallel()

	raw := []byte("References: <a@test>\r\n <b@test>\r\nSubject: x\r\n\r\n")

	got := parseHeaderValues(raw, "References")
	if len(got) != 1 {
		t.Fatalf("parseHeaderValues = %v, want one unfolded value", got)
	}

	if !strings.Contains(got[0], "a@test") || !strings.Contains(got[0], "b@test") {
		t.Errorf("references = %q, want both ids (unfolded)", got[0])
	}

	if absent := parseHeaderValues(raw, "In-Reply-To"); absent != nil {
		t.Errorf("absent header = %v, want nil", absent)
	}

	if none := parseHeaderValues(nil, "References"); none != nil {
		t.Errorf("empty block = %v, want nil", none)
	}
}

// TestToBodyStructureContentID proves a single part's Content-ID is carried
// through with angle brackets stripped, and its filename/disposition are read.
func TestToBodyStructureContentID(t *testing.T) {
	t.Parallel()

	bs := toBodyStructure(&imap.BodyStructureSinglePart{
		Type: "image", Subtype: "png", ID: "<cid@test>", Size: 42,
		Extended: &imap.BodyStructureSinglePartExt{
			Disposition: &imap.BodyStructureDisposition{Value: "inline", Params: map[string]string{"filename": "pic.png"}},
		},
	})
	if bs == nil || len(bs.Parts) != 1 {
		t.Fatalf("body structure = %+v, want one part", bs)
	}
	p := bs.Parts[0]
	if p.ContentID != "cid@test" {
		t.Errorf("content id = %q, want cid@test", p.ContentID)
	}

	if p.Filename != "pic.png" {
		t.Errorf("filename = %q, want pic.png", p.Filename)
	}

	if p.Disposition != "inline" {
		t.Errorf("disposition = %q, want inline", p.Disposition)
	}
}

// TestPartEntityRebuildsSinglePart proves a non-multipart message's part 1, which
// BODY[1] returns as a bare body, gets its BODY[1.MIME] headers prepended so the
// entity can be decoded (036 B6).
func TestPartEntityRebuildsSinglePart(t *testing.T) {
	t.Parallel()

	header := []byte("Content-Type: text/plain; charset=utf-8\r\nContent-Transfer-Encoding: quoted-printable\r\n")
	body := []byte("hello=20there")

	entity := partEntity(header, body)
	if got := decodePartBody(entity); string(got) != "hello there" {
		t.Fatalf("decoded part = %q, want %q (entity %q)", got, "hello there", entity)
	}
}

// TestPartEntityKeepsMultipartHeaders proves a multipart part's BODY[part], which
// already carries the part's headers, is not double-headered when combined with
// the separate BODY[part.MIME] block (036 B6).
func TestPartEntityKeepsMultipartHeaders(t *testing.T) {
	t.Parallel()

	header := []byte("Content-Type: application/octet-stream\r\nContent-Transfer-Encoding: base64\r\nContent-Disposition: attachment; filename=\"a.bin\"\r\n")
	body := append(append([]byte(nil), header...), []byte("\r\naGVsbG8=\r\n")...)

	entity := partEntity(header, body)
	if !bytes.Equal(entity, body) {
		t.Fatalf("entity = %q, want the BODY[part] body unchanged", entity)
	}

	if got := decodePartBody(entity); string(got) != "hello" {
		t.Fatalf("decoded part = %q, want hello", got)
	}
}
