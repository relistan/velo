import { describe, expect, it } from "vitest";
import { createReadStateEvents, type ReadStateEffect, type ReadStateUpdate } from "./readState";

// The read-state event bus (velo-2dn): synchronous, per-instance, and it hands
// the emitter a combined undo handle for the changes its subscribers applied.

function effect(log: string[], label: string, changed = true): ReadStateEffect {
  let live = true;
  return {
    revert() {
      if (!live) {
        return false;
      }

      live = false;
      log.push(label);
      return changed;
    },
  };
}

describe("readState events", () => {
  const update: ReadStateUpdate = { threads: ["k1"], unread: false };

  it("delivers an update to every subscriber and combines their undo handles", () => {
    const events = createReadStateEvents();
    const seen: ReadStateUpdate[] = [];
    const log: string[] = [];
    events.subscribe((ev) => {
      seen.push(ev);
      return effect(log, "first");
    });
    events.subscribe((ev) => {
      seen.push(ev);
      return effect(log, "second");
    });

    const applied = events.emit(update);
    expect(seen).toEqual([update, update]);
    expect(applied).not.toBeNull();
    expect(applied?.revert()).toBe(true);
    // Undo runs in reverse subscription order, once per handle.
    expect(log).toEqual(["second", "first"]);
    expect(applied?.revert()).toBe(false);
    expect(log).toEqual(["second", "first"]);
  });

  it("returns null when there are no subscribers or none changed anything", () => {
    const events = createReadStateEvents();
    expect(events.emit(update)).toBeNull();

    events.subscribe((ev) => {
      expect(ev).toBe(update);
      return null;
    });
    expect(events.emit(update)).toBeNull();
  });

  it("reports false when all subscribed undos were no-ops", () => {
    const events = createReadStateEvents();
    const log: string[] = [];
    events.subscribe(() => effect(log, "noop", false));

    const applied = events.emit(update);
    expect(applied?.revert()).toBe(false);
    expect(log).toEqual(["noop"]);
  });

  it("stops delivering after unsubscribe", () => {
    const events = createReadStateEvents();
    let calls = 0;
    const unsubscribe = events.subscribe(() => {
      calls++;
      return null;
    });

    events.emit(update);
    unsubscribe();
    events.emit(update);
    expect(calls).toBe(1);
  });

  it("skips a subscriber removed during delivery", () => {
    const events = createReadStateEvents();
    let second = 0;
    let unsubscribeSecond: () => void = () => undefined;
    events.subscribe(() => {
      unsubscribeSecond();
      return null;
    });
    unsubscribeSecond = events.subscribe(() => {
      second++;
      return null;
    });

    expect(events.emit(update)).toBeNull();
    expect(second).toBe(0);
  });
});
