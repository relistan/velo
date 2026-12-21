import { createContext } from "preact";
import { useContext } from "preact/hooks";
import type { ApiClient } from "./api/types";
import type { Clock } from "./clock";
import type { ConfirmFn } from "./confirm";
import type { EventSourceFactory } from "./events";
import type { Navigation } from "./router/navigation";
import type { PrintFn } from "./print";
import type { RandomSource } from "./random";
import type { SystemTheme } from "../design/theme";
import type { Viewport } from "./viewport";

// The dependency bundle every component reads through context (TESTING.md §4.5,
// plan §2.2): the API client, the clock, the browser-history seam, and the
// locale/time zone the list formats dates with. Tests provide their own via
// renderApp; production passes the real ones in main.tsx.
export interface Deps {
  readonly api: ApiClient;
  readonly clock: Clock;
  /**
   * allowCustomServers mirrors the operator's `custom_servers.allow` policy
   * (SPEC.md §4). Security does not depend on it — the server enforces the
   * policy — it only hides a dead option on the sign-in page (plan §2.6).
   */
  readonly allowCustomServers: boolean;
  /**
   * signedIn is the server's cookie-presence hint, used only for the first
   * paint (plan §3). It is never trusted as authentication; the first 401
   * collapses the shell to sign-in.
   */
  readonly signedIn: boolean;
  /** navigation is the injected history seam (plan §2.2). */
  readonly navigation: Navigation;
  /** locale is the BCP-47 tag date/number formatting uses (TESTING §3.1). */
  readonly locale: string;
  /** timeZone is the IANA zone date formatting uses (TESTING §3.1). */
  readonly timeZone: string;
  /**
   * eventSource opens the §14.3 SSE stream (020). It is the one seam that owns
   * the browser's EventSource, so tests inject FakeEventSource and never touch
   * the global (TESTING §10).
   */
  readonly eventSource: EventSourceFactory;
  /**
   * random mints draft keys and temporary ids (TESTING §3.4/§4.5). Tests inject
   * a seeded source so a compose window's key is deterministic.
   */
  readonly random: RandomSource;
  /**
   * confirm asks the user before a destructive action (031, TESTING §4.5). It is
   * the one seam that owns `window.confirm`, so tests script both branches with
   * a fake and never mutate the global (TESTING §12.5).
   */
  readonly confirm: ConfirmFn;
  /**
   * systemTheme is the OS light/dark preference seam (033, SPEC §15.7, TESTING
   * §4.5). It is the one seam that owns `matchMedia`, so tests inject a fake and
   * never touch the global. Only `system` follows it; explicit light/dark ignore
   * it.
   */
  readonly systemTheme: SystemTheme;
  /**
   * viewport is the 768 px breakpoint seam (033, SPEC §15.9, TESTING §4.5). It
   * tells the menu button whether a press opens a drawer; breakpoint layout is
   * CSS-first, this only drives the interaction and its ARIA.
   */
  readonly viewport: Viewport;
  /**
   * print opens the browser's print dialog for the page (velo-92s). It is the one
   * seam that owns `window.print`, so tests inject a fake and never open a
   * dialog. The conversation view arranges the page so that only the chosen
   * message prints before it calls this.
   */
  readonly print: PrintFn;
}

export const DepsContext = createContext<Deps | null>(null);

/** useDeps returns the injected dependencies, or throws if none were provided. */
export function useDeps(): Deps {
  const deps = useContext(DepsContext);
  if (deps === null) {
    throw new Error("useDeps: no Deps provided; render inside AppContext");
  }

  return deps;
}
