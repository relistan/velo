import { render } from "@testing-library/preact";
import { App } from "../app/App";
import { type Deps } from "../app/deps";
import { FakeApi } from "./FakeApi";
import { FakeClock } from "./FakeClock";
import { FakeEventSourceFactory } from "./FakeEventSource";
import { FakeNavigation } from "./FakeNavigation";
import { FakeRandom } from "./FakeRandom";
import { FakeConfirm } from "./FakeConfirm";
import { FakePrint } from "./FakePrint";
import { FakeSystemTheme } from "./FakeSystemTheme";
import { FakeViewport } from "./FakeViewport";
import type { RandomSource } from "../app/random";

// renderApp wires a fresh app around the fakes for one test (TESTING.md §12.1,
// §12.2). Each call gets its own FakeApi, FakeClock and FakeNavigation; Testing
// Library unmounts the tree after the test, so no test shares signals, stores or
// DOM state.
export interface RenderAppOptions {
  /** The API fake; a fresh one is created when omitted. */
  readonly api?: FakeApi;
  /** The clock fake; a fresh one is created when omitted. */
  readonly clock?: FakeClock;
  /** The navigation fake; a fresh one is created when omitted. */
  readonly navigation?: FakeNavigation;
  /**
   * The event-source factory; a fresh FakeEventSourceFactory is created when
   * omitted so a test can push frames without a real stream (020, TESTING §10).
   */
  readonly eventSource?: FakeEventSourceFactory;
  /** Whether the operator allows custom servers (plan §2.6). Defaults true. */
  readonly allowCustomServers?: boolean;
  /** The bootstrap signed-in hint (plan §3). Defaults false. */
  readonly signedIn?: boolean;
  /** The initial path the fake navigation starts at. Defaults "/inbox". */
  readonly path?: string;
  /** The locale date formatting uses (TESTING §3.1). Defaults en-US. */
  readonly locale?: string;
  /** The time zone date formatting uses (TESTING §3.1). Defaults UTC. */
  readonly timeZone?: string;
  /** Called on a successful sign-in. */
  readonly onSignedIn?: () => void;
  /** The random source; a fresh FakeRandom is created when omitted (026). */
  readonly random?: RandomSource;
  /** The confirmation seam; a fresh FakeConfirm (answering yes) when omitted (031). */
  readonly confirm?: FakeConfirm;
  /** The OS theme seam; a fresh FakeSystemTheme (light) when omitted (033). */
  readonly systemTheme?: FakeSystemTheme;
  /** The viewport seam; a fresh wide FakeViewport when omitted (033). */
  readonly viewport?: FakeViewport;
  /** The print seam; a fresh FakePrint when omitted (velo-92s). */
  readonly print?: FakePrint;
}

export interface RenderedApp {
  readonly api: FakeApi;
  readonly clock: FakeClock;
  readonly navigation: FakeNavigation;
  readonly eventSource: FakeEventSourceFactory;
  readonly random: RandomSource;
  readonly confirm: FakeConfirm;
  readonly systemTheme: FakeSystemTheme;
  readonly viewport: FakeViewport;
  readonly print: FakePrint;
  readonly deps: Deps;
  readonly onSignedIn: () => void;
  readonly unmount: () => void;
}

/** renderApp mounts the app with fakes and returns them plus an unmount. */
export function renderApp(options: RenderAppOptions = {}): RenderedApp {
  const api = options.api ?? new FakeApi();
  const clock = options.clock ?? new FakeClock();
  const navigation = options.navigation ?? new FakeNavigation(options.path ?? "/inbox");
  const eventSource = options.eventSource ?? new FakeEventSourceFactory();
  const random = options.random ?? new FakeRandom();
  const confirm = options.confirm ?? new FakeConfirm();
  const systemTheme = options.systemTheme ?? new FakeSystemTheme(false);
  const viewport = options.viewport ?? new FakeViewport(false);
  const print = options.print ?? new FakePrint();
  const onSignedIn = options.onSignedIn ?? (() => undefined);
  const deps: Deps = {
    api,
    clock,
    allowCustomServers: options.allowCustomServers ?? true,
    signedIn: options.signedIn ?? false,
    navigation,
    locale: options.locale ?? "en-US",
    timeZone: options.timeZone ?? "UTC",
    eventSource: eventSource.open,
    random,
    confirm: confirm.fn,
    systemTheme,
    viewport,
    print: print.fn,
  };

  const { unmount } = render(<App deps={deps} onSignedIn={onSignedIn} />);

  return { api, clock, navigation, eventSource, random, confirm, systemTheme, viewport, print, deps, onSignedIn, unmount };
}
