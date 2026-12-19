import { describe, expect, it } from "vitest";
import { consoleLines, networkCalls } from "./setup";

// The shared setup's network guard (TESTING.md §10) replaces fetch/XHR/
// EventSource/WebSocket with failing stubs, records any accidental call, and
// captures console output. These tests prove the guard is load-bearing: a direct
// network call throws, and the console capture sees what was logged.
//
// Note: these tests make "leaked" calls on purpose, so each clears the recorded
// call before returning; the setup's afterEach then confirms nothing is left.

describe("network guard", () => {
  it("fails a direct fetch call", () => {
    expect(() => fetch("https://example.test/")).toThrow(/real fetch request/);
    expect(networkCalls.some((c) => c.kind === "fetch")).toBe(true);
    networkCalls.length = 0;
  });

  it("fails a direct XMLHttpRequest", () => {
    const xhr = new XMLHttpRequest();
    expect(() => xhr.open("GET", "https://example.test/")).toThrow(/real xhr request/);
    networkCalls.length = 0;
  });

  it("fails constructing an EventSource", () => {
    expect(() => new EventSource("https://example.test/events")).toThrow(/real eventsource request/);
    networkCalls.length = 0;
  });

  it("fails constructing a WebSocket", () => {
    expect(() => new WebSocket("wss://example.test/")).toThrow(/real websocket request/);
    networkCalls.length = 0;
  });
});

describe("console capture", () => {
  it("records console output so a credential leak can be asserted absent", () => {
    console.log("a line with a canary");
    expect(consoleLines.join("\n")).toContain("a line with a canary");
  });
});
