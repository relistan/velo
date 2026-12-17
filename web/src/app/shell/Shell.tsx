import type { JSX } from "preact";
import { useRef } from "preact/hooks";
import { useDeps } from "../deps";
import type { ApiClient, SessionResponse } from "../api/types";
import type { Navigation } from "../router/navigation";
import type { Clock } from "../clock";
import type { EventSourceFactory } from "../events";
import type { RandomSource } from "../random";
import type { Viewport } from "../viewport";
import { ShellBody } from "./ShellBody";
import { createShellStore, type ShellStore } from "./store";

// The signed-in shell (014, SPEC §15.1/§15.2). It owns one per-mount store and
// tears it down on unmount. The top bar, navigation, list and pagination are
// built on top of that store; no search, settings, help or compose control
// exists yet — each lands with the item that gives it behaviour (plan §1).
export interface ShellProps {
  readonly session: SessionResponse;
  readonly api: ApiClient;
  readonly navigation: Navigation;
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
  /** eventSource opens the §14.3 stream (020). */
  readonly eventSource?: EventSourceFactory;
  /** random mints compose draft keys (026). */
  readonly random?: RandomSource;
  /** viewport drives the drawer below 768 px (033, SPEC §15.9). */
  readonly viewport?: Viewport;
  /** onSignedOut collapses the whole app to sign-in once (plan §3). */
  readonly onSignedOut: () => void;
  /**
   * onThemeChange reports a live session theme change (a Settings save) to the
   * app root, the single document-theme owner (033, SPEC §15.7, plan §3.1).
   */
  readonly onThemeChange?: (theme: "system" | "light" | "dark") => void;
}

export function Shell(props: ShellProps): JSX.Element {
  const { session, api, navigation, clock, locale, timeZone, eventSource, random, viewport, onSignedOut, onThemeChange } = props;

  // One store per mount (created lazily in a ref, never at module scope, and
  // never recreated on re-render), so navigation is subscribed exactly once.
  const deps = useDeps();
  const storeRef = useRef<ShellStore | null>(null);
  if (storeRef.current === null) {
    storeRef.current = createShellStore({
      api,
      navigation,
      clock,
      locale,
      timeZone,
      eventSource,
      random,
      viewport,
      confirm: deps.confirm,
      onSignedOut,
    });
    storeRef.current.setSession(session);
  }

  return (
    <ShellBody
      store={storeRef.current}
      session={session}
      api={api}
      clock={clock}
      locale={locale}
      timeZone={timeZone}
      onThemeChange={onThemeChange}
    />
  );
}
