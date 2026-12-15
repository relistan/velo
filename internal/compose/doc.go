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
//     with links rendered as `text <url>` and quotes prefixed with `> `.
//
// # Pre `pre`/`hr` in editor HTML
//
// The text/plain rules implement `pre` and `hr` because the compose editor can
// emit them; received mail never reaches this package (it is rendered by
// internal/render), so those rules are not dead code, just not fed by the
// inbound path.
//
// # Handoffs
//
//   - 024 (drafts): Build for full saves; OmitAttachments for autosave, which is
//     composable with Body.Plain; keep Built.MessageID; compare Built.Size and
//     Built.AttachmentBytes with draft_autosave_mb; read Built off the ErrTooLarge
//     return.
//   - 025 (SMTP): pass the server SIZE in Options.SMTPMaxBytes after EHLO;
//     IncludeBcc false to send and true for the Sent copy; resolve forwarded
//     PartRefs (fill Attachment.Data) before Build; map ErrTooLarge to its send
//     failure.
//   - 026 (compose UI): supplies the editor HTML, mirrors the pinned text strings
//     in web/src/compose/quote.ts, sets Body.Plain, and passes a fixed-zone
//     Original.Date.
//   - 031 (settings): signature and sender name feed Message.From.
package compose
