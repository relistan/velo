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
import { SettingsScreen } from "../settings/SettingsScreen";
import type { ShellStore } from "./store";
import "./shell.css";

// ShellBody binds the shell store to the chrome (014, SPEC §15.1/§15.2). It
// starts the store on mount and disposes it on unmount, renders the top bar and
// navigation once, and lets the main area react to the store's signals. The
// settings route swaps the list for the settings screen (031); theme and density
// apply through data attributes on the shell root.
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
  const route = store.route.value;
  const currentSession = store.session.value ?? session;
  const settings = currentSession.settings;

  return (
    <div class="shell" data-theme={settings.theme} data-density={settings.density}>
      <TopBar store={store} session={currentSession} clock={clock} />
      <div class="shell__body">
        <Navigation store={store} />
        <main class="shell__main" aria-label={route.view === "settings" ? strings.settings.title : strings.shell.listLabel}>
          {route.view === "settings" ? (
            <SettingsScreen store={store} session={currentSession} api={api} />
          ) : (
            <MessageList store={store} clock={clock} locale={locale} timeZone={timeZone} />
          )}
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
