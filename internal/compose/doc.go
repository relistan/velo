// Package compose turns compose state into one RFC 5322 message: it builds the
// MIME structure, headers, the text/plain rendering of the editor's HTML, and
// the reply/forward prefill (SPEC §12.1–§12.2, INTENT "Write mail").
//
// It is pure by design (SPEC §2): standard library plus go-message and the
// pinned k3a/html2text converter, with time and randomness injected through
// Options (Now and IDSource). It imports no store, config or API package and
// performs no I/O. Persistence, SMTP submission, uploads and the compose UI are
// the caller's job.
//
// # What it produces
//
//   - Without attachments: a multipart/alternative holding text/plain and
//     text/html. With attachments: multipart/mixed holding that alternative and
//     the attachments. Plain-text mode (Body.Plain) sends a single text/plain
//     part and no HTML.
//   - Headers From, To, Cc, Subject, Date, Message-ID and MIME-Version; Bcc only
//     on the filing copies (Options.IncludeBcc); In-Reply-To and References on
//     replies. There is no User-Agent. The Message-ID is
//     `<random@from-domain>` (SPEC §12.2), so it names the sender's host and
//     parses under every client.
//   - The text/plain part is generated from the editor HTML (see HTMLToText),
//     with links rendered as `text <url>` and quotes prefixed with `> `. In
//     plain-text mode the plain editor's HTML is instead decoded to exactly
//     what was typed.
//
// # Pre `pre`/`hr` in editor HTML
//
// The text/plain rules implement `pre` and `hr` because the compose editor can
// emit them; received mail never reaches this package (it is rendered by
// internal/render), so those rules are not dead code, just not fed by the
// inbound path.
//
// # Drafts (024)
//
// ParseDraft is the inverse of Build: a stored draft reads back into compose
// state (recipients, subject, body, plain mode, In-Reply-To/References and the
// stable Message-ID) with its attachments reported as part paths. The worker
// therefore keeps one message per draft that changes, and opening it never
// rebuilds from scratch. A stored HTML draft parses back with its HTML only: the
// text/plain half is derived, so it is regenerated on the next Build rather than
// echoed back as Body.Text (024 review B3).
//
// A Message-ID is only useful if it survives that round trip, because the
// worker's verified delete compares the id it reads back off the server with the
// one the next save reuses. UsableMessageID is that one rule, owned here so the
// writer and the API validator cannot disagree: one "local@domain" whose parts
// the header parser accepts (a dot-atom local part; a dot-atom or "[...]"
// no-fold-literal domain, which is what keeps address-literal Froms minting),
// whose rendered "Message-Id" line still fits RFC 5322's 998 octets, and which
// SetMessageID followed by MessageID returns unchanged. The structure matters
// because the parser stops its atom at the RFC 5322 specials "( ) , : ; [ ]":
// accepting one meant writing an id that read back empty and appending a copy per
// autosave (024 review B6). MaxMessageIDLen is the line-derived length bound and
// Build refuses a supplied id or a From domain (ErrBadMessageID,
// ErrUnmintableID) that would fold or break the header (024 review B5).
// MessageIDRunesSafe remains the character half of the same rule.
//
// # Handoffs
//
//   - 024 (drafts): Build for full saves; OmitAttachments for autosave, which is
//     composable with Body.Plain; keep Built.MessageID and reuse it across saves
//     (a supplied id must satisfy UsableMessageID); compare
//     Built.Size and Built.AttachmentBytes with draft_autosave_mb; read Built off
//     the ErrTooLarge return; ParseDraft to open a stored draft.
//   - 025 (SMTP): pass the server SIZE in Options.SMTPMaxBytes after EHLO;
//     IncludeBcc false to send and true for the Sent copy; resolve forwarded
//     PartRefs (fill Attachment.Data) before Build; map ErrTooLarge to its send
//     failure.
//   - 026 (compose UI): supplies the editor HTML, mirrors the pinned text strings
//     in web/src/compose/quote.ts, sets Body.Plain, and passes a fixed-zone
//     Original.Date.
//   - 031 (settings): signature and sender name feed Message.From.
package compose
