package compose_test

import (
	"errors"
	"time"

	"velo/internal/compose"
)

// asErr wraps errors.As so tests can assert on a typed error.
func asErr(err error, target any) bool {
	return errors.As(err, target)
}

// sampleOriginal is a fixed received message the quote and reply tests build
// from. The date is a fixed zone so the attribution is deterministic.
func sampleOriginal() compose.Original {
	return compose.Original{
		Subject:    "Draft review",
		From:       compose.Address{Name: "Ann Lee", Addr: "ann@example.com"},
		To:         []compose.Address{{Name: "Me", Addr: "me@example.com"}},
		Cc:         []compose.Address{{Name: "Cy", Addr: "cy@example.com"}},
		Date:       time.Date(2026, 3, 3, 9, 12, 0, 0, time.FixedZone("PST", -8*3600)),
		MessageID:  "orig@example.com",
		References: []string{"parent@example.com"},
		HTML:       "<p>Could you take a look at the attached draft?</p>",
		Text:       "Could you take a look at the attached draft?\n",
		Parts: []compose.OriginalPart{
			{MessageRowID: 7, Part: "2", Filename: "logo.png", ContentType: "image/png", Inline: true},
			{MessageRowID: 7, Part: "3", Filename: "draft.pdf", ContentType: "application/pdf"},
		},
	}
}
