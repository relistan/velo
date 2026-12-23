import { type ChildProcessWithoutNullStreams, execFileSync, spawn } from "node:child_process";
import { mkdtempSync, readFileSync, writeFileSync } from "node:fs";
import { createServer } from "node:net";
import { tmpdir } from "node:os";
import { dirname, join, resolve } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, test as base } from "@playwright/test";
import { claimAccount } from "./accounts";

// The e2e server fixture (TESTING §12.6, SPEC §19). Every test gets its own
// tagged `velo` process, temp data dir, free port and controllable clock, plus
// its own account seeded before sign-in. Nothing is shared between parallel
// tests: no mailbox, session, data dir, port or clock.
const here = dirname(fileURLToPath(import.meta.url));
const root = resolve(here, "..");
const binDir = join(here, ".bin");

export const password = "canary-password";
const imapPort = 1993;
const smtpPort = 2587;
// deadSMTPPort is an allowed custom port with nothing listening, so a test can
// sign in with a working IMAP and a submission endpoint that always refuses.
const deadSMTPPort = 2588;
const caFile = join(root, "deploy", ".certs", "ca.pem");
const accountsFile = join(root, "deploy", ".accounts", "accounts.txt");

/** epoch is the instant both page.clock and the server clock start at. */
export const epoch = new Date("2026-12-17T09:00:00Z");

interface ClockReply {
  readonly ok: boolean;
  readonly now: string;
  readonly error?: string;
}

export interface SeedResult {
  readonly username: string;
  readonly inbox: readonly { folder: string; subjects: readonly string[] }[];
  readonly sent: readonly { folder: string; subjects: readonly string[] }[];
  readonly drafts: readonly { folder: string; subjects: readonly string[] }[];
  readonly hostile: readonly { folder: string; subjects: readonly string[] }[];
}

export interface Velo {
  readonly url: string;
  readonly username: string;
  readonly seed: SeedResult;
  readonly fullHost: string;
  /** advance steps the server clock forward by a Go duration. */
  advance(duration: string): Promise<void>;
  /** running is false once the process exited. */
  alive(): boolean;
  stop(): Promise<void>;
}

function accountPool(): string[] {
  return readFileSync(accountsFile, "utf8")
    .split("\n")
    .map((line) => line.trim())
    .filter((line) => line !== "" && !line.startsWith("#"));
}

// takeAccount hands every test its own account so no two tests — concurrent or
// sequential, in this run or a prior one — share a mailbox. global-setup writes
// the run's exclusive-claim directory; claimAccount takes the first free slot
// atomically across workers and never wraps into an already-claimed one.
function takeAccount(): string {
  const pool = accountPool();
  if (pool.length === 0) {
    throw new Error(`accounts pool ${accountsFile} is empty; run make test-interop certs/accounts`);
  }

  const dir = readFileSync(join(binDir, "accounts-dir"), "utf8").trim();
  if (dir === "") {
    throw new Error("e2e account claim directory is missing; rerun playwright so global-setup runs");
  }

  return claimAccount(pool, dir);
}

function freePort(): Promise<number> {
  return new Promise((resolvePort, reject) => {
    const server = createServer();
    server.once("error", reject);
    server.listen(0, "127.0.0.1", () => {
      const address = server.address();
      const port = typeof address === "object" && address !== null ? address.port : 0;
      server.close(() => resolvePort(port));
    });
  });
}

function configFor(dataDir: string, port: number): string {
  return `listen = "127.0.0.1:${port}"
data_dir = ${JSON.stringify(dataDir)}
public_url = "http://127.0.0.1:${port}"

[imap]
host = "localhost"
port = ${imapPort}
security = "tls"

[smtp]
host = "localhost"
port = ${smtpPort}
security = "starttls"
auth = true
saves_sent = "true"

[tls_trust]
ca_file = ${JSON.stringify(caFile)}

[custom_servers]
allow = true
allowed_hosts = ["localhost"]
allowed_ports = [${imapPort}, ${smtpPort}, ${deadSMTPPort}]
allow_private_networks = true
`;
}

async function seed(username: string): Promise<SeedResult> {
  const stdout = execFileSync(
    join(binDir, "e2eseed"),
    ["-host", "localhost", "-port", String(imapPort), "-ca", caFile, "-username", username, "-password", password],
    { cwd: root, timeout: 60_000 },
  );
  return JSON.parse(String(stdout)) as SeedResult;
}

function readLines(stream: NodeJS.ReadableStream | null): { lines: string[]; waiters: (() => void)[] } {
  const state = { lines: [] as string[], waiters: [] as (() => void)[] };
  let buffer = "";
  stream?.on("data", (chunk: Buffer) => {
    buffer += chunk.toString("utf8");
    let index = buffer.indexOf("\n");
    while (index >= 0) {
      state.lines.push(buffer.slice(0, index));
      buffer = buffer.slice(index + 1);
      index = buffer.indexOf("\n");
    }
    for (const wake of state.waiters.splice(0)) {
      wake();
    }
  });
  return state;
}

async function nextLine(
  state: { lines: string[]; waiters: (() => void)[] },
  what: string,
  ms = 30_000,
  gone: () => boolean = () => false,
): Promise<string> {
  const deadline = Date.now() + ms;
  for (;;) {
    const line = state.lines.shift();
    if (line !== undefined) {
      return line;
    }
    if (gone()) {
      throw new Error(`process exited before ${what}`);
    }
    if (Date.now() > deadline) {
      throw new Error(`timed out waiting for ${what}`);
    }
    await new Promise<void>((wake) => {
      state.waiters.push(wake);
      setTimeout(wake, 50);
    });
  }
}

interface Server {
  readonly child: ChildProcessWithoutNullStreams;
  readonly addr: string;
}

// The port is free when picked but not held, so another process can take it
// before the server binds. Only that failure is retried, on a new port.
const startAttempts = 5;

/** startServer runs one velo-e2e process and resolves once it is listening. */
export async function startServer(pickPort: () => Promise<number> = freePort): Promise<Server> {
  for (let attempt = 1; ; attempt++) {
    const dataDir = mkdtempSync(join(tmpdir(), "velo-e2e-"));
    const port = await pickPort();
    const cfg = join(dataDir, "velo.toml");
    writeFileSync(cfg, configFor(dataDir, port));

    const child = spawn(join(binDir, "velo-e2e"), ["-config", cfg], {
      cwd: root,
      stdio: ["ignore", "pipe", "pipe", "pipe", "pipe", "pipe"],
    }) as ChildProcessWithoutNullStreams;

    const logs: string[] = [];
    let closed = false;
    child.stdout.on("data", (c: Buffer) => logs.push(c.toString("utf8")));
    child.stderr.on("data", (c: Buffer) => logs.push(c.toString("utf8")));
    child.on("exit", (code) => logs.push(`exit ${code ?? "signal"}`));
    // "close" follows the last of the output, so the logs are complete by then.
    child.on("close", () => (closed = true));

    const readiness = readLines(child.stdio[3] as NodeJS.ReadableStream);
    try {
      const line = await nextLine(readiness, "server readiness", 30_000, () => closed);
      const ready = JSON.parse(line) as { addr: string; tls: boolean };
      return { child, addr: ready.addr };
    } catch (err) {
      child.kill("SIGKILL");
      if (attempt < startAttempts && logs.join("").includes("address already in use")) {
        continue;
      }
      throw new Error(`server never became ready: ${String(err)}\n${logs.join("")}`);
    }
  }
}

async function launch(host: string): Promise<Velo> {
  const { child, addr } = await startServer();
  const replies = readLines(child.stdio[5] as NodeJS.ReadableStream);
  const commands = child.stdio[4] as NodeJS.WritableStream;

  const result = await seed(host);

  const velo: Velo = {
    url: `http://${addr}`,
    username: host,
    seed: result,
    fullHost: host,
    async advance(duration: string): Promise<void> {
      const before = replies.lines.length;
      commands.write(`${JSON.stringify({ advance: duration })}\n`);
      let reply: ClockReply;
      for (;;) {
        reply = JSON.parse(await nextLine(replies, "clock ack")) as ClockReply;
        if (reply !== undefined) {
          break;
        }
      }
      void before;
      if (!reply.ok) {
        throw new Error(`clock advance failed: ${reply.error ?? "unknown"}`);
      }
    },
    alive(): boolean {
      return child.exitCode === null && child.signalCode === null;
    },
    async stop(): Promise<void> {
      if (child.exitCode !== null || child.signalCode !== null) {
        return;
      }
      child.kill("SIGTERM");
      const deadline = Date.now() + 15_000;
      while (child.exitCode === null && child.signalCode === null && Date.now() < deadline) {
        await new Promise<void>((wake) => setTimeout(wake, 50));
      }
      if (child.exitCode === null && child.signalCode === null) {
        child.kill("SIGKILL");
      }
    },
  };

  return velo;
}

export const test = base.extend<{ velo: Velo }>({
  velo: async ({}, use) => {
    const host = takeAccount();
    let velo: Velo | undefined;
    try {
      velo = await launch(host);
      await use(velo);
    } finally {
      await velo?.stop();
    }
  },
});

export { expect };
