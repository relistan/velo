// The message body frame (016, SPEC §13.4). The frame is a sandboxed iframe
// loaded from /api/messages/{id}/html; without allow-scripts nothing in the
// message can run, so allow-same-origin is safe and lets the SPA size the frame
// to its content. This module holds the pure URL/attribute helpers so the
// component and its test share one source of truth.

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
