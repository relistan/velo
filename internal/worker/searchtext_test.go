package worker

import (
	"strings"
	"testing"
)

// This file tests the searchable-text extractor directly (029 review B10). The
// pass-level tests (search_test.go) prove the extraction reaches the local query;
// these pin the extractor's own contract: the index is the union of every
// readable text part (including one bounded message/rfc822 descent), the snippet
// still derives from the preferred part, and a genuinely text-less message stays
// textAbsent so the caller may mark it checked.

// TestSearchableTextIndexesUnionOfParts proves the index is the union of the plain
// and HTML alternatives rather than only the preferred part, so a term the HTML
// prose lacks but the plain part holds survives extraction (029 review B10).
func TestSearchableTextIndexesUnionOfParts(t *testing.T) {
	t.Parallel()

	raw := []byte("From: a@test\r\nTo: b@test\r\nSubject: booking\r\n" +
		"MIME-Version: 1.0\r\nContent-Type: multipart/alternative; boundary=B\r\n\r\n" +
		"--B\r\nContent-Type: text/plain\r\n\r\nThe plain zanzibar reference.\r\n" +
		"--B\r\nContent-Type: text/html\r\n\r\n<p>Please see the report attached.</p>\r\n--B--\r\n")

	got := searchableText(raw)

	if got.Extraction != textFound {
		t.Fatalf("extraction = %v, want textFound", got.Extraction)
	}

	if !strings.Contains(got.Text, "zanzibar") {
		t.Errorf("index lost the plain part's term: %q", got.Text)
	}

	if !strings.Contains(got.Text, "Please see the report attached.") {
		t.Errorf("index lost the HTML part's prose: %q", got.Text)
	}

	// The snippet source is still the part a reader sees (the HTML alternative),
	// so the union does not change what a row previews.
	if want := "Please see the report attached."; got.Preview != want {
		t.Errorf("preview = %q, want the preferred HTML part %q", got.Preview, want)
	}
}

// TestSearchableTextDescendsForwardedMessage proves a message/rfc822 part is
// indexed (with one bounded descent), so a forward whose only match sits in the
// embedded message is searchable, and that the forward-as-attachment form (which
// carries a Content-Disposition) is still descended (029 review B10).
func TestSearchableTextDescendsForwardedMessage(t *testing.T) {
	t.Parallel()

	for name, disp := range map[string]string{
		"inline":     "",
		"attachment": "Content-Disposition: attachment; filename=\"forwarded.eml\"\r\n",
	} {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			raw := []byte("From: a@test\r\nTo: b@test\r\nSubject: fwd\r\n" +
				"MIME-Version: 1.0\r\nContent-Type: multipart/mixed; boundary=M\r\n\r\n" +
				"--M\r\nContent-Type: text/plain\r\n\r\n---------- Forwarded message ----------\r\n" +
				"--M\r\nContent-Type: message/rfc822\r\n" + disp + "\r\n" +
				"From: c@test\r\nTo: a@test\r\nSubject: inner\r\nContent-Type: text/plain\r\n\r\n" +
				"the forwarded zanzibar body\r\n--M--\r\n")

			got := searchableText(raw)

			if got.Extraction != textFound {
				t.Fatalf("extraction = %v, want textFound", got.Extraction)
			}

			if !strings.Contains(got.Text, "zanzibar") {
				t.Errorf("index lost the forwarded message's term: %q", got.Text)
			}
		})
	}
}

// TestSearchableTextControlsStayAbsent proves the B8 controls do not regress under
// the union rule: an attachment-only message, a text/plain part sent as an
// attachment, and an image-only HTML part with no plain alternative all yield no
// body text (textAbsent), so the caller still marks them checked rather than
// retrying them forever (029 review B10, (c)). A message's *body* is what search
// indexes; an explicit attachment is not the body.
func TestSearchableTextControlsStayAbsent(t *testing.T) {
	t.Parallel()

	cases := map[string]string{
		"attachment only": "From: a@test\r\nTo: b@test\r\nSubject: q\r\nMIME-Version: 1.0\r\n" +
			"Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
			"--B\r\nContent-Type: application/pdf\r\nContent-Disposition: attachment; filename=\"r.pdf\"\r\n" +
			"Content-Transfer-Encoding: base64\r\n\r\nJVBERi0xLjQK\r\n--B--\r\n",
		"text attachment only": "From: a@test\r\nTo: b@test\r\nSubject: q\r\nMIME-Version: 1.0\r\n" +
			"Content-Type: multipart/mixed; boundary=B\r\n\r\n" +
			"--B\r\nContent-Type: text/plain\r\nContent-Disposition: attachment; filename=\"notes.txt\"\r\n" +
			"\r\nzanzibar inside an attached text file\r\n--B--\r\n",
		"image-only html": "From: a@test\r\nTo: b@test\r\nSubject: q\r\nMIME-Version: 1.0\r\n" +
			"Content-Type: text/html\r\n\r\n<html><body><p><img src=\"logo.png\"></p></body></html>\r\n",
	}

	for name, raw := range cases {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			got := searchableText([]byte(raw))
			if got.Text != "" {
				t.Errorf("text = %q, want none", got.Text)
			}

			if got.Extraction != textAbsent {
				t.Errorf("extraction = %v, want textAbsent", got.Extraction)
			}
		})
	}
}
