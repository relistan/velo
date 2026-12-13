import type { JSX } from "preact";
import { formatCount } from "../format";
import type { PageRange } from "../list/pageRange";
import { strings } from "../strings";
import type { ShellStore } from "./store";

// The pagination control (014, SPEC §15.2, plan §3). The range label and the
// ‹ › disabled states derive from the pure pageRange helper; navigating pushes
// the canonical route, which the store renders from its cache or the API.
export function Pagination({
  store,
  range,
  locale,
}: {
  readonly store: ShellStore;
  readonly range: PageRange;
  readonly locale: string;
}): JSX.Element {
  const route = store.route.value;

  const go = (page: number): void => {
    void store.showRoute({ ...route, page });
  };

  return (
    <div class="pagination">
      <span class="pagination__range">
        {range.empty || range.from === 0
          ? `0 ${strings.shell.of} ${formatCount(range.total, locale)}`
          : `${formatCount(range.from, locale)}${strings.shell.rangeDash}${formatCount(range.to, locale)} ${
              strings.shell.of
            } ${formatCount(range.total, locale)}`}
      </span>
      <button
        type="button"
        class="pagination__prev"
        aria-label={strings.shell.prevPage}
        disabled={!range.hasPrev}
        onClick={() => go(route.page - 1)}
      >
        <span aria-hidden="true">‹</span>
      </button>
      <button
        type="button"
        class="pagination__next"
        aria-label={strings.shell.nextPage}
        disabled={!range.hasNext}
        onClick={() => go(route.page + 1)}
      >
        <span aria-hidden="true">›</span>
      </button>
    </div>
  );
}
