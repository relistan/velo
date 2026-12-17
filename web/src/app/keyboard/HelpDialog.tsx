import type { JSX } from "preact";
import { useRef } from "preact/hooks";
import { helpRows } from "./keymap";
import { useFocusTrap } from "./focusTrap";
import { strings } from "../strings";

// The shortcut help dialog (032, SPEC §15.6/§15.8, plan §1). It renders from the
// one key map, so the table a person reads is the table the dispatcher matches:
// docs cannot drift from bindings (plan §3.1). It is a modal `dialog` role; Esc
// closes it (the dispatcher owns Esc precedence, 032) and the shared focus trap
// keeps Tab inside and restores focus on close (033, SPEC §15.8).
export interface HelpDialogProps {
  readonly onClose: () => void;
}

export function HelpDialog({ onClose }: HelpDialogProps): JSX.Element {
  const dialogRef = useRef<HTMLDivElement | null>(null);
  const closeRef = useRef<HTMLButtonElement | null>(null);

  // Trap Tab inside and restore the previous focus on close (033, SPEC §15.8).
  useFocusTrap(dialogRef, closeRef);

  return (
    <div class="dialog-backdrop">
      <div ref={dialogRef} class="dialog" role="dialog" aria-modal="true" aria-label={strings.keyboard.helpTitle}>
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
