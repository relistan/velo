package compose_test

import (
	"strings"
	"testing"

	"github.com/hexops/autogold/v2"

	"velo/internal/compose"
	"velo/internal/compose/composetest"
)

// goldenCases builds the messages whose raw bytes are golden-pinned. Each uses
// the injected clock and deterministic IDSource, so the bytes are exact. The
// golden normalizes nothing but the Message-ID and boundary, which the
// deterministic IDs already fix.
func goldenCases() map[string]compose.Message {
	withAttachment := baseMessage()
	withAttachment.Subject = "With an attachment"
	withAttachment.Attachments = []compose.Attachment{
		{Filename: "notes.txt", ContentType: "text/plain", Data: []byte("attached text\n")},
	}

	plain := baseMessage()
	plain.Subject = "Plain mode"
	plain.Body = compose.Body{HTML: "<p>ignored html</p>", Text: "Plain body line one\nPlain body line two\n", Plain: true}

	reply := compose.Reply(sampleOriginal(), compose.ReplyOptions{From: baseMessage().From})

	forward := compose.Forward(sampleOriginal(), compose.ForwardOptions{From: baseMessage().From})
	// A forward carries only part refs; resolve them so it can be built.
	for i := range forward.Attachments {
		forward.Attachments[i].Data = []byte("forwarded bytes\n")
		forward.Attachments[i].Ref = nil
	}

	return map[string]compose.Message{
		"new_message": baseMessage(),
		"reply":       reply,
		"forward":     forward,
		"plain":       plain,
		"attachment":  withAttachment,
	}
}

// TestBuildGoldens pins the raw bytes of representative messages: the header
// order, MIME nesting, boundaries and CRLF line endings. Regenerate with
// `go test ./internal/compose -update` and review the diff (TESTING §6.2).
func TestBuildGoldens(t *testing.T) {
	t.Parallel()

	for name, m := range goldenCases() {
		t.Run(name, func(t *testing.T) {
			t.Parallel()

			b, err := compose.Build(m, compose.Options{Now: fixedNow(), IDs: composetest.NewIDs()})
			if err != nil {
				t.Fatalf("Build: %v", err)
			}

			raw := string(b.Raw)

			if !strings.Contains(raw, "\r\n") {
				t.Fatalf("message has no CRLF line endings")
			}

			if strings.Contains(raw, "multipart/") {
				if !strings.Contains(raw, "--BOUND-1--") && !strings.Contains(raw, "--BOUND-2--") {
					t.Fatalf("message has no closing boundary:\n%s", raw)
				}
			}

			autogold.ExpectFile(t, autogold.Raw(raw),
				autogold.Dir(composetest.GoldensDir()), autogold.Name(name))
		})
	}
}
