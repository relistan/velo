import type { JSX } from "preact";
import { Icon } from "../../design/IconSprite";
import { useState } from "preact/hooks";
import type { SessionResponse } from "../api/types";
import type { Clock } from "../clock";
import { formatCount } from "../format";
import { strings } from "../strings";
import { SearchBar } from "./SearchBar";
import { ariaKeyshortcuts, shortcutTooltip } from "../keyboard/keymap";
import type { ShellStore } from "./store";

// The top bar (014, SPEC §15.9, plan §1). It carries the menu button (a working
// nav show/hide), the wordmark, the search field (030), a help button that opens
// the shortcut dialog (032), a cache status button, a settings gear and an account menu with Sign out
// (031, SPEC §15.2). No dead control is shown before its item gives it behaviour.
export function TopBar({
  store,
  session,
  clock,
  locale,
}: {
  readonly store: ShellStore;
  readonly session: SessionResponse;
  readonly clock: Clock;
  readonly locale: string;
}): JSX.Element {
  const [menuOpen, setMenuOpen] = useState(false);
  // The menu button reports whether the fuller navigation shape (labels and
  // folders) is shown: in the rail band that is only true once expanded, and
  // below 768 px it follows the drawer (033, SPEC §15.9).
  const navExpanded = store.navExpanded.value;
  const sync = store.syncProgress.value;
  const connection = store.connection.value;
  const connectionLabel = strings.shell.connection[connection];

  // The first-sync status lives in the top bar so it never pushes the list or
  // the sheet (velo-r7h). It is a polite status region with clear wording, and
  // it disappears entirely when nothing is syncing.
  const syncLabel = sync === null
    ? ""
    : (sync.folder !== undefined && sync.folder !== ""
      ? strings.shell.syncingProgress
      : strings.shell.syncingGeneric)
      .replace("{folder}", sync.folder ?? "")
      .replace("{done}", formatCount(sync.done, locale))
      .replace("{total}", formatCount(sync.total, locale));
  const syncPercent = sync !== null && sync.total > 0
    ? Math.min(100, Math.max(0, Math.round((sync.done / sync.total) * 100)))
    : 0;

  return (
    <header class="topbar">
      <div class="topbar__brand">
        <button
          type="button"
          class="topbar__menu"
          aria-label={strings.shell.menuButton}
          aria-expanded={navExpanded}
          aria-controls="velo-nav"
          onClick={() => store.toggleNav()}
        >
          <Icon name="menu" />
        </button>
        <span class="topbar__wordmark">{strings.appName}</span>
      </div>
      <SearchBar store={store} clock={clock} />
      <button
        type="button"
        class="topbar__help"
        aria-label={shortcutTooltip(strings.keyboard.helpButton, "help")}
        aria-keyshortcuts={ariaKeyshortcuts("help")}
        title={shortcutTooltip(strings.keyboard.helpButton, "help")}
        onClick={() => store.openHelp()}
      >
        <Icon name="help" />
      </button>
      {/* A phone has no room for another button beside the search field, so the
          account menu carries this one there. */}
      {store.narrow.value ? null : (
        <button
          type="button"
          class="topbar__status"
          aria-label={strings.status.title}
          title={strings.status.title}
          onClick={() => void store.showRoute({ view: "status", page: 1 })}
        >
          <Icon name="chart" />
        </button>
      )}
      <button
        type="button"
        class="topbar__settings"
        aria-label={strings.settings.title}
        onClick={() => void store.showRoute({ view: "settings", tab: "general", page: 1 })}
      >
        <Icon name="settings" />
      </button>
      {sync !== null ? (
        <div class="topbar__sync" role="status" aria-live="polite" title={syncLabel}>
          <span class="topbar__sync-text">{syncLabel}</span>
          <span class="topbar__sync-track" aria-hidden="true">
            <span class="topbar__sync-fill" style={{ width: `${syncPercent}%` }} />
          </span>
        </div>
      ) : null}
      <div class="topbar__account">
        <span
          class="topbar__connection"
          data-state={connection}
          role="img"
          aria-label={connectionLabel}
          title={connectionLabel}
        />
        <button
          type="button"
          class="topbar__account-button"
          aria-haspopup="menu"
          aria-expanded={menuOpen}
          title={session.user.username}
          onClick={() => setMenuOpen((open) => !open)}
        >
          {session.user.username}
        </button>
        {menuOpen ? (
          <div class="topbar__menu-list" role="menu">
            {store.narrow.value ? (
              <button
                type="button"
                role="menuitem"
                class="topbar__menu-item"
                onClick={() => {
                  setMenuOpen(false);
                  void store.showRoute({ view: "status", page: 1 });
                }}
              >
                {strings.status.title}
              </button>
            ) : null}
            <button
              type="button"
              role="menuitem"
              class="topbar__menu-item"
              onClick={() => {
                setMenuOpen(false);
                void store.showRoute({ view: "settings", tab: "general", page: 1 });
              }}
            >
              {strings.settings.title}
            </button>
            <button
              type="button"
              role="menuitem"
              class="topbar__menu-item"
              onClick={() => {
                setMenuOpen(false);
                void store.signOut(false);
              }}
            >
              {strings.settings.signOutHeading}
            </button>
          </div>
        ) : null}
      </div>
    </header>
  );
}
