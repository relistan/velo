import { spawn } from "node:child_process";
import { mkdtempSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { join, resolve } from "node:path";
import { expect, test } from "@playwright/test";
import { claimAccount } from "../accounts";
import { startServer } from "../fixtures";

// Harness invariants (TESTING §4.2, §12.6): parallel workers claim accounts
// atomically from a run-scoped directory, never reuse a slot and never wrap.
test.describe("account allocation", () => {
  test("claims each slot once and refuses to wrap", () => {
    const dir = mkdtempSync(join(tmpdir(), "velo-e2e-claims-"));
    const pool = ["a@test", "b@test", "c@test"];

    const claimed = [claimAccount(pool, dir), claimAccount(pool, dir), claimAccount(pool, dir)];
    expect(new Set(claimed).size).toBe(pool.length);
    expect(claimed.sort()).toEqual([...pool].sort());
    expect(() => claimAccount(pool, dir)).toThrow(/exhausted/);
  });

  test("concurrent worker processes never claim the same slot", async () => {
    // Playwright workers are separate processes, so the atomicity that matters
    // is across processes, not within one. Two children race for the same pool;
    // their combined claims must be exactly the pool, with no duplicate (B1).
    const dir = mkdtempSync(join(tmpdir(), "velo-e2e-race-"));
    const pool = Array.from({ length: 8 }, (_, i) => `acct-${i}@test`);
    const script = resolve(import.meta.dirname, "../accounts-race.mjs");

    async function runWorker(): Promise<string[]> {
      const child = spawn(process.execPath, [script, dir, ...pool], { stdio: ["ignore", "pipe", "inherit"] });
      let out = "";
      child.stdout.on("data", (chunk: Buffer) => (out += chunk.toString("utf8")));
      const code = await new Promise<number | null>((done) => child.on("exit", done));
      expect(code).toBe(0);
      return out.split("\n").map((line) => line.trim()).filter((line) => line !== "");
    }

    const [first, second] = await Promise.all([runWorker(), runWorker()]);
    const claims = [...first, ...second];

    expect(claims).toHaveLength(pool.length);
    expect(new Set(claims).size).toBe(pool.length);
    expect(claims.sort()).toEqual([...pool].sort());
  });
});

test.describe("server start", () => {
  test("picks a new port when another process has taken the first", async () => {
    const holder = createServer();
    await new Promise<void>((done) => holder.listen(0, "127.0.0.1", done));
    const address = holder.address();
    const taken = typeof address === "object" && address !== null ? address.port : 0;

    let picks = 0;
    const spare = createServer();
    await new Promise<void>((done) => spare.listen(0, "127.0.0.1", done));
    const spareAddress = spare.address();
    const free = typeof spareAddress === "object" && spareAddress !== null ? spareAddress.port : 0;
    await new Promise((done) => spare.close(done));

    const server = await startServer(async () => (picks++ === 0 ? taken : free));
    try {
      expect(picks).toBe(2);
      expect(server.addr).toBe(`127.0.0.1:${free}`);
    } finally {
      server.child.kill("SIGKILL");
      await new Promise((done) => holder.close(done));
    }
  });
});
