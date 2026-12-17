import { closeSync, mkdirSync, openSync } from "node:fs";
import { join } from "node:path";

// Per-test account allocation for the e2e tier (TESTING §4.2, §12.6). Playwright
// workers are separate processes, so an in-memory counter cannot stop two of
// them from choosing the same mailbox. A run-scoped directory of exclusive
// claim files gives every test a slot that no other worker can take.

/**
 * claimAccount takes the first unclaimed slot from pool and returns its account.
 * Claims use O_EXCL, which is atomic across processes; a slot is never reused
 * and the pool is never wrapped. Exhaustion is an error, not a collision.
 */
export function claimAccount(pool: readonly string[], dir: string): string {
  mkdirSync(dir, { recursive: true });

  for (let slot = 0; slot < pool.length; slot++) {
    const name = pool[slot];
    if (name === undefined) {
      continue;
    }

    let fd: number;
    try {
      fd = openSync(join(dir, `${slot}.lock`), "wx");
    } catch (err) {
      if ((err as NodeJS.ErrnoException).code === "EEXIST") {
        continue;
      }

      throw err;
    }

    closeSync(fd);
    return name;
  }

  throw new Error(`accounts pool ${dir} exhausted: ${pool.length} slots already claimed`);
}
