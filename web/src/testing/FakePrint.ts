import type { PrintFn } from "../app/print";

// FakePrint is the recording print seam for tests (TESTING.md §4.5, velo-92s). It
// counts the calls and runs an optional hook at the moment the browser would
// print, so a test can look at the page exactly as the print dialog would see it.
// It never opens a dialog and never touches `window.print`.
export class FakePrint {
  private calls = 0;
  private hook: (() => void) | null = null;
  private release: (() => void) | null = null;
  private held = false;
  private failing = false;

  /** onPrint runs `hook` synchronously inside each print call. */
  onPrint(hook: () => void): this {
    this.hook = hook;

    return this;
  }

  /** hold keeps print calls pending until `finish` is called (the dialog is open). */
  hold(): this {
    this.held = true;

    return this;
  }

  /** fail makes print calls reject, as a browser that cannot open the dialog would. */
  fail(): this {
    this.failing = true;

    return this;
  }

  /** finish closes a held dialog. */
  finish(): void {
    this.held = false;
    this.release?.();
    this.release = null;
  }

  /** count returns how many times printing was started. */
  count(): number {
    return this.calls;
  }

  readonly fn: PrintFn = () => {
    this.calls++;
    this.hook?.();

    if (this.failing) {
      return Promise.reject(new Error("print failed"));
    }

    if (!this.held) {
      return Promise.resolve();
    }

    return new Promise<void>((resolve) => {
      this.release = resolve;
    });
  };
}
