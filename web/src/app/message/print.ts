// Printing one message (velo-92s, SPEC §15.4). The page prints the very frame the
// reader already shows, so printing adds no request of any kind: the body, and
// any image the reader chose to load, are not fetched a second time. This module
// holds the pure pieces: the header block's rows, and laying the live frame out
// for the paper. The CSS in conversation/print.css hides everything else.
import type { DetailMessage, Participant } from "../api/types";
import { formatFullDate } from "../format";
import { strings } from "../strings";
import { quoteFoldClass } from "./frame";

/**
 * printFrameWidth is the width the body frame prints at. Letter and A4 both
 * leave at least this much between the 18 mm page margins print.css sets, so the
 * frame never overflows the paper, and a fixed width means the content height
 * measured here is the height the printer lays out.
 */
export const printFrameWidth = "6.5in";

/** printFrameWidthPx is printFrameWidth in CSS pixels (96 per inch). Content is
 * measured against this, never against the root element's own width, which a
 * sender rule such as `html{width:1px !important}` can set. */
export const printFrameWidthPx = 624;

/** The smallest shrink-to-fit zoom: wider content than this is cut rather than
 * printed too small to read. */
const minPrintZoom = 0.4;

/** The id of the style element prepareFrameForPrint adds to the frame document. */
export const printStyleId = "velo-print-style";

/** The id of the header block prepareFrameForPrint puts at the top of the frame
 * document. */
export const printHeaderId = "velo-print-header";

/** The inert rules added to the frame document while it prints: long lines wrap,
 * images never run off the page, and the "•••" quote toggle (a screen control)
 * is not printed. Folded quotes stay folded, so the paper shows what the screen
 * shows. Added by the parent through the DOM; the frame stays script-less and
 * its CSP allows inline style (SPEC §13.4). */
const printFrameCSS =
  `body{overflow-wrap:anywhere}img{max-width:100% !important;height:auto !important}.${quoteFoldClass}{display:none}`;

/** PrintHeaderRow is one labelled line of the printed header block. */
export interface PrintHeaderRow {
  readonly label: string;
  readonly value: string;
}

/**
 * formatParticipant shows a person as the reader shows the sender: the name and
 * the address in angle brackets, or just the address when there is no (or a
 * redundant) name.
 */
export function formatParticipant(p: Participant): string {
  if (p.addr === "") {
    return p.name;
  }

  return p.name !== "" && p.name !== p.addr ? `${p.name} <${p.addr}>` : p.addr;
}

/**
 * printHeaderRows builds the printed header block: From, To, Cc, Date, Subject.
 * It reads exactly those fields and nothing else, so no header the viewer does
 * not hold can reach paper; in particular there is no Bcc (a received message's
 * Bcc is never shown, SPEC §12.2: it exists only on Drafts and Sent copies), and
 * the reader's own Reply-To and folder chips are not part of the printout. To and
 * Cc rows are left out when empty.
 */
export function printHeaderRows(
  message: DetailMessage,
  inputs: { readonly locale: string; readonly timeZone: string },
): PrintHeaderRow[] {
  const rows: PrintHeaderRow[] = [{ label: strings.conversation.from, value: formatParticipant(message.from) }];

  if (message.to.length > 0) {
    rows.push({ label: strings.conversation.to, value: message.to.map(formatParticipant).join(", ") });
  }

  if (message.cc.length > 0) {
    rows.push({ label: strings.conversation.cc, value: message.cc.map(formatParticipant).join(", ") });
  }

  rows.push({ label: strings.conversation.date, value: formatFullDate(message.date, inputs) });
  rows.push({ label: strings.conversation.subject, value: message.subject || strings.conversation.noSubject });

  return rows;
}

/**
 * visibleCSS are the declarations every inserted header element carries, so a
 * sender rule such as `span{display:none !important}`, `div{opacity:0}` or
 * `*{position:absolute}` cannot hide, move or clip a header line. The element's
 * own `display` is added after these.
 */
const visibleCSS = {
  visibility: "visible",
  opacity: "1",
  position: "static",
  float: "none",
  clip: "auto",
  "clip-path": "none",
  overflow: "visible",
  "max-height": "none",
  transform: "none",
  filter: "none",
} as const;

/** headerCSS lists a header element's declarations, each `!important` inline, so
 * no rule in the sender's own stylesheet can restyle or hide the block. */
function headerCSS(declarations: Record<string, string>): string {
  return Object.entries(declarations)
    .map(([property, value]) => `${property}:${value} !important`)
    .join(";");
}

/**
 * insertPrintHeader puts the header block at the top of the frame document and
 * returns it. It lives in the frame, not beside it, because a browser moves a
 * frame that is taller than the rest of the page onto a page of its own: a header
 * above the frame would sit alone on page one with the message starting on page
 * two. Inside the frame the header and the message are one flow. Every value is
 * set as text, never as markup, and the styling is inline.
 */
export function insertPrintHeader(doc: Document, rows: readonly PrintHeaderRow[]): HTMLElement {
  const block = doc.createElement("div");
  block.id = printHeaderId;
  block.setAttribute(
    "style",
    headerCSS({
      ...visibleCSS,
      display: "block",
      height: "auto",
      margin: "0 0 12pt",
      padding: "0 0 8pt",
      "border-bottom": "1px solid #000",
      color: "#000",
      background: "#fff",
      font: "11pt/1.4 system-ui, sans-serif",
      "break-inside": "avoid",
    }),
  );

  for (const row of rows) {
    const line = doc.createElement("div");
    line.setAttribute("style", headerCSS({ ...visibleCSS, display: "flex", height: "auto", gap: "8pt", margin: "0", padding: "0" }));

    const label = doc.createElement("span");
    label.textContent = row.label;
    label.setAttribute("style", headerCSS({ ...visibleCSS, display: "block", height: "auto", flex: "none", width: "4.5em", "font-weight": "700" }));

    const value = doc.createElement("span");
    value.textContent = row.value;
    value.setAttribute("style", headerCSS({ ...visibleCSS, display: "block", height: "auto", flex: "1 1 auto", "min-width": "0", "overflow-wrap": "anywhere" }));

    line.append(label, value);
    block.append(line);
  }

  doc.body.prepend(block);

  return block;
}

/**
 * prepareFrameForPrint lays the live body frame out for paper and returns the
 * function that puts it back. The header block goes in at the top of the frame
 * document, the frame is made print-width, content that is still wider than the
 * frame (a wide table) is zoomed down to fit, and the frame is given its full
 * content height, so nothing scrolls or is cut. Everything is set inline or in
 * one added style element and undone by the returned function.
 */
export function prepareFrameForPrint(frame: HTMLIFrameElement | null, rows: readonly PrintHeaderRow[]): () => void {
  const doc = frame?.contentDocument ?? null;
  const root = doc?.documentElement ?? null;
  if (frame === null || doc === null || root === null || doc.body === null) {
    return () => undefined;
  }

  const before = { width: frame.style.width, maxWidth: frame.style.maxWidth, height: frame.style.height };
  const style = doc.createElement("style");
  style.id = printStyleId;
  style.textContent = printFrameCSS;
  doc.head.appendChild(style);
  const header = insertPrintHeader(doc, rows);

  frame.style.width = printFrameWidth;
  // Not capped by the container: on a narrow screen that would measure the body at
  // the phone's width and print it, taller, at the paper's.
  frame.style.maxWidth = "none";

  // Measure with the root as wide as the frame: a sender's `html{width:...}`
  // would otherwise decide what "too wide" means. Put back below.
  const rootWidth = {
    value: root.style.getPropertyValue("width"),
    priority: root.style.getPropertyPriority("width"),
  };
  root.style.setProperty("width", "auto", "important");

  const available = printFrameWidthPx;
  const needed = root.scrollWidth;
  if (needed > available) {
    doc.body.style.setProperty("zoom", String(Math.max(minPrintZoom, available / needed)));
  }

  const height = Math.ceil(root.getBoundingClientRect().height);
  if (height > 0) {
    frame.style.height = `${height}px`;
  }

  const restoreRootWidth = (): void => {
    if (rootWidth.value === "") {
      root.style.removeProperty("width");
    } else {
      root.style.setProperty("width", rootWidth.value, rootWidth.priority);
    }
  };
  // Measured: the root can go back to the sender's own width for the printer.
  restoreRootWidth();

  return () => {
    style.remove();
    header.remove();
    restoreRootWidth();
    doc.body.style.removeProperty("zoom");
    frame.style.width = before.width;
    frame.style.maxWidth = before.maxWidth;
    frame.style.height = before.height;
  };
}
