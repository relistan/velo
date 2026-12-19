// Reply and forward quoting for the compose editor (026, SPEC §12.2). This
// mirrors internal/compose/quote.go so the SPA seeds the same HTML block shape
// the server would build: a reply is div.gmail_quote > div.gmail_attr +
// blockquote[type=cite], a forward is a div.gmail_forward with the header lines.
// The pinned golden test (quote.test.ts) is the source of truth for the shape
// (TESTING §6.2, plan-review note 4).

/** Original is the information needed to quote one message. */
export interface QuoteOriginal {
  readonly from: { readonly name: string; readonly addr: string };
  readonly to: readonly { readonly name: string; readonly addr: string }[];
  readonly cc: readonly { readonly name: string; readonly addr: string }[];
  readonly subject: string;
  /** date is the original's instant (an RFC3339 string or a Date). */
  readonly date: Date;
  /** html is the already-sanitized body fragment to quote. */
  readonly html: string;
}

/** AttributionDate renders "Tue, 3 Mar 2026 at 14:02" from the UTC instant. */
export function attributionDate(date: Date): string {
  return `${weekday(date)}, ${date.getUTCDate()} ${month(date)} ${date.getUTCFullYear()}` +
    ` at ${pad(date.getUTCHours())}:${pad(date.getUTCMinutes())}`;
}

/** attribution returns the Gmail citation line for o. */
export function attribution(o: QuoteOriginal): string {
  return `On ${attributionDate(o.date)}, ${displayAddress(o.from)} wrote:`;
}

/** displayAddress renders "Name <addr>" or, with no name, "<addr>". */
export function displayAddress(a: { readonly name: string; readonly addr: string }): string {
  if (a.name === "") {
    return `<${a.addr}>`;
  }

  return `${a.name} <${a.addr}>`;
}

/** replyQuote builds the quoted-reply HTML body (matches compose.ReplyQuote). */
export function replyQuote(o: QuoteOriginal): string {
  return `<div><br></div><div class="gmail_quote">` +
    `<div class="gmail_attr">${escapeHTML(attribution(o))}</div>` +
    `<blockquote class="gmail_quote" type="cite">${o.html}</blockquote></div>`;
}

/** forwardBlock builds the forwarded-message HTML body (matches compose.ForwardBlock). */
export function forwardBlock(o: QuoteOriginal): string {
  const lines = [
    "---------- Forwarded message ---------",
    `From: ${displayAddress(o.from)}`,
    `Date: ${attributionDate(o.date)}`,
    `Subject: ${o.subject}`,
  ];

  if (o.to.length > 0) {
    lines.push(`To: ${addressList(o.to)}`);
  }

  if (o.cc.length > 0) {
    lines.push(`Cc: ${addressList(o.cc)}`);
  }

  const header = lines.map(escapeHTML).join("<br>");

  return `<div class="gmail_forward">${header}<p></p>${o.html}</div>`;
}

/** addressList renders a comma-separated address list for a header line. */
function addressList(addrs: readonly { readonly name: string; readonly addr: string }[]): string {
  return addrs.map(displayAddress).join(", ");
}

/** escapeHTML escapes the five HTML-significant characters as Go's html package does. */
export function escapeHTML(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&#34;")
    .replace(/'/g, "&#39;");
}

const weekdays = ["Sun", "Mon", "Tue", "Wed", "Thu", "Fri", "Sat"];
const months = ["Jan", "Feb", "Mar", "Apr", "May", "Jun", "Jul", "Aug", "Sep", "Oct", "Nov", "Dec"];

function weekday(date: Date): string {
  return weekdays[date.getUTCDay()] ?? "";
}

function month(date: Date): string {
  return months[date.getUTCMonth()] ?? "";
}

function pad(n: number): string {
  return n.toString().padStart(2, "0");
}
