import type { SystemTheme } from "../design/theme";

// The fake system-theme seam (033, plan §6, TESTING §12.1). It starts at a fixed
// preference and lets a test flip the OS preference: `set` records the new value
// and calls every subscriber, exactly as a real `matchMedia` change event would.
//
// It is a fake, not a global stub: the app reads it through `Deps`, so no test
// mutates `window` (TESTING §12.5).
export class FakeSystemTheme implements SystemTheme {
  private dark: boolean;
  private readonly listeners = new Set<(prefersDark: boolean) => void>();

  constructor(initial: boolean = false) {
    this.dark = initial;
  }

  prefersDark(): boolean {
    return this.dark;
  }

  subscribe(onChange: (prefersDark: boolean) => void): () => void {
    this.listeners.add(onChange);
    return () => this.listeners.delete(onChange);
  }

  /** set flips the OS preference and notifies subscribers, as the OS would. */
  set(prefersDark: boolean): void {
    this.dark = prefersDark;
    for (const listener of [...this.listeners]) {
      listener(prefersDark);
    }
  }

  /** listenerCount proves an unsubscribe happened (no leak between tests). */
  get listenerCount(): number {
    return this.listeners.size;
  }
}
