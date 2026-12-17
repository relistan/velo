import { useEffect } from "preact/hooks";

// The focus trap shared by the modal dialogs (033, SPEC.md §15.8, plan §4). 032
// focused the dialog and restored focus on close but never trapped Tab, so a
// keyboard user could tab out of an `aria-modal` dialog into the page behind it.
//
// The hook: remembers what was focused, focuses the initial control, keeps
// Tab/Shift+Tab inside the container, and restores the previous focus on close.
// Esc is not handled here — the dispatcher owns Esc precedence (032), and the
// dialog's own onClose runs from there.
//
// It is a hook (not a library) so the two dialogs share one rule, and it is a
// DOM effect: mounted on open, removed on close.

/** focusableWithin returns the tabbable controls inside a container, in DOM order. */
export function focusableWithin(container: HTMLElement | null): HTMLElement[] {
  if (container === null) {
    return [];
  }

  const selector = [
    "a[href]",
    "button:not([disabled])",
    "input:not([disabled])",
    "select:not([disabled])",
    "textarea:not([disabled])",
    "[tabindex]:not([tabindex='-1'])",
  ].join(",");

  return Array.from(container.querySelectorAll<HTMLElement>(selector)).filter(
    (el) => !el.hasAttribute("hidden") && el.getAttribute("aria-hidden") !== "true",
  );
}

/**
 * Ref is the minimal shape a Preact `useRef` result has: a mutable `current`.
 * Declared locally because `preact/hooks` re-exports `useRef` but not the
 * `RefObject` type (it lives in `preact` itself).
 */
export interface Ref<T> {
  current: T | null;
}

/**
 * useFocusTrap keeps focus inside `containerRef` while it is mounted, focusing
 * `initialFocusRef` first (or the container itself when it has no control) and
 * restoring the previous focus when the dialog closes.
 */
export function useFocusTrap(containerRef: Ref<HTMLElement>, initialFocusRef?: Ref<HTMLElement>): void {
  useEffect(() => {
    const previous = document.activeElement as HTMLElement | null;
    const container = containerRef.current;

    const initial = initialFocusRef?.current ?? focusableWithin(container)[0] ?? container;
    initial?.focus?.();

    const onKeyDown = (ev: KeyboardEvent): void => {
      if (ev.key !== "Tab") {
        return;
      }

      const focusables = focusableWithin(containerRef.current);
      if (focusables.length === 0) {
        ev.preventDefault();
        containerRef.current?.focus?.();
        return;
      }

      const first = focusables[0]!;
      const last = focusables[focusables.length - 1]!;
      const active = document.activeElement;
      const inside = containerRef.current?.contains(active as Node | null) ?? false;

      if (ev.shiftKey) {
        if (!inside || active === first) {
          ev.preventDefault();
          last.focus();
        }

        return;
      }

      if (!inside || active === last) {
        ev.preventDefault();
        first.focus();
      }
    };

    document.addEventListener("keydown", onKeyDown, true);
    return () => {
      document.removeEventListener("keydown", onKeyDown, true);
      previous?.focus?.();
    };
  }, [containerRef, initialFocusRef]);
}
