// Plain-text compose helpers (037 B3'). The plain editor loads and writes the
// same escaped paragraph carriage, so a reopened draft displays verbatim and
// its next full save derives the same text/plain through HTMLToText.

/** escapeHTML escapes the five HTML-significant characters. */
export function escapeHTML(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&#34;")
    .replace(/'/g, "&#39;");
}

/** plainCarriage wraps plain text in the shape the plain editor writes. */
export function plainCarriage(text: string): string {
  const lf = text.replace(/\r\n/g, "\n").replace(/\r/g, "\n");

  return lf === "" ? "" : `<p>${escapeHTML(lf).replace(/\n/g, "<br>")}</p>`;
}

/** plainText unwraps the editor's simple HTML carriage for the textarea. */
export function plainText(value: string): string {
  const paragraph = /^<p>([\s\S]*)<\/p>$/.exec(value);
  const inner = paragraph !== null ? paragraph[1] ?? "" : value;

  return inner
    .replace(/<br\s*\/?>/gi, "\n")
    .replace(/<[^>]*>/g, "")
    .replace(/&lt;/g, "<")
    .replace(/&gt;/g, ">")
    .replace(/&#34;/g, '"')
    .replace(/&#39;/g, "'")
    .replace(/&amp;/g, "&");
}

/** carriageParseOptions keeps plain-editor spacing, which the HTML parser would otherwise collapse. */
export function carriageParseOptions(html: string): { preserveWhitespace?: "full" } {
  return html === plainCarriage(plainText(html)) ? { preserveWhitespace: "full" } : {};
}
