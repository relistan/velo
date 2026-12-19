import { existsSync, readFileSync } from "node:fs";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Stops the loopback relays started by global-setup.
export default async function globalTeardown(): Promise<void> {
  const here = dirname(fileURLToPath(import.meta.url));
  const pidFile = join(resolve(here), ".bin", "relay.pid");
  if (!existsSync(pidFile)) {
    return;
  }

  const pid = Number(readFileSync(pidFile, "utf8").trim());
  if (Number.isInteger(pid) && pid > 0) {
    try {
      process.kill(pid);
    } catch {
      // already gone
    }
  }
}
