import { render } from "@testing-library/preact";
import { App } from "../app/App";
import { type Deps } from "../app/deps";
import { FakeApi } from "./FakeApi";
import { FakeClock } from "./FakeClock";

// renderApp wires a fresh app around the fakes for one test (TESTING.md §12.1,
// §12.2). Each call gets its own FakeApi and FakeClock; Testing Library unmounts
// the tree after the test, so no test shares signals, stores or DOM state.
export interface RenderAppOptions {
  /** The API fake; a fresh one is created when omitted. */
  readonly api?: FakeApi;
  /** The clock fake; a fresh one is created when omitted. */
  readonly clock?: FakeClock;
  /** Whether the operator allows custom servers (plan §2.6). Defaults true. */
  readonly allowCustomServers?: boolean;
  /** Called on a successful sign-in. */
  readonly onSignedIn?: () => void;
}

export interface RenderedApp {
  readonly api: FakeApi;
  readonly clock: FakeClock;
  readonly deps: Deps;
  readonly onSignedIn: () => void;
  readonly unmount: () => void;
}

/** renderApp mounts the app with fakes and returns them plus an unmount. */
export function renderApp(options: RenderAppOptions = {}): RenderedApp {
  const api = options.api ?? new FakeApi();
  const clock = options.clock ?? new FakeClock();
  const onSignedIn = options.onSignedIn ?? (() => undefined);
  const deps: Deps = {
    api,
    clock,
    allowCustomServers: options.allowCustomServers ?? true,
  };

  const { unmount } = render(<App deps={deps} onSignedIn={onSignedIn} />);

  return { api, clock, deps, onSignedIn, unmount };
}
