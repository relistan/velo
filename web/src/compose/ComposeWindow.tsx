import type { JSX } from "preact";
import { useLayoutEffect, useRef, useState } from "preact/hooks";
import type { ApiClient, DraftAttachment } from "../app/api/types";
import type { Clock } from "../app/clock";
import { useDeps } from "../app/deps";
import { strings } from "../app/strings";
import { attachmentSize } from "../app/message/attachments";
import { Icon, type IconName } from "../design/IconSprite";
import { ComposeEditor, type EditorCommand } from "./Editor";
import { RecipientRow } from "./RecipientRow";
import { clampComposeSize, composeKeyboardDelta, resizeComposeSize, type ComposeSize } from "./resize";
import type { ComposeStore } from "./state";
import "./compose.css";

// The docked compose window (026, SPEC §15.5). One window at a time: it carries
// the To/Cc/Bcc recipient rows, subject, the lazy rich editor, the formatting
// bar, attachments, and the Send / discard / minimize / full-screen / close
// controls. Close and minimize full-save (§12.1); Send uses ⌘/Ctrl+Enter. A
// save/send refusal keeps the window and its content intact with the server's
// safe message shown inline (P1, P2).
export interface ComposeWindowProps {
  readonly store: ComposeStore;
  readonly api: ApiClient;
  readonly clock: Clock;
  /** onDiscard runs after the draft is discarded (026 wires it to the shell). */
  readonly onDiscard?: (key: string) => void;
  /** stackIndex docks this window to the left of earlier ones (038, §15.5). */
  readonly stackIndex?: number;
  /** inline renders the same editor in place instead of docked (038, §15.4). */
  readonly inline?: boolean;
  /** autoFocus scrolls to a reply or forward just asked for and takes focus. */
  readonly autoFocus?: boolean;
  /** onPopOut moves an inline draft into the docked collection. */
  readonly onPopOut?: () => void;
  /** onCloseInline closes an inline draft. */
  readonly onCloseInline?: () => void;
}

interface FormatCommand {
  readonly command: EditorCommand;
  readonly label: string;
  readonly icon?: IconName;
  readonly text?: string;
}

const formatLists: readonly FormatCommand[] = [
  { command: "bulletList", label: strings.compose.bulletList, icon: "bullets" },
  { command: "orderedList", label: strings.compose.orderedList, icon: "numbered" },
  { command: "quote", label: strings.compose.quote, icon: "quote" },
];

const formatIndents: readonly FormatCommand[] = [
  { command: "indent", label: strings.compose.indent, icon: "indent" },
  { command: "outdent", label: strings.compose.outdent, icon: "outdent" },
];

const formatMarks: readonly FormatCommand[] = [
  { command: "bold", label: strings.compose.bold, text: "B" },
  { command: "italic", label: strings.compose.italic, text: "I" },
  { command: "underline", label: strings.compose.underline, text: "U" },
];

const formatLinks: readonly FormatCommand[] = [
  { command: "unlink", label: strings.compose.unlink, icon: "linkOff" },
  { command: "clear", label: strings.compose.clearFormatting, icon: "clear" },
];

export function ComposeWindow({ store, api, clock, onDiscard, stackIndex = 0, inline = false, autoFocus = false, onPopOut, onCloseInline }: ComposeWindowProps): JSX.Element | null {
  const deps = useDeps();
  const [invalidField, setInvalidField] = useState<string | null>(null);
  const runRef = useRef<((command: EditorCommand, value?: string) => void) | null>(null);
  const fileRef = useRef<HTMLInputElement | null>(null);
  const resizeStart = useRef<{ pointerId: number; start: ComposeSize; x: number; y: number } | null>(null);

  const sectionRef = useRef<HTMLElement | null>(null);
  const [editorReady, setEditorReady] = useState(false);
  // Where focus waits until the draft is complete: a reply holds it on the
  // window, since typing into the body before the quote lands would be lost.
  const parkedRef = useRef<HTMLElement | null>(null);
  const quotePending = store.quotePending.value;

  useLayoutEffect(() => {
    const section = sectionRef.current;
    if (!autoFocus || section === null) {
      return;
    }

    const to = store.mode === "forward" ? section.querySelector<HTMLElement>("#recipient-to") : null;
    parkedRef.current = to ?? section;
    parkedRef.current.focus({ preventScroll: true });
    section.scrollIntoView({ block: "start" });
  }, []);

  // The loaded editor and the quote both change the height, so scroll again.
  // Focus having moved since means the user has gone elsewhere: leave it.
  useLayoutEffect(() => {
    const parked = parkedRef.current;
    if (!editorReady || quotePending || parked === null) {
      return;
    }

    parkedRef.current = null;
    if (parked.ownerDocument.activeElement !== parked) {
      return;
    }

    sectionRef.current?.scrollIntoView({ block: "start" });
    if (parked === sectionRef.current) {
      runRef.current?.("focusStart");
    }
  }, [editorReady, quotePending]);

  if (!store.open.value) {
    return null;
  }

  const onKeyDown = (ev: KeyboardEvent): void => {
    if ((ev.metaKey || ev.ctrlKey) && ev.key === "Enter") {
      ev.preventDefault();
      void store.send();
    }
  };

  const addFiles = (files: FileList | null): void => {
    if (files === null) {
      return;
    }

    for (const file of Array.from(files)) {
      void store.addAttachment(file);
    }
  };

  // onPaste turns a pasted image into an attachment instead of a remote link
  // (SPEC §15.5). Non-image pastes fall through to the browser's default.
  const onPaste = (ev: ClipboardEvent): void => {
    const items = ev.clipboardData?.items;
    if (items === undefined) {
      return;
    }

    const images: File[] = [];
    for (const item of Array.from(items)) {
      if (item.kind === "file" && item.type.startsWith("image/")) {
        const file = item.getAsFile();
        if (file !== null) {
          images.push(file);
        }
      }
    }

    if (images.length === 0) {
      return;
    }

    ev.preventDefault();
    for (const file of images) {
      void store.addAttachment(file);
    }
  };

  const discard = (): void => {
    void store.discard().then((ok) => {
      if (ok) {
        onDiscard?.(store.draftKey);
      }
    });
  };

  const viewportSize = (): { width: number; height: number } => ({
    width: deps.viewport.width(),
    height: deps.viewport.height(),
  });

  const onResizePointerDown = (ev: PointerEvent): void => {
    if (ev.button !== 0 || inline || store.fullscreen.value || store.minimized.value) {
      return;
    }

    ev.preventDefault();
    const el = ev.currentTarget as HTMLElement;
    resizeStart.current = {
      pointerId: ev.pointerId,
      start: { ...store.size.value },
      x: ev.clientX,
      y: ev.clientY,
    };
    el.setPointerCapture?.(ev.pointerId);
  };

  const onResizePointerMove = (ev: PointerEvent): void => {
    const gesture = resizeStart.current;
    if (gesture === null || gesture.pointerId !== ev.pointerId) {
      return;
    }

    ev.preventDefault();
    const next = resizeComposeSize(
      gesture.start,
      gesture.x - ev.clientX,
      gesture.y - ev.clientY,
      viewportSize(),
    );
    store.setSize(next);
  };

  const endResize = (ev: PointerEvent): void => {
    const gesture = resizeStart.current;
    if (gesture === null || gesture.pointerId !== ev.pointerId) {
      return;
    }

    resizeStart.current = null;
    (ev.currentTarget as HTMLElement).releasePointerCapture?.(ev.pointerId);
  };

  const onResizeKeyDown = (ev: KeyboardEvent): void => {
    const delta = composeKeyboardDelta(ev.key);
    if (delta === null || inline || store.fullscreen.value || store.minimized.value) {
      return;
    }

    ev.preventDefault();
    ev.stopPropagation();
    store.setSize(resizeComposeSize(store.size.value, delta.dx, delta.dy, viewportSize()));
  };

  const className = [
    inline ? "compose compose--inline" : "compose",
    store.fullscreen.value && !inline ? "compose--fullscreen" : "",
    store.minimized.value && !inline ? "compose--minimized" : "",
  ]
    .filter((c) => c !== "")
    .join(" ");

  return (
    <section
      ref={sectionRef}
      tabIndex={inline ? -1 : undefined}
      class={className}
      // The dock offset travels as a custom property so the full-screen and
      // small-screen rules can still control `right` without an inline style
      // outranking them (038 review B1).
      style={{
        "--compose-offset": `${stackIndex * 548}px`,
        "--compose-width": `${clampComposeSize(store.size.value, viewportSize()).width}px`,
        "--compose-height": `${clampComposeSize(store.size.value, viewportSize()).height}px`,
        zIndex: 50 + stackIndex,
      }}
      aria-label={store.title.value}
      onKeyDown={onKeyDown}
      onPaste={onPaste}
      onDragOver={(ev) => ev.preventDefault()}
      onDrop={(ev) => {
        ev.preventDefault();
        addFiles((ev as DragEvent).dataTransfer?.files ?? null);
      }}
    >
      {!inline && !store.fullscreen.value && !store.minimized.value ? (
        <div
          class="compose__resize"
          role="separator"
          aria-label={strings.compose.resize}
          aria-orientation="vertical"
          aria-valuemin={360}
          aria-valuemax={Math.max(360, viewportSize().width - 32)}
          aria-valuenow={store.size.value.width}
          tabIndex={0}
          onPointerDown={onResizePointerDown}
          onPointerMove={onResizePointerMove}
          onPointerUp={endResize}
          onPointerCancel={endResize}
          onKeyDown={onResizeKeyDown}
        />
      ) : null}
      <header class="compose__titlebar">
        <h2 class="compose__title">{store.title.value}</h2>
        <div class="compose__window-controls">
          {inline ? (
            <>
              <button type="button" class="compose__control" aria-label={strings.compose.popOut} onClick={onPopOut}>
                <Icon name="popout" size={18} />
              </button>
              <button type="button" class="compose__control" aria-label={strings.compose.close} onClick={onCloseInline}>
                <Icon name="close" size={18} />
              </button>
            </>
          ) : (
            <>
              <button type="button" class="compose__control" aria-label={strings.compose.minimize} onClick={() => void store.minimize()}>
                <Icon name="minimize" size={18} />
              </button>
              <button type="button" class="compose__control" aria-label={strings.compose.fullscreen} onClick={() => store.toggleFullscreen()}>
                <Icon name="expand" size={18} />
              </button>
              <button type="button" class="compose__control" aria-label={strings.compose.close} onClick={() => void store.close()}>
                <Icon name="close" size={18} />
              </button>
            </>
          )}
        </div>
      </header>

      {store.minimized.value && !inline ? null : (
        <div class="compose__body">
          <RecipientRow
            label={strings.compose.to}
            field="to"
            recipients={store.to.value}
            api={api}
            clock={clock}
            onAdd={store.addRecipient}
            onRemove={store.removeRecipient}
            onInvalid={() => setInvalidField("to")}
            trailing={
              !store.showCc.value || !store.showBcc.value ? (
                <div class="compose__reveals">
                  {!store.showCc.value ? (
                    <button type="button" class="compose__reveal" onClick={() => (store.showCc.value = true)}>
                      {strings.compose.showCc}
                    </button>
                  ) : null}
                  {!store.showBcc.value ? (
                    <button type="button" class="compose__reveal" onClick={() => (store.showBcc.value = true)}>
                      {strings.compose.showBcc}
                    </button>
                  ) : null}
                </div>
              ) : null
            }
          />
          {store.showCc.value ? (
            <RecipientRow
              label={strings.compose.cc}
              field="cc"
              recipients={store.cc.value}
              api={api}
              clock={clock}
              onAdd={store.addRecipient}
              onRemove={store.removeRecipient}
            />
          ) : null}
          {store.showBcc.value ? (
            <RecipientRow
              label={strings.compose.bcc}
              field="bcc"
              recipients={store.bcc.value}
              api={api}
              clock={clock}
              onAdd={store.addRecipient}
              onRemove={store.removeRecipient}
            />
          ) : null}

          <label class="compose__subject-label">
            <span class="compose__subject-caption">{strings.compose.subject}</span>
            <input
              class="compose__subject"
              type="text"
              aria-label={strings.compose.subject}
              value={store.subject.value}
              onInput={(ev) => (store.subject.value = (ev.currentTarget as HTMLInputElement).value)}
            />
          </label>

          {invalidField !== null ? (
            <p class="compose__invalid" role="alert">
              {strings.compose.to}
            </p>
          ) : null}

          <div class="compose__formatting" role="toolbar" aria-label={strings.compose.formatting}>
            <FormatButtons commands={formatLists} plain={store.plain.value} run={(command) => runRef.current?.(command)} />
            <span class="compose__format-sep" aria-hidden="true" />
            <FormatButtons commands={formatIndents} plain={store.plain.value} run={(command) => runRef.current?.(command)} />
            <span class="compose__format-sep" aria-hidden="true" />
            <FormatButtons commands={formatMarks} plain={store.plain.value} run={(command) => runRef.current?.(command)} />
            <span class="compose__format-sep" aria-hidden="true" />
            <select
              class="compose__format compose__format--select"
              aria-label={strings.compose.fontSize}
              title={strings.compose.fontSize}
              disabled={store.plain.value}
              defaultValue=""
              onChange={(ev) => {
                const value = (ev.currentTarget as HTMLSelectElement).value;
                if (value !== "") {
                  runRef.current?.("fontSize", value);
                }
              }}
            >
              <option value="">{strings.compose.fontSize}</option>
              <option value="12px">Small</option>
              <option value="14px">Normal</option>
              <option value="18px">Large</option>
              <option value="24px">Huge</option>
            </select>
            <input
              class="compose__format compose__format--color"
              type="color"
              aria-label={strings.compose.color}
              disabled={store.plain.value}
              onInput={(ev) => runRef.current?.("color", (ev.currentTarget as HTMLInputElement).value)}
            />
            <span class="compose__format-sep" aria-hidden="true" />
            <button
              type="button"
              class="compose__format"
              aria-label={strings.compose.link}
              title={strings.compose.link}
              disabled={store.plain.value}
              onClick={() => {
                const url = window.prompt(strings.compose.link);
                if (url !== null && url !== "") {
                  runRef.current?.("link", url);
                }
              }}
            >
              <Icon name="link" size={18} />
            </button>
            <FormatButtons commands={formatLinks} plain={store.plain.value} run={(command) => runRef.current?.(command)} />
          </div>

          <ComposeEditor
            initialHtml={store.html.value}
            seeded={store.seeded.value}
            plain={store.plain.value}
            onChange={(html) => store.setBody(html)}
            onReady={(run) => {
              runRef.current = run;
              setEditorReady(true);
            }}
          />

          <AttachmentStrip
            attachments={store.attachments.value}
            onRemove={(id) => store.removeAttachment(id)}
          />

          {store.omittedAttachments.value ? (
            <p class="compose__badge" role="status">
              {strings.compose.attachmentsPending}
            </p>
          ) : null}

          {store.attachmentNotice.value ? (
            <p class="compose__notice" role="status">
              {strings.compose.attachmentsNotice}
            </p>
          ) : null}

          {store.conflictNotice.value ? (
            <p class="compose__notice" role="status">
              {strings.compose.conflictNotice}
            </p>
          ) : null}

          {store.error.value !== null ? (
            <p class="compose__error" role="alert">
              {store.error.value}
            </p>
          ) : null}

          <p class="compose__status">
            {store.saving.value ? strings.compose.saving : null}
            {store.saving.value && store.plain.value ? " " : null}
            {store.plain.value ? strings.compose.plain : null}
          </p>

          <div class="compose__bottombar">
            <button
              type="button"
              class="compose__send"
              disabled={store.sending.value}
              onClick={() => void store.send()}
            >
              {store.sending.value ? strings.compose.sending : strings.compose.send}
            </button>
            <button
              type="button"
              class="compose__attach"
              aria-label={strings.compose.attach}
              onClick={() => fileRef.current?.click()}
            >
              <Icon name="attach" size={20} />
            </button>
            <input
              ref={fileRef}
              type="file"
              multiple
              hidden
              onChange={(ev) => {
                addFiles((ev.currentTarget as HTMLInputElement).files);
                (ev.currentTarget as HTMLInputElement).value = "";
              }}
            />
            <button
              type="button"
              class="compose__plain"
              aria-pressed={store.plain.value}
              onClick={() => store.togglePlain()}
            >
              {strings.compose.plain}
            </button>
            <button type="button" class="compose__discard" onClick={discard}>
              <Icon name="delete" size={18} />
              <span>{strings.compose.discard}</span>
            </button>
          </div>
        </div>
      )}
    </section>
  );
}

/** AttachmentStrip lists uploaded attachments with a remove control. */
function AttachmentStrip(props: {
  readonly attachments: readonly DraftAttachment[];
  readonly onRemove: (uploadId: string) => void;
}): JSX.Element | null {
  if (props.attachments.length === 0) {
    return null;
  }

  return (
    <ul class="compose__attachments" aria-label={strings.compose.attachmentsHeading}>
      {props.attachments.map((a) => (
        <li key={a.uploadId} class="compose__attachment">
          <span class="compose__attachment-icon" aria-hidden="true">
            <Icon name="pdf" size={16} />
          </span>
          <span class="compose__attachment-name">{a.name}</span>
          {a.size !== undefined && a.size > 0 ? (
            <span class="compose__attachment-size">{attachmentSize(a.size)}</span>
          ) : null}
          <button
            type="button"
            class="compose__attachment-remove"
            aria-label={`${strings.compose.removeAttachment}: ${a.name}`}
            onClick={() => props.onRemove(a.uploadId)}
          >
            ×
          </button>
        </li>
      ))}
    </ul>
  );
}

/** FormatButtons renders one group of toolbar buttons, each keeping its name. */
function FormatButtons(props: {
  readonly commands: readonly FormatCommand[];
  readonly plain: boolean;
  readonly run: (command: EditorCommand) => void;
}): JSX.Element {
  return (
    <>
      {props.commands.map((c) => (
        <button
          key={c.command}
          type="button"
          class={c.text !== undefined ? "compose__format compose__format--text" : "compose__format"}
          aria-label={c.label}
          title={c.label}
          disabled={props.plain}
          onClick={() => props.run(c.command)}
        >
          {c.icon !== undefined ? <Icon name={c.icon} size={18} /> : null}
          {c.text !== undefined ? <span aria-hidden="true">{c.text}</span> : null}
        </button>
      ))}
    </>
  );
}
