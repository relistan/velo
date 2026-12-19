import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { strings } from "../strings";
import { attachmentLabel, partDownloadURL, previewURL, type PartMeta } from "./attachments";
import "./message.css";

// PdfPreview shows a PDF in the browser's own viewer (038, SPEC §13.5). The
// overlay is a plain <iframe> with no sandbox attribute: Chromium refuses its
// PDF viewer inside a sandbox-attribute frame. The part is fetched through
// ?preview=1, whose response is application/pdf inline under `CSP: default-src
// 'none'; sandbox` and nosniff, so the response itself is the sandbox. If the
// viewer fails to load, the download fallback stays visible.
export interface PdfPreviewProps {
  readonly messageId: number;
  readonly part: PartMeta;
  readonly onClose: () => void;
}

/** PdfPreview is the PDF overlay with an in-frame viewer and a download escape. */
export function PdfPreview(props: PdfPreviewProps): JSX.Element {
  const { messageId, part, onClose } = props;
  const closeRef = useRef<HTMLButtonElement | null>(null);
  const [failed, setFailed] = useState(false);

  useEffect(() => {
    const opener = document.activeElement as HTMLElement | null;
    closeRef.current?.focus();

    const onKey = (e: KeyboardEvent): void => {
      if (e.key === "Escape") {
        onClose();
      }
    };

    document.addEventListener("keydown", onKey);

    return () => {
      document.removeEventListener("keydown", onKey);
      opener?.focus?.();
    };
  }, [onClose]);

  const label = attachmentLabel(part);

  return (
    <div class="pdf-preview" role="dialog" aria-modal="true" aria-label={strings.message.pdfPreviewLabel}>
      <button
        type="button"
        class="pdf-preview__backdrop"
        aria-label={strings.message.closeLightbox}
        onClick={onClose}
      />
      <div class="pdf-preview__panel">
        <div class="pdf-preview__bar">
          <span class="pdf-preview__name">{label}</span>
          <a class="pdf-preview__download" href={partDownloadURL(messageId, part.part)} download>
            {strings.message.downloadAttachment}
          </a>
          <button ref={closeRef} type="button" class="pdf-preview__close" onClick={onClose}>
            {strings.message.closeLightbox}
          </button>
        </div>
        {failed ? (
          <p class="pdf-preview__fallback" role="alert">
            {strings.message.pdfPreviewFallback}{" "}
            <a href={partDownloadURL(messageId, part.part)} download>
              {strings.message.downloadAttachment}
            </a>
          </p>
        ) : null}
        <iframe
          class="pdf-preview__frame"
          title={label}
          src={previewURL(messageId, part.part)}
          onError={() => setFailed(true)}
        />
      </div>
    </div>
  );
}
