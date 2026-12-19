import { describe, expect, it } from "vitest";
import { FakeEventSource, FakeEventSourceFactory } from "./FakeEventSource";

// FakeEventSource is production-grade test infrastructure (TESTING §5.2): its
// push, listener bookkeeping and close are covered so a test relying on it can
// trust it (020, plan §2).

describe("FakeEventSource", () => {
  it("delivers a frame only to listeners for that event type", () => {
    const source = new FakeEventSource("/api/events");
    const seen: string[] = [];

    source.addEventListener("counts", (ev) => seen.push(`counts:${ev.data}`));
    source.addEventListener("changed", (ev) => seen.push(`changed:${ev.data}`));

    source.push("counts", { folders: [] });

    expect(seen).toEqual(['counts:{"folders":[]}']);
    expect(source.hasListeners("changed")).toBe(true);
  });

  it("records close", () => {
    const source = new FakeEventSource("/api/events");
    source.close();
    expect(source.closed).toBe(true);
  });

  it("factory records every opened stream and returns the last", () => {
    const factory = new FakeEventSourceFactory();
    factory.open("/api/events");
    factory.open("/api/events");

    expect(factory.sources).toHaveLength(2);
    expect(factory.last()).toBe(factory.sources[1]);
  });
});
