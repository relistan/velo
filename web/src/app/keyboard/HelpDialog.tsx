import type { JSX } from "preact";
import { useEffect, useRef } from "preact/hooks";
import { helpRows } from "./keymap";
import { strings } from "../strings";

// The shortcut help dialog (032, SPEC §15.6/§15.8, plan §1). It renders from the
// one key map, so the table a person reads is the table the dispatcher matches:
// docs cannot drift from bindings (plan §3.1). It is a modal `dialog` role; Esc
// closes it and restores focus, which the shim below handles.
export interface HelpDialogProps {
  readonly onClose: () => void;
}

export function HelpDialog({ onClose }: HelpDialogProps): JSX.Element {
  const closeRef = useRef<HTMLButtonElement | null>(null);

  // On open, focus the dialog's close control; on close, restore focus to
  // whatever was focused before, so a keyboard user is never dropped to <body>
  // (SPEC §15.8, plan §4).
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    closeRef.current?.focus();
    return () => previous?.focus?.();
  }, []);

  return (
    <div class="dialog-backdrop">
      <div class="dialog" role="dialog" aria-modal="true" aria-label={strings.keyboard.helpTitle}>
        <header class="dialog__header">
          <h2 class="dialog__title">{strings.keyboard.helpTitle}</h2>
          <button
            ref={closeRef}
            type="button"
            class="dialog__close"
            aria-label={strings.keyboard.helpClose}
            onClick={onClose}
          >
            <span aria-hidden="true">×</span>
          </button>
        </header>
        <dl class="shortcut-list">
          {helpRows().map((row) => (
            <div class="shortcut-row" key={`${row.aria}-${row.display}`}>
              <dt class="shortcut-row__keys">
                <kbd>{row.display}</kbd>
              </dt>
              <dd class="shortcut-row__label">{row.label}</dd>
            </div>
          ))}
        </dl>
      </div>
    </div>
  );
}
