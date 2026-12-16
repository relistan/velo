import { signal, type Signal } from "@preact/signals";
import type { Clock } from "../clock";

// The toast store (020, SPEC §15.2, plan §2). It is created per shell mount and
// owns the bottom-left notifications: a toast stays for 10 s, carries Undo when
// a caller supplies one, and dismisses on its own timer (driven by the injected
// Clock, never a global setTimeout). Messages are server-authored text rendered
// as text, never HTML (plan §3).

/** How long a toast stays before dismissing itself (SPEC §15.2). */
export const toastLifetime = 10_000;

/** ToastTone decides whether a toast is polite (info) or assertive (error). */
export type ToastTone = "info" | "error";

/** ToastAction is a secondary button beside Undo ("View message", "Open draft"). */
export interface ToastAction {
  readonly label: string;
  readonly run: () => void;
}

/** One visible toast. undo/action are present only when the caller supplied them. */
export interface Toast {
  readonly id: number;
  readonly message: string;
  readonly tone: ToastTone;
  readonly undo?: () => void;
  readonly action?: ToastAction;
}

/** ShowOptions configures a toast's tone, optional Undo and secondary action. */
export interface ShowOptions {
  readonly tone?: ToastTone;
  readonly undo?: () => void;
  readonly action?: ToastAction;
}

/** ToastStore is the shell's toast state and behaviour. */
export interface ToastStore {
  readonly toasts: Signal<Toast[]>;
  /** show adds a toast, arms its 10 s timer and returns its id. */
  show(message: string, options?: ShowOptions): number;
  /** dismiss removes a toast and clears its timer (idempotent). */
  dismiss(id: number): void;
  /**
   * newestUndoable returns the most recent toast that carries an Undo callback,
   * or null. `z` reuses this so a shortcut undoes exactly what the newest Undo
   * button would (032 plan §3.4).
   */
  newestUndoable(): Toast | null;
  /** dispose clears every toast and timer (called on unmount). */
  dispose(): void;
}

/** createToastStore builds an empty store bound to the injected clock. */
export function createToastStore(clock: Clock): ToastStore {
  const toasts = signal<Toast[]>([]);
  const timers = new Map<number, number>();
  let nextId = 1;

  const dismiss = (id: number): void => {
    const handle = timers.get(id);
    if (handle !== undefined) {
      clock.clearTimeout(handle);
      timers.delete(id);
    }

    toasts.value = toasts.value.filter((t) => t.id !== id);
  };

  const show = (message: string, options: ShowOptions = {}): number => {
    const id = nextId++;
    const toast: Toast = { id, message, tone: options.tone ?? "info", undo: options.undo, action: options.action };

    toasts.value = [...toasts.value, toast];
    timers.set(
      id,
      clock.setTimeout(() => dismiss(id), toastLifetime),
    );

    return id;
  };

  const dispose = (): void => {
    for (const handle of timers.values()) {
      clock.clearTimeout(handle);
    }

    timers.clear();
    toasts.value = [];
  };

  const newestUndoable = (): Toast | null => {
    for (let i = toasts.value.length - 1; i >= 0; i--) {
      const toast = toasts.value[i];
      if (toast !== undefined && toast.undo !== undefined) {
        return toast;
      }
    }

    return null;
  };

  return { toasts, show, dismiss, newestUndoable, dispose };
}
