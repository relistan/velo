import type { JSX } from "preact";
import { strings } from "../strings";
import type { ToastAction } from "../toast/toasts";
import type { ShellStore } from "./store";
import "./toast.css";

// The toast host renders the shell store's bottom-left notifications (020, SPEC
// §15.2). It splits toasts into a polite live region (info) and an assertive one
// (errors), so a screen reader announces a status quietly but a failure at once.
// A toast's message is server-authored text rendered as text, never HTML (plan
// §3); Undo appears only when the caller supplied a callback.
export function ToastHost({ store }: { readonly store: ShellStore }): JSX.Element | null {
  const toasts = store.toasts.value;
  if (toasts.length === 0) {
    return null;
  }

  const polite = toasts.filter((t) => t.tone === "info");
  const assertive = toasts.filter((t) => t.tone === "error");

  return (
    <div class="toasts">
      <div class="toasts__region" role="status" aria-live="polite">
        {polite.map((t) => (
          <ToastItem
            key={t.id}
            id={t.id}
            message={t.message}
            undo={t.undo}
            action={t.action}
            onDismiss={store.dismissToast}
          />
        ))}
      </div>
      <div class="toasts__region" role="alert" aria-live="assertive">
        {assertive.map((t) => (
          <ToastItem
            key={t.id}
            id={t.id}
            message={t.message}
            undo={t.undo}
            action={t.action}
            onDismiss={store.dismissToast}
          />
        ))}
      </div>
    </div>
  );
}

/** ToastItem is one notification with an optional Undo and a dismiss button. */
function ToastItem(props: {
  readonly id: number;
  readonly message: string;
  readonly undo?: () => void;
  readonly action?: ToastAction;
  readonly onDismiss: (id: number) => void;
}): JSX.Element {
  return (
    <div class="toast">
      <span class="toast__message">{props.message}</span>
      {props.undo !== undefined ? (
        <button
          type="button"
          class="toast__undo"
          onClick={() => {
            props.undo?.();
            props.onDismiss(props.id);
          }}
        >
          {strings.toast.undo}
        </button>
      ) : null}
      {props.action !== undefined ? (
        <button
          type="button"
          class="toast__action"
          onClick={() => {
            props.action?.run();
            props.onDismiss(props.id);
          }}
        >
          {props.action.label}
        </button>
      ) : null}
      <button
        type="button"
        class="toast__dismiss"
        aria-label={strings.toast.dismiss}
        onClick={() => props.onDismiss(props.id)}
      >
        <span aria-hidden="true">×</span>
      </button>
    </div>
  );
}
