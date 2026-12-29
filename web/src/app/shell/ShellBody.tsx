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
import { CacheStatusScreen } from "../status/CacheStatusScreen";
import { useShortcuts } from "../keyboard/useShortcuts";
import { HelpDialog } from "../keyboard/HelpDialog";
import { FolderPicker } from "../keyboard/FolderPicker";
import type { ShellStore } from "./store";
import "./shell.css";

// ShellBody binds the shell store to the chrome (014, SPEC §15.1/§15.2). It
// starts the store on mount and disposes it on unmount, renders the top bar and
// navigation once, and lets the main area react to the store's signals. The
// settings route swaps the list for the settings screen (031); theme and density
// apply through data attributes on the shell root. The one keyboard seam (032)
// is mounted here, with its help dialog and folder picker.
export interface ShellBodyProps {
  readonly store: ShellStore;
  readonly session: SessionResponse;
  readonly api: ApiClient;
  readonly clock: Clock;
  readonly locale: string;
  readonly timeZone: string;
  /** onThemeChange reports a live settings theme change to the app root (033). */
  readonly onThemeChange?: (theme: "system" | "light" | "dark") => void;
}

export function ShellBody({ store, session, api, clock, locale, timeZone, onThemeChange }: ShellBodyProps): JSX.Element {
  useEffect(() => {
    void store.start();
    return () => store.dispose();
  }, [store]);

  // The single `keydown` seam for every shortcut in SPEC §15.6 (032 plan §1).
  useShortcuts(store);

  const route = store.route.value;
  const currentSession = store.session.value ?? session;
  const settings = currentSession.settings;
  const pending = store.pendingPrefix.value;
  const announce = store.announce.value;
  const narrow = store.narrow.value;

  // The app root is the single document-theme owner (033 B3). A Settings save
  // changes the live session theme, so report it up rather than applying a
  // second, racing root owner here (033, SPEC §15.7, plan §3.1).
  useEffect(() => {
    onThemeChange?.(settings.theme);
  }, [onThemeChange, settings.theme]);

  return (
    <div class="shell" data-theme={settings.theme} data-density={settings.density} data-narrow={narrow ? "true" : undefined}>
      <a class="skip-link" href="#velo-main">
        {strings.shell.skipToContent}
      </a>
      <TopBar store={store} session={currentSession} clock={clock} locale={locale} />
      {pending !== null ? (
        <p class="shell__pending" role="status" aria-live="polite">
          {strings.keyboard.pendingPrefix}
        </p>
      ) : null}
      {/* A view change is announced politely, so a screen-reader user follows
          navigation without the title or a toast (033, SPEC §15.8). It is a bare
          `aria-live` region (not `role="status"`) so it never competes with the
          list's own status notices for the single status role. Kept mounted so
          the announcement fires on change. */}
      <p class="visually-hidden" aria-live="polite" aria-atomic="true" data-announce="view">
        {announce ?? ""}
      </p>
      <div class="shell__body">
        <Navigation store={store} />
        <main
          id="velo-main"
          class="shell__main"
          tabIndex={-1}
          aria-label={
            route.view === "settings" ? strings.settings.title
              : route.view === "status" ? strings.status.title
                : strings.shell.listLabel
          }
        >
          {route.view === "settings" ? (
            <SettingsScreen store={store} session={currentSession} api={api} />
          ) : route.view === "status" ? (
            <CacheStatusScreen store={store} api={api} locale={locale} timeZone={timeZone} />
          ) : (
            <MessageList store={store} clock={clock} locale={locale} timeZone={timeZone} />
          )}
        </main>
      </div>
      {/* Only open windows take a dock slot: a closed entry left in the
          collection (sent or dismissed without removal) must not push the
          remaining windows left and leave a hole (038 review B2). */}
      {store.composeWindows.value
        .filter((win) => win.open.value)
        .map((win, index) => (
          <ComposeWindow
            key={win.draftKey}
            store={win}
            api={api}
            clock={clock}
            stackIndex={index}
            onDiscard={() => store.closeCompose(win.draftKey)}
          />
        ))}
      {store.helpOpen.value ? <HelpDialog onClose={() => store.closeHelp()} /> : null}
      {store.pickerOpen.value ? <FolderPicker store={store} onClose={() => store.closePicker()} /> : null}
      <ToastHost store={store} />
    </div>
  );
}
