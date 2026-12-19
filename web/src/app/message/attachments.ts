// Pure URL/label helpers for a message's attachments and raw download (017,
// SPEC §13.5, §14.2). They are the single source of truth for the part and raw
// URLs the lightbox and download affordance use, and they never trust a sender
// URL: every part URL is built from the message id and the cached part id.

/** One attachment/inline part's metadata (018 supplies the list). */
export interface PartMeta {
  readonly part: string;
  readonly filename: string;
  readonly contentType: string;
  readonly size: number;
  readonly inline: boolean;
}

/** partURL builds /api/messages/{id}/parts/{part}. */
export function partURL(messageId: number, part: string): string {
  return `/api/messages/${encodeURIComponent(String(messageId))}/parts/${encodeURIComponent(part)}`;
}

/** partDownloadURL builds the parts URL with the explicit attachment flag, so
 * even an image part is served with Content-Disposition: attachment. */
export function partDownloadURL(messageId: number, part: string): string {
  return `${partURL(messageId, part)}?download=1`;
}

/** rawURL builds /api/messages/{id}/raw, with ?download=1 for the .eml. */
export function rawURL(messageId: number, download: boolean): string {
  const base = `/api/messages/${encodeURIComponent(String(messageId))}/raw`;
  return download ? `${base}?download=1` : base;
}

/** isImagePart reports whether the part's declared type is an image, which is
 * the only type that may be shown inline in the lightbox (SPEC §13.5). */
export function isImagePart(part: PartMeta): boolean {
  return part.contentType.toLowerCase().startsWith("image/");
}

/** attachmentLabel is the visible name for a part, falling back to a safe fixed
 * name plus the part id when the sender supplied none. */
export function attachmentLabel(part: PartMeta): string {
  const name = part.filename.trim();
  return name === "" ? `part-${part.part.replace(/\./g, "-")}` : name;
}

/** attachmentSize formats a part's byte size for its chip, rounded to KB or MB. */
export function attachmentSize(bytes: number): string {
  if (!Number.isFinite(bytes) || bytes < 1024) {
    return `${Math.max(0, Math.round(bytes))} B`;
  }

  const kb = bytes / 1024;
  return kb < 1024 ? `${Math.round(kb)} KB` : `${(kb / 1024).toFixed(1)} MB`;
}

/** LightboxState is the open/closed state for the image preview overlay. */
export interface LightboxState {
  readonly open: boolean;
  readonly part: PartMeta | null;
}

/** closedLightbox is the initial state. */
export const closedLightbox: LightboxState = { open: false, part: null };

/** openLightbox opens the overlay for one image part. */
export function openLightbox(part: PartMeta): LightboxState {
  return { open: true, part };
}

/** closeLightbox closes the overlay. */
export function closeLightbox(): LightboxState {
  return closedLightbox;
}

/** isPDFPart reports whether the part's declared type is a PDF, the only type
 * offered the browser's inline viewer (038, SPEC §13.5). */
export function isPDFPart(part: PartMeta): boolean {
  return part.contentType.toLowerCase().startsWith("application/pdf");
}

/** previewURL builds the PDF preview URL, the same part under ?preview=1 so the
 * server answers inline with its sandbox CSP (038). */
export function previewURL(messageId: number, part: string): string {
  return `${partURL(messageId, part)}?preview=1`;
}
