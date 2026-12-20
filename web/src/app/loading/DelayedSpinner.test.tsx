import { act, render, screen } from "@testing-library/preact";
import { describe, expect, it } from "vitest";
import { FakeClock } from "../../testing/FakeClock";
import { DelayedSpinner } from "./DelayedSpinner";
import { spinnerDelayMs } from "./useDelayedFlag";

// The delayed spinner (velo-3xm): nothing for a fast load, a labelled status
// region once the load outlasts the delay, gone as soon as the load ends. Time
// is the FakeClock, never a real timer (TESTING §3.1).

describe("DelayedSpinner", () => {
  it("renders nothing until the delay has elapsed, then a labelled status", () => {
    const clock = new FakeClock();
    render(<DelayedSpinner clock={clock} label="Loading things…" />);

    expect(screen.queryByRole("status")).toBeNull();

    act(() => clock.advance(spinnerDelayMs - 1));
    expect(screen.queryByRole("status")).toBeNull();

    act(() => clock.advance(1));
    const status = screen.getByRole("status");
    expect(status.textContent).toBe("Loading things…");
    expect(status.querySelector(".spinner__ring")?.getAttribute("aria-hidden")).toBe("true");
  });

  it("never shows, and leaves no timer behind, when the load ends within the delay", () => {
    const clock = new FakeClock();
    const view = render(<DelayedSpinner clock={clock} label="Loading things…" />);
    expect(clock.pending()).toBe(1);

    view.rerender(<DelayedSpinner clock={clock} label="Loading things…" active={false} />);
    expect(clock.pending()).toBe(0);

    act(() => clock.advance(spinnerDelayMs * 5));
    expect(screen.queryByRole("status")).toBeNull();
  });

  it("disappears when the load ends and restarts the delay for the next load", () => {
    const clock = new FakeClock();
    const view = render(<DelayedSpinner clock={clock} label="Loading things…" />);

    act(() => clock.advance(spinnerDelayMs));
    expect(screen.queryByRole("status")).not.toBeNull();

    view.rerender(<DelayedSpinner clock={clock} label="Loading things…" active={false} />);
    expect(screen.queryByRole("status")).toBeNull();

    view.rerender(<DelayedSpinner clock={clock} label="Loading things…" active />);
    expect(screen.queryByRole("status")).toBeNull();

    act(() => clock.advance(spinnerDelayMs));
    expect(screen.queryByRole("status")).not.toBeNull();
  });
});
