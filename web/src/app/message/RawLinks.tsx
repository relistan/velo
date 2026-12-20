import type { JSX } from "preact";
import { strings } from "../strings";
import { rawURL } from "./attachments";
import "./message.css";

// RawLinks is the debugging affordance for one message's original RFC 822
// source (SPEC §13.5): Show original opens it as text, Download message saves
// the .eml. It renders for every expanded message, attachments or not. The URLs
// come from the pure rawURL helper, so no sender value becomes a link.
export interface RawLinksProps {
  readonly messageId: number;
}

/** RawLinks renders the Show original and Download message links. */
export function RawLinks(props: RawLinksProps): JSX.Element {
  const { messageId } = props;

  return (
    <p class="attachments__raw">
      <a href={rawURL(messageId, false)} target="_blank" rel="noopener noreferrer">
        {strings.message.showOriginal}
      </a>
      {" · "}
      <a href={rawURL(messageId, true)} download>
        {strings.message.downloadMessage}
      </a>
    </p>
  );
}
