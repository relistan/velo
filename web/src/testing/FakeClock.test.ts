import { describe, expect, it, vi } from "vitest";
import { FakeClock } from "./FakeClock";

// FakeClock drives time explicitly and runs timers by hand (TESTING.md §12.4,
// plan §5): advance() runs due timers in deadline order, including timers
// scheduled while it runs.

describe("FakeClock", () => {
  it("starts at a fixed instant and moves with advance", () => {
    const clock = new FakeClock(new Date("2024-01-02T03:04:05Z"));
    expect(clock.now().toISOString()).toBe("2024-01-02T03:04:05.000Z");

    clock.advance(1000);
    expect(clock.now().toISOString()).toBe("2024-01-02T03:04:06.000Z");
  });

  it("runs a due timer exactly when its deadline is reached", () => {
    const clock = new FakeClock();
    const fired = vi.fn();

    clock.setTimeout(fired, 100);
    clock.advance(99);
    expect(fired).not.toHaveBeenCalled();

    clock.advance(1);
    expect(fired).toHaveBeenCalledTimes(1);
  });

  it("runs timers in deadline order regardless of scheduling order", () => {
    const clock = new FakeClock();
    const order: string[] = [];

    clock.setTimeout(() => order.push("late"), 30);
    clock.setTimeout(() => order.push("early"), 10);
    clock.setTimeout(() => order.push("middle"), 20);

    clock.advance(100);
    expect(order).toEqual(["early", "middle", "late"]);
  });

  it("runs a timer scheduled inside a timer before the advance ends", () => {
    const clock = new FakeClock();
    const order: string[] = [];

    clock.setTimeout(() => {
      order.push("first");
      clock.setTimeout(() => order.push("second"), 5);
    }, 10);

    clock.advance(50);
    expect(order).toEqual(["first", "second"]);
  });

  it("does not run a cancelled timer", () => {
    const clock = new FakeClock();
    const fired = vi.fn();

    const handle = clock.setTimeout(fired, 100);
    clock.clearTimeout(handle);
    clock.advance(200);

    expect(fired).not.toHaveBeenCalled();
    expect(clock.pending()).toBe(0);
  });
});
