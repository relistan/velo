import type { JSX } from "preact";
import { useEffect, useRef } from "preact/hooks";
import { strings } from "../strings";
import { attachmentLabel, partURL, type PartMeta } from "./attachments";
import "./message.css";

// Lightbox is the presentational image-preview overlay (017, SPEC §13.5). It
// takes part metadata as a prop, shows the proxy-safe part URL (never a sender
// URL), and closes on Escape or a backdrop click. Focus moves to the close
// button on open and returns to the opener on close.
export interface LightboxProps {
  readonly messageId: number;
  readonly part: PartMeta;
  readonly onClose: () => void;
}

/** Lightbox is the image overlay. */
export function Lightbox(props: LightboxProps): JSX.Element {
  const { messageId, part, onClose } = props;
  const closeRef = useRef<HTMLButtonElement | null>(null);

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

  return (
    <div class="lightbox" role="dialog" aria-modal="true" aria-label={strings.message.lightboxLabel}>
      <button
        type="button"
        class="lightbox__backdrop"
        aria-label={strings.message.closeLightbox}
        onClick={onClose}
      />
      <figure class="lightbox__figure">
        <img class="lightbox__image" src={partURL(messageId, part.part)} alt={attachmentLabel(part)} />
        <figcaption class="lightbox__caption">{attachmentLabel(part)}</figcaption>
      </figure>
      <button ref={closeRef} type="button" class="lightbox__close" onClick={onClose}>
        {strings.message.closeLightbox}
      </button>
    </div>
  );
}
