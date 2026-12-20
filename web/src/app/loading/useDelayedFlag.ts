import { useEffect, useState } from "preact/hooks";
import type { Clock } from "../clock";

/**
 * spinnerDelayMs is how long a load must run before a spinner appears. Loads
 * that finish sooner (cached, prefetched or just fast) never flash one.
 */
export const spinnerDelayMs = 200;

/**
 * useDelayedFlag is true once `active` has stayed true for `delayMs` on the
 * injected clock, and false as soon as `active` goes false (TESTING.md §3.1,
 * §4.5). Time goes through the Clock, never a raw timer, so a test drives it
 * with a FakeClock.
 */
export function useDelayedFlag(clock: Clock, active: boolean, delayMs: number = spinnerDelayMs): boolean {
  const [elapsed, setElapsed] = useState(false);

  useEffect(() => {
    if (!active) {
      setElapsed(false);
      return undefined;
    }

    const handle = clock.setTimeout(() => setElapsed(true), delayMs);
    return () => clock.clearTimeout(handle);
  }, [clock, active, delayMs]);

  return active && elapsed;
}
