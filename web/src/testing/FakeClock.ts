import type { Clock } from "../app/clock";

// FakeClock drives time explicitly in tests (TESTING.md §4.5, §12.4). advance()
// runs due timers in deadline order, including timers scheduled while it runs,
// and moves now() to the target instant. No real timers are involved.
export class FakeClock implements Clock {
  private current: number;
  private nextHandle = 1;
  private readonly timers = new Map<number, { at: number; fn: () => void }>();

  constructor(start: Date = new Date("2024-01-02T03:04:05Z")) {
    this.current = start.getTime();
  }

  now(): Date {
    return new Date(this.current);
  }

  setTimeout(fn: () => void, ms: number): number {
    const handle = this.nextHandle++;
    this.timers.set(handle, { at: this.current + Math.max(0, ms), fn });
    return handle;
  }

  clearTimeout(handle: number): void {
    this.timers.delete(handle);
  }

  /** advance moves time forward by ms, running each due timer in deadline order. */
  advance(ms: number): void {
    const target = this.current + ms;

    for (;;) {
      let dueHandle: number | null = null;
      let dueAt = Number.POSITIVE_INFINITY;

      for (const [handle, timer] of this.timers) {
        if (timer.at <= target && timer.at < dueAt) {
          dueAt = timer.at;
          dueHandle = handle;
        }
      }

      if (dueHandle === null) {
        break;
      }

      const timer = this.timers.get(dueHandle);
      this.timers.delete(dueHandle);
      this.current = dueAt;
      timer?.fn();
    }

    this.current = target;
  }

  /** pending reports how many timers are still scheduled. */
  pending(): number {
    return this.timers.size;
  }
}
