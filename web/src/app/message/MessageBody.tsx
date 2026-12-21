import type { JSX } from "preact";
import { useCallback, useEffect, useRef, useState } from "preact/hooks";
import type { ApiClient, ApiError } from "../api/types";
import type { Clock } from "../clock";
import { DelayedSpinner } from "../loading/DelayedSpinner";
import { strings } from "../strings";
import {
  foldQuotes,
  frameError,
  frameSandbox,
  frameSrc,
  hiddenImageCount,
  type ImageConsent,
  releaseDocumentHeight,
} from "./frame";
import "./message.css";

// MessageBody renders one message inside the strict, script-less iframe
// (016, SPEC §13.4). It owns the hidden-images banner: the server decides the
// policy per request, the frame document carries the hidden count marker, and
// this component reads it (never sender content) to show the banner. "Display
// images" reloads with ?images=1; "always from this sender" POSTs the allowlist
// entry then reloads so the next frame load shows images (plan §2.2).
//
// Sandbox proof is attribute-level here (no allow-scripts); the browser proof is
// the e2e suite (037). Frame sizing is 018's; this component leaves the frame a
// generous default height.
export interface MessageBodyProps {
  readonly api: ApiClient;
  /** clock times the loading spinner's delay (velo-3xm, TESTING §4.5). */
  readonly clock: Clock;
  /** The session's images setting: "always" shows images on the first load. */
  readonly imagesSetting: "ask" | "always";
  readonly messageId: number;
  /** The message sender, shown in the "always from" action. */
  readonly sender: string;
  /** onSignedOut is called when the frame's API answers 401 signed_out. */
  readonly onSignedOut?: () => void;
  /**
   * frameRef, when given, receives the live frame element, so the printing path
   * can size and print this very frame (velo-92s). Printing never opens a second
   * frame: that would refetch the body and, with images shown, every image.
   */
  readonly frameRef?: { current: HTMLIFrameElement | null };
  /**
   * onPrintable reports whether the frame holds a finished, successful body
   * (loaded, not a server error document). Print waits for it (velo-92s).
   */
  readonly onPrintable?: (printable: boolean) => void;
}

/**
 * fitFrame sizes the iframe to its document so the message reads as part of the
 * page instead of a scroll box inside it. The frame is same-origin, so the
 * parent can measure the document and watch it grow as images load or a quote
 * is unfolded; the observer dies with the frame's window on the next load.
 */
function fitFrame(frame: HTMLIFrameElement | null, doc: Document): void {
  if (frame === null) {
    return;
  }

  // Without this, a sender's html{height:100%} measures as the frame itself.
  releaseDocumentHeight(doc);

  const fit = (): void => {
    const height = Math.ceil(doc.documentElement.getBoundingClientRect().height);
    if (height > 0) {
      frame.style.height = `${height}px`;
    }
  };

  fit();

  const Observer = (frame.contentWindow as (Window & { ResizeObserver?: typeof ResizeObserver }) | null)
    ?.ResizeObserver;
  if (Observer !== undefined) {
    new Observer(fit).observe(doc.documentElement);
  }
}

/** MessageBody is the sandboxed body frame plus its consent banner. */
export function MessageBody(props: MessageBodyProps): JSX.Element {
  const { api, clock, imagesSetting, messageId, sender, onSignedOut, frameRef: externalFrameRef, onPrintable } = props;

  const frameRef = useRef<HTMLIFrameElement | null>(null);
  // The first load honours the "always" setting so it needs no extra click.
  const [consent, setConsent] = useState<ImageConsent>(imagesSetting === "always" ? "shown" : "hidden");
  const [hidden, setHidden] = useState(0);
  const [error, setError] = useState<string | null>(null);
  const [saving, setSaving] = useState(false);
  // frameFailed is the server's own error document in the frame (not-found,
  // too-large, ...): the only failure the SPA can see, and the only one a retry
  // helps. retries bumps to remount the frame, which refetches the body.
  const [frameFailed, setFrameFailed] = useState(false);
  const [retries, setRetries] = useState(0);
  // loadedKey is the frame load the SPA has seen finish. The body is loading
  // whenever the frame being shown (its URL plus retry count) is not that one,
  // so a consent change or a retry starts a fresh loading state with no effect.
  const [loadedKey, setLoadedKey] = useState<string | null>(null);

  const src = frameSrc(messageId, consent);
  const frameKey = `${src}#${retries}`;
  const loading = loadedKey !== frameKey;

  // Tell the owner when the body can be printed: the frame finished loading and
  // is the real message, not the server's error document.
  const printable = !loading && !frameFailed;
  useEffect(() => {
    onPrintable?.(printable);
  }, [onPrintable, printable]);

  // readFrame inspects the loaded document for the server markers. Same-origin
  // (allow-same-origin) so the SPA can size the frame and read the banner count;
  // the document still cannot run script.
  const readFrame = useCallback(() => {
    const doc = frameRef.current?.contentDocument ?? null;

    // The frame finished loading either way; an unreadable document must not
    // leave the spinner up forever.
    setLoadedKey(frameKey);

    if (doc === null) {
      return;
    }

    const code = frameError(doc);
    setError(code === null ? null : strings.message.showImagesError);
    setFrameFailed(code !== null);

    // Fold quoted history behind a "•••" toggle (038). This mutates the
    // same-origin frame document from the parent; nothing in it can run.
    if (code === null) {
      foldQuotes(doc);
    }

    setHidden(consent === "hidden" ? hiddenImageCount(doc) : 0);
    fitFrame(frameRef.current, doc);
  }, [consent, frameKey]);

  const onLoad = (): void => {
    readFrame();
  };

  const displayImages = (): void => {
    setConsent("shown");
  };

  const retry = (): void => {
    setError(null);
    setFrameFailed(false);
    setHidden(0);
    setRetries((count) => count + 1);
  };

  const alwaysFromSender = async (): Promise<void> => {
    setSaving(true);
    try {
      await api.addSenderImages(sender);
      setConsent("shown");
    } catch (err) {
      const apiErr = err as Partial<ApiError>;
      if (apiErr.status === 401 && apiErr.code === "signed_out") {
        onSignedOut?.();
        return;
      }

      setError(apiErr.message ?? strings.message.showImagesError);
    } finally {
      setSaving(false);
    }
  };

  return (
    <div class="message-body" aria-busy={loading}>
      {error !== null ? (
        <p class="message-body__error" role="alert">
          {error}
        </p>
      ) : null}

      {frameFailed ? (
        <button type="button" class="message-body__retry" onClick={retry}>
          {strings.message.retry}
        </button>
      ) : null}

      {hidden > 0 ? (
        <div class="message-body__banner" role="status">
          <span>{strings.message.imagesHidden}</span>{" "}
          <button type="button" class="message-body__show" onClick={displayImages}>
            {strings.message.displayImages}
          </button>
          {" · "}
          <button
            type="button"
            class="message-body__always"
            onClick={() => void alwaysFromSender()}
            disabled={saving}
          >
            {strings.message.alwaysFrom} {sender}
          </button>
        </div>
      ) : null}

      <div class="message-body__stage">
        <iframe
          key={retries}
          ref={(el) => {
            frameRef.current = el;
            if (externalFrameRef !== undefined) {
              externalFrameRef.current = el;
            }
          }}
          class="message-body__frame"
          title={strings.message.iframeTitle}
          sandbox={frameSandbox}
          scrolling="no"
          referrerPolicy="no-referrer"
          src={src}
          onLoad={onLoad}
        />
        <DelayedSpinner clock={clock} active={loading} label={strings.message.loading} class="message-body__loading" />
      </div>
    </div>
  );
}
