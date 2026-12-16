import { describe, expect, it } from "vitest";
import { FakeClock } from "../../testing/FakeClock";
import { createToastStore, toastLifetime } from "../toast/toasts";

// The toast store (020, SPEC §15.2): a 10 s lifetime driven by the injected
// clock, Undo dismissal, and an idempotent dismiss (plan §5). No real timers.

describe("toast store", () => {
  it("shows a toast and dismisses it after the 10 s lifetime", () => {
    const clock = new FakeClock();
    const store = createToastStore(clock);

    store.show("Saved.");
    expect(store.toasts.value).toHaveLength(1);

    clock.advance(toastLifetime - 1);
    expect(store.toasts.value).toHaveLength(1);

    clock.advance(1);
    expect(store.toasts.value).toHaveLength(0);
  });

  it("carries an Undo callback and dismisses when invoked", () => {
    const clock = new FakeClock();
    const store = createToastStore(clock);
    let undone = 0;

    const id = store.show("Archived.", { undo: () => (undone += 1) });
    const toast = store.toasts.value[0];
    expect(toast?.undo).toBeDefined();

    toast?.undo?.();
    store.dismiss(id);

    expect(undone).toBe(1);
    expect(store.toasts.value).toHaveLength(0);
  });

  it("dismiss is idempotent and clears its timer", () => {
    const clock = new FakeClock();
    const store = createToastStore(clock);

    const id = store.show("Info.");
    store.dismiss(id);
    store.dismiss(id);

    expect(store.toasts.value).toHaveLength(0);
    // No timer left behind to fire later.
    expect(clock.pending()).toBe(0);
  });

  it("carries a secondary action beside Undo", () => {
    const clock = new FakeClock();
    const store = createToastStore(clock);
    let ran = 0;

    store.show("Message sent.", { undo: () => undefined, action: { label: "View message", run: () => (ran += 1) } });

    const toast = store.toasts.value[0];
    expect(toast?.action?.label).toBe("View message");
    toast?.action?.run();
    expect(ran).toBe(1);
  });

  it("dispose clears every toast and pending timer", () => {
    const clock = new FakeClock();
    const store = createToastStore(clock);

    store.show("a");
    store.show("b");
    store.dispose();

    expect(store.toasts.value).toHaveLength(0);
    expect(clock.pending()).toBe(0);
  });

  it("newestUndoable returns the most recent toast carrying Undo (032 `z`)", () => {
    const clock = new FakeClock();
    const store = createToastStore(clock);

    expect(store.newestUndoable()).toBeNull();
    store.show("info only");
    expect(store.newestUndoable()).toBeNull();

    store.show("archived", { undo: () => undefined });
    store.show("another", { undo: () => undefined });
    expect(store.newestUndoable()?.message).toBe("another");

    // A newer non-undoable toast does not shadow the newest undoable one.
    store.show("info later");
    expect(store.newestUndoable()?.message).toBe("another");
  });
});
