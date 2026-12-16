import type { JSX } from "preact";
import { useEffect } from "preact/hooks";
import type { ApiClient, SessionResponse } from "../api/types";
import type { Clock } from "../clock";
import { strings } from "../strings";
import { TopBar } from "./TopBar";
import { Navigation } from "./Navigation";
import { MessageList } from "./MessageList";
import { ToastHost } from "./ToastHost";
import { ComposeWindow } from "../../compose/ComposeWindow";
import type { ShellStore } from "./store";
import "./shell.css";

// ShellBody binds the shell store to the chrome (014, SPEC §15.1/§15.2). It
// starts the store on mount and disposes it on unmount, renders the top bar and
// navigation once, and lets the list area react to the store's signals.
export interface ShellBodyProps {
  readonly store: ShellStore;
  readonly session: SessionResponse;
  readonly api: ApiClient;
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
}

export function ShellBody({ store, session, api, clock, locale, timeZone }: ShellBodyProps): JSX.Element {
  useEffect(() => {
    void store.start();
    return () => store.dispose();
  }, [store]);

  const sync = store.syncProgress.value;

  return (
    <div class="shell">
      <TopBar store={store} session={session} clock={clock} />
      <div class="shell__body">
        <Navigation store={store} />
        <main class="shell__main" aria-label={strings.shell.listLabel}>
          <MessageList store={store} clock={clock} locale={locale} timeZone={timeZone} />
        </main>
      </div>
      {sync !== null ? (
        <p class="shell__sync" role="status" aria-live="polite">
          {strings.shell.syncingProgress.replace("{done}", String(sync.done)).replace("{total}", String(sync.total))}
        </p>
      ) : null}
      {store.compose.value !== null ? (
        <ComposeWindow store={store.compose.value} api={api} clock={clock} onDiscard={() => store.closeCompose()} />
      ) : null}
      <ToastHost store={store} />
    </div>
  );
}
