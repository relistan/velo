// The message body frame (016, SPEC §13.4). The frame is a sandboxed iframe
// loaded from /api/messages/{id}/html; without allow-scripts nothing in the
// message can run, so allow-same-origin is safe and lets the SPA size the frame
// to its content. This module holds the pure URL/attribute helpers so the
// component and its test share one source of truth.
import { strings } from "../strings";

/** The exact sandbox attribute the frame carries (SPEC §13.4). It must never
 * include allow-scripts; the absence of that token is the whole isolation. */
export const frameSandbox = "allow-same-origin allow-popups allow-popups-to-escape-sandbox";

/** The image-consent query value that shows remote images for one load. */
export type ImageConsent = "hidden" | "shown";

/** frameSrc builds the iframe URL for a message, showing images when asked.
 * The server treats a literal images=1 only, so this never sends anything else. */
export function frameSrc(id: number, consent: ImageConsent): string {
  const base = `/api/messages/${encodeURIComponent(String(id))}/html`;
  return consent === "shown" ? `${base}?images=1` : base;
}

/** hiddenImageCount reads the data-velo-hidden-images marker from a frame
 * document, returning 0 for a missing or malformed value. It reads the
 * server-authored marker, never sender content. */
export function hiddenImageCount(doc: Document | null): number {
  const body = doc?.body;
  if (!body) {
    return 0;
  }

  const raw = body.getAttribute("data-velo-hidden-images");
  if (raw === null) {
    return 0;
  }

  const n = Number(raw);
  return Number.isInteger(n) && n > 0 ? n : 0;
}

/** frameError reads the data-velo-error marker from a frame document, or null
 * when the document is a successful body. */
export function frameError(doc: Document | null): string | null {
  return doc?.body?.getAttribute("data-velo-error") ?? null;
}

/**
 * releaseDocumentHeight lets the frame document be as tall as its content
 * (velo-bm9). Mail routinely ships `html{height:100%}` (and `body` too, often
 * `!important`), which pins the document to the frame's own height: it then
 * measures as the frame, never as the message, so the frame cannot grow and
 * shows a thin slice of the header. The frame is sized to its content, so a
 * "fill the viewport" rule has no meaning here; inline `!important` values beat
 * any sender rule, and the sanitizer never keeps the sender's html or body tags.
 */
export function releaseDocumentHeight(doc: Document | null): void {
  if (doc === null) {
    return;
  }

  for (const el of [doc.documentElement, doc.body]) {
    if (el === null || el === undefined) {
      continue;
    }

    el.style.setProperty("height", "auto", "important");
    el.style.setProperty("min-height", "0px", "important");
  }
}

/** quoteFoldClass is the toggle button folded quote history sits behind. */
export const quoteFoldClass = "velo-quote-fold";

/** quoteFoldLabel pairs the toggle's labels, so a reveal flips its name. */
const quoteFoldLabel = (expanded: boolean): string =>
  expanded ? strings.message.hideQuoted : strings.message.showQuoted;

/**
 * foldQuotes hides each quoted-history root behind a "•••" toggle (038, SPEC
 * §13.2). The server wrapped every top-level quote in div.velo-quote; this runs
 * in the parent document, never by enabling scripts in the frame, so the frame
 * document itself stays inert. A quote-less body is left untouched and the
 * count of folded roots is returned.
 */
export function foldQuotes(doc: Document | null): number {
  if (doc === null || doc.body === null) {
    return 0;
  }

  const quotes = Array.from(doc.querySelectorAll("div.velo-quote"));
  let folded = 0;

  for (const quote of quotes) {
    const el = quote as HTMLElement;
    if (el.dataset.veloFolded === "true") {
      continue;
    }

    const toggle = doc.createElement("button");
    toggle.type = "button";
    toggle.className = quoteFoldClass;
    toggle.textContent = "•••";
    toggle.setAttribute("aria-expanded", "false");
    toggle.setAttribute("aria-label", quoteFoldLabel(false));
    // The frame document renders with style-src 'unsafe-inline', so the toggle
    // carries its own minimal inline styling; it cannot load app CSS.
    toggle.style.cssText =
      "border:0;background:transparent;color:inherit;cursor:pointer;" +
      "font:inherit;padding:0 4px;opacity:.7;";

    el.dataset["veloFolded"] = "true";
    el.hidden = true;
    el.parentNode?.insertBefore(toggle, el);

    let expanded = false;
    toggle.addEventListener("click", () => {
      expanded = !expanded;
      el.hidden = !expanded;
      toggle.setAttribute("aria-expanded", expanded ? "true" : "false");
      toggle.setAttribute("aria-label", quoteFoldLabel(expanded));
    });

    folded++;
  }

  return folded;
}
