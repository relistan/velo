import { execFileSync, spawn } from "node:child_process";
import { existsSync, mkdirSync, mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";

// Global setup for the e2e tier (TESTING §12.6, SPEC §19). It builds the
// tag-tagged and release binaries once, asserts only the tagged build carries
// the clock-control marker, compiles the independent seeder, and starts the
// loopback relays that make `localhost` reach the IPv4-only containers.
const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const binDir = join(here, ".bin");

const clockMarker = "velo-e2e-clock-control";

function build(args: string[]): void {
  execFileSync("go", args, { cwd: root, stdio: "inherit" });
}

function startRelays(): void {
  const child = spawn(process.execPath, [join(here, "relay.mjs")], { detached: true, stdio: "ignore" });
  child.unref();
  writeFileSync(join(binDir, "relay.pid"), String(child.pid ?? ""));
}

export default async function globalSetup(): Promise<void> {
  mkdirSync(binDir, { recursive: true });

  // A fresh, run-scoped lock directory for per-test account claims. Workers read
  // this path; clearing it at setup would let a concurrent run steal claims.
  const accountsDir = mkdtempSync(join(tmpdir(), "velo-e2e-accounts-"));
  writeFileSync(join(binDir, "accounts-dir"), accountsDir);

  if (!existsSync(join(root, "web", "dist", "index.html"))) {
    throw new Error("web/dist/index.html is missing; run `make web` (or `make e2e`) first");
  }

  build(["build", "-tags", "e2etest", "-o", join(binDir, "velo-e2e"), "./cmd/velo"]);
  build(["build", "-o", join(binDir, "velo-release"), "./cmd/velo"]);
  build(["build", "-o", join(binDir, "e2eseed"), "./tools/e2eseed"]);

  const tagged = readFileSync(join(binDir, "velo-e2e"));
  const release = readFileSync(join(binDir, "velo-release"));

  if (!tagged.includes(clockMarker)) {
    throw new Error("e2etest binary is missing the clock-control marker");
  }

  if (release.includes(clockMarker)) {
    throw new Error("release binary contains the e2etest clock-control marker");
  }

  startRelays();
}
