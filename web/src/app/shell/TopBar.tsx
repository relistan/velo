import type { JSX } from "preact";
import { Icon } from "../../design/IconSprite";
import { useState } from "preact/hooks";
import type { SessionResponse } from "../api/types";
import type { Clock } from "../clock";
import { strings } from "../strings";
import { SearchBar } from "./SearchBar";
import { ariaKeyshortcuts, shortcutTooltip } from "../keyboard/keymap";
import type { ShellStore } from "./store";

// The top bar (014, SPEC §15.9, plan §1). It carries the menu button (a working
// nav show/hide), the wordmark, the search field (030), a help button that opens
// the shortcut dialog (032), a settings gear and an account menu with Sign out
// (031, SPEC §15.2). No dead control is shown before its item gives it behaviour.
export function TopBar({
  store,
  session,
  clock,
}: {
  readonly store: ShellStore;
  readonly session: SessionResponse;
  readonly clock: Clock;
}): JSX.Element {
  const [menuOpen, setMenuOpen] = useState(false);
  // The menu button reports whether the fuller navigation shape (labels and
  // folders) is shown: in the rail band that is only true once expanded, and
  // below 768 px it follows the drawer (033, SPEC §15.9).
  const navExpanded = store.navExpanded.value;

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
      <button
        type="button"
        class="topbar__settings"
        aria-label={strings.settings.title}
        onClick={() => void store.showRoute({ view: "settings", tab: "general", page: 1 })}
      >
        <Icon name="settings" />
      </button>
      <div class="topbar__account">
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
