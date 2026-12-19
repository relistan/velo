import type { JSX } from "preact";
import { Icon } from "../../design/IconSprite";
import { useEffect, useRef, useState } from "preact/hooks";
import type { Clock } from "../clock";
import { formatRoute } from "../router/routes";
import { normalizeSearchText } from "../search/query";
import { strings } from "../strings";
import { SearchForm } from "./SearchForm";
import type { ShellStore } from "./store";

// The top-bar search (030, SPEC §11.2, §11.3). The field is a labelled
// `searchbox` in a search form; Enter (or a form submit) trims what was typed
// and navigates to `/search/<query>`, and a blank or whitespace-only submit goes
// nowhere. The field's text is the route's query unless the user has typed in
// this bar since the last navigation: any route change (a submit, Back/forward,
// another view) clears the local edit, so `/search/<q>` stays the single source
// (030 plan §3 decision 1). The Advanced toggle expands the form that builds
// Gmail syntax into the field (SPEC §11.3, P5).
export function SearchBar({ store, clock }: { readonly store: ShellStore; readonly clock: Clock }): JSX.Element {
  const route = store.route.value;
  const routeQuery = route.view === "search" ? (route.query ?? "") : "";

  // An edit is local until a navigation happens; any route change (a submit,
  // Back/forward, another view) clears it, so the route's query always wins and
  // `/search/<q>` stays the single source (030 plan §3 decision 1).
  const routeAnchor = formatRoute(route);
  const [typed, setTyped] = useState<string | null>(null);
  const [expanded, setExpanded] = useState(false);
  const inputRef = useRef<HTMLInputElement | null>(null);
  const text = typed ?? routeQuery;

  useEffect(() => {
    setTyped(null);
  }, [routeAnchor]);

  // `/` focuses this field (032, SPEC §15.6). The shell asks by focus request so
  // the search text is the single source and the field's own state is untouched.
  const focusRequest = store.focusRequest.value;
  useEffect(() => {
    if (focusRequest !== null && focusRequest.target.kind === "search") {
      inputRef.current?.focus();
    }
  }, [focusRequest]);

  const submit = (value: string): void => {
    const query = normalizeSearchText(value);
    if (query === null) {
      return;
    }

    // A submitted edit is consumed: the route now carries the query, so the
    // field must follow the route (not resurrect the typed text on Back).
    setTyped(null);
    void store.showRoute({ view: "search", query, page: 1 });
  };

  return (
    <form
      class="searchbar"
      role="search"
      aria-label={strings.search.formLabel}
      onSubmit={(e) => {
        e.preventDefault();
        submit(text);
      }}
    >
      <span class="searchbar__glyph" aria-hidden="true">
        <Icon name="search" />
      </span>
      <input
        ref={inputRef}
        type="search"
        class="searchbar__input"
        aria-label={strings.search.label}
        placeholder={strings.search.label}
        value={text}
        onInput={(e) => setTyped((e.target as HTMLInputElement).value)}
      />
      <button
        type="button"
        class="searchbar__toggle"
        aria-label={strings.search.advancedToggle}
        aria-expanded={expanded}
        onClick={() => setExpanded(!expanded)}
      >
        <Icon name="caret" />
      </button>
      {expanded ? (
        <SearchForm
          folders={store.folders.value?.folders ?? []}
          clock={clock}
          onSearch={(query) => {
            setExpanded(false);
            submit(query);
          }}
        />
      ) : null}
    </form>
  );
}
