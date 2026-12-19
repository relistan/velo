import type { Navigation } from "../app/router/navigation";

// FakeNavigation drives the history seam in tests (014, plan §2.2, TESTING §4.1).
// Components read and push through this instead of touching location/history, so
// navigation is deterministic and no global is shared between tests.
export class FakeNavigation implements Navigation {
  private current: string;
  private title = "";
  private readonly listeners = new Set<(path: string) => void>();

  constructor(initial = "/inbox") {
    this.current = initial;
  }

  path(): string {
    return this.current;
  }

  push(path: string): void {
    this.current = path;
    this.notify();
  }

  replace(path: string): void {
    this.current = path;
    this.notify();
  }

  subscribe(fn: (path: string) => void): () => void {
    this.listeners.add(fn);
    return () => this.listeners.delete(fn);
  }

  setTitle(text: string): void {
    this.title = text;
  }

  /** titleText returns the last title set through the seam. */
  titleText(): string {
    return this.title;
  }

  /** back simulates a browser Back to the given path (fires subscribers). */
  backTo(path: string): void {
    this.current = path;
    this.notify();
  }

  private notify(): void {
    for (const fn of this.listeners) {
      fn(this.current);
    }
  }
}
