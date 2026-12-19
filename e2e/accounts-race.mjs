// One racing worker for the account-allocation invariant (TESTING §12.6). It
// claims until the pool is exhausted, prints each claim on its own line, and
// treats exhaustion as the normal end of its work.
import { claimAccount } from "./accounts.ts";

const [dir, ...pool] = process.argv.slice(2);
if (dir === undefined || pool.length === 0) {
  process.stderr.write("usage: accounts-race.mjs <dir> <account>...\n");
  process.exit(2);
}

for (;;) {
  try {
    process.stdout.write(`${claimAccount(pool, dir)}\n`);
  } catch (err) {
    if (err instanceof Error && /exhausted/.test(err.message)) {
      process.exit(0);
    }

    throw err;
  }
}
