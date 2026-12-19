import type { JSX } from "preact";
import { useState } from "preact/hooks";
import { strings } from "../strings";
import {
  attachmentLabel,
  attachmentSize,
  isImagePart,
  isPDFPart,
  openLightbox,
  partURL,
  rawURL,
  type LightboxState,
  type PartMeta,
} from "./attachments";
import { Lightbox } from "./Lightbox";
import { Icon } from "../../design/IconSprite";
import { PdfPreview } from "./PdfPreview";
import "./message.css";

// AttachmentList is the download/preview affordance for one message's parts (017,
// SPEC §13.5). 018 supplies the part list as props. Every URL comes from the
// pure helpers, so no sender value can become a direct link; an image opens in
// the Lightbox, everything else downloads.
export interface AttachmentListProps {
  readonly messageId: number;
  readonly parts: readonly PartMeta[];
}

/** AttachmentList renders the part list plus the raw message download. */
export function AttachmentList(props: AttachmentListProps): JSX.Element {
  const { messageId, parts } = props;
  const [lightbox, setLightbox] = useState<LightboxState>({ open: false, part: null });
  const [pdf, setPDF] = useState<PartMeta | null>(null);

  return (
    <section class="attachments" aria-label={strings.message.attachmentsHeading}>
      <h2 class="attachments__heading">{strings.message.attachmentsHeading}</h2>
      <ul class="attachments__list">
        {parts.map((part) => (
          <li key={part.part} class="attachments__item">
            <span class="attachments__chip">
              <span class="attachments__icon" aria-hidden="true">
                <Icon name="pdf" size={18} />
              </span>
              <span class="attachments__name">{attachmentLabel(part)}</span>
              {part.size > 0 ? <span class="attachments__size">{attachmentSize(part.size)}</span> : null}
            </span>
            <span class="attachments__actions">
            {isImagePart(part) ? (
              <button
                type="button"
                class="attachments__action"
                onClick={() => setLightbox(openLightbox(part))}
              >
                {strings.message.openImage}
              </button>
            ) : (
              <>
                {isPDFPart(part) ? (
                  <button
                    type="button"
                    class="attachments__action"
                    onClick={() => setPDF(part)}
                  >
                    {strings.message.previewPDF}
                  </button>
                ) : null}
                <a class="attachments__action" href={partURL(messageId, part.part)} download>
                  {strings.message.downloadAttachment}
                </a>
              </>
            )}
            </span>
          </li>
        ))}
      </ul>
      <p class="attachments__raw">
        <a href={rawURL(messageId, false)} target="_blank" rel="noopener noreferrer">
          {strings.message.showOriginal}
        </a>
        {" · "}
        <a href={rawURL(messageId, true)} download>
          {strings.message.downloadMessage}
        </a>
      </p>
      {lightbox.open && lightbox.part !== null ? (
        <Lightbox
          messageId={messageId}
          part={lightbox.part}
          onClose={() => setLightbox({ open: false, part: null })}
        />
      ) : null}
      {pdf !== null ? <PdfPreview messageId={messageId} part={pdf} onClose={() => setPDF(null)} /> : null}
    </section>
  );
}
