import { afterEach, beforeEach } from "vitest";

// The shared test setup (TESTING.md §10, §12.5). It replaces the network globals
// with functions that fail the test, so an accidental fetch/XHR/EventSource/
// WebSocket is a defect, not a slow test. This is the one file allowed to mutate
// globals (an ESLint override in eslint.config.js). It also records console
// output so a test can prove a credential never reaches a log line.

export interface NetworkCall {
  readonly kind: "fetch" | "xhr" | "eventsource" | "websocket";
  readonly url: string;
}

// networkCalls is per-test state, reset in beforeEach so no test sees another's.
export const networkCalls: NetworkCall[] = [];

// consoleLines accumulates every console method's arguments as a string, so a
// test can assert a secret was never logged.
export const consoleLines: string[] = [];

function fail(kind: NetworkCall["kind"], url: string): never {
  networkCalls.push({ kind, url });
  throw new Error(`test made a real ${kind} request to ${url}; use FakeApi instead`);
}

// installGuards replaces the globals. It runs once per file; the per-test reset
// happens in the hooks below.
function installGuards(): void {
  const g = globalThis as unknown as Record<string, unknown>;

  g.fetch = (input: unknown) => fail("fetch", String(input));
  g.XMLHttpRequest = class {
    open(_method: string, url: string): void {
      fail("xhr", url);
    }
  };
  g.EventSource = class {
    constructor(url: string) {
      fail("eventsource", url);
    }
  };
  g.WebSocket = class {
    constructor(url: string) {
      fail("websocket", url);
    }
  };
}

function captureConsole(): void {
  const methods = ["log", "info", "warn", "error", "debug"] as const;

  for (const method of methods) {
    const original = console[method].bind(console);
    console[method] = (...args: unknown[]) => {
      consoleLines.push(args.map(String).join(" "));
      original(...args);
    };
  }
}

installGuards();
captureConsole();

beforeEach(() => {
  networkCalls.length = 0;
  consoleLines.length = 0;
});

afterEach(() => {
  if (networkCalls.length > 0) {
    throw new Error(`test leaked a real network call: ${JSON.stringify(networkCalls)}`);
  }
});
