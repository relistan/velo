import type { JSX } from "preact";
import type { SessionResponse } from "../api/types";
import type { Clock } from "../clock";
import { strings } from "../strings";
import { SearchBar } from "./SearchBar";
import type { ShellStore } from "./store";

// The top bar (014, SPEC §15.9, plan §1). It carries the menu button (a working
// nav show/hide), the wordmark, the search field (030) and the account name;
// help with 032, and settings/sign-out with 031. No dead control is shown
// before its item gives it behaviour.
export function TopBar({
  store,
  session,
  clock,
}: {
  readonly store: ShellStore;
  readonly session: SessionResponse;
  readonly clock: Clock;
}): JSX.Element {
  return (
    <header class="topbar">
      <button
        type="button"
        class="topbar__menu"
        aria-label={strings.shell.menuButton}
        aria-expanded={!store.navCollapsed.value}
        aria-controls="velo-nav"
        onClick={() => store.toggleNav()}
      >
        <span aria-hidden="true">≡</span>
      </button>
      <span class="topbar__wordmark">{strings.appName}</span>
      <SearchBar store={store} clock={clock} />
      <span class="topbar__account" title={session.user.username}>
        {session.user.username}
      </span>
    </header>
  );
}
