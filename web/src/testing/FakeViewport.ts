import type { Viewport, ViewportState } from "../app/viewport";

// The fake viewport seam (033, plan §6, TESTING §12.1). It starts wide or narrow
// and lets a test resize: `set` records the value and calls every subscriber, as
// a real `matchMedia` change event would. The app reads it through `Deps`, so no
// test mutates `window`.
export class FakeViewport implements Viewport {
  private isNarrow: boolean;
  private isRail: boolean;
  private viewportWidth: number;
  private viewportHeight: number;
  private readonly listeners = new Set<(state: ViewportState) => void>();

  constructor(initial: boolean = false, rail: boolean = false, width: number = 1440, height: number = 900) {
    this.isNarrow = initial;
    this.isRail = rail && !initial;
    this.viewportWidth = width;
    this.viewportHeight = height;
  }

  narrow(): boolean {
    return this.isNarrow;
  }

  rail(): boolean {
    return this.isRail;
  }

  width(): number {
    return this.viewportWidth;
  }

  height(): number {
    return this.viewportHeight;
  }

  subscribe(onChange: (state: ViewportState) => void): () => void {
    this.listeners.add(onChange);
    return () => this.listeners.delete(onChange);
  }

  private notify(): void {
    const state: ViewportState = { narrow: this.isNarrow, rail: this.isRail };
    for (const listener of [...this.listeners]) {
      listener(state);
    }
  }

  /** set resizes the viewport and notifies subscribers; `rail` sets the rail band. */
  set(narrow: boolean, rail: boolean = false): void {
    this.isNarrow = narrow;
    this.isRail = narrow ? false : rail;
    this.notify();
  }

  /** setRail enters or leaves the 768–1279 px icon-rail band. */
  setRail(rail: boolean): void {
    this.isRail = rail && !this.isNarrow;
    this.notify();
  }

  /** setSize resizes the viewport dimensions without changing the breakpoints. */
  setSize(width: number, height: number): void {
    this.viewportWidth = width;
    this.viewportHeight = height;
  }

  get listenerCount(): number {
    return this.listeners.size;
  }
}
