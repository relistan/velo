// The Clock the app reads time through (TESTING.md §4.5). This is the one module
// allowed to touch wall-clock time and timers (the ESLint override in
// eslint.config.js allows it here and nowhere else in web/src). Everything else
// takes the interface through AppContext, so tests drive time with a FakeClock
// without replacing globals.
export interface Clock {
  /** now returns the current instant. */
  now(): Date;
  /** setTimeout schedules fn after ms, returning a handle for clearTimeout. */
  setTimeout(fn: () => void, ms: number): number;
  /** clearTimeout cancels a pending timeout. */
  clearTimeout(handle: number): void;
}

/** The production clock: real wall-clock time and real timers. */
export const realClock: Clock = {
  now: () => new Date(),
  // window.setTimeout returns a numeric handle; the bare setTimeout may return
  // Node's Timeout object, so the browser entry point uses window explicitly.
  setTimeout: (fn, ms) => window.setTimeout(fn, ms),
  clearTimeout: (handle) => window.clearTimeout(handle),
};
