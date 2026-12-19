import type { JSX } from "preact";
import { useState } from "preact/hooks";
import type { FolderSummary } from "../api/types";
import type { Clock } from "../clock";
import {
  buildSearchQuery,
  datePresets,
  emptySearchForm,
  searchRoles,
  type SearchForm as SearchFormState,
  type SizeOp,
  type SizeUnit,
} from "../search/query";
import { strings } from "../strings";

// The Advanced search form (030, SPEC §11.3): the dropdown under the search bar
// that builds Gmail syntax from its fields and hands the query back, so users
// learn the operators by using it (P5). It emits only what `internal/search`
// parses (plan §3 decision 6); the date presets resolve against the injected
// clock, never `Date.now` (TESTING §12.5).
export interface SearchFormProps {
  readonly folders: readonly FolderSummary[];
  readonly clock: Clock;
  /** onSearch receives the built query and closes the dropdown. */
  readonly onSearch: (query: string) => void;
}

export function SearchForm({ folders, clock, onSearch }: SearchFormProps): JSX.Element {
  const [form, setForm] = useState<SearchFormState>(emptySearchForm);

  const update = <K extends keyof SearchFormState>(key: K, value: SearchFormState[K]): void =>
    setForm((prev) => ({ ...prev, [key]: value }));

  const built = buildSearchQuery(form, { now: clock.now() });

  return (
    <fieldset class="searchform" aria-label={strings.search.formLegend}>
      <legend class="visually-hidden">{strings.search.formLegend}</legend>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.from}</span>
        <input
          type="text"
          class="searchform__field"
          value={form.from}
          onInput={(e) => update("from", (e.target as HTMLInputElement).value)}
        />
      </label>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.to}</span>
        <input
          type="text"
          class="searchform__field"
          value={form.to}
          onInput={(e) => update("to", (e.target as HTMLInputElement).value)}
        />
      </label>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.subject}</span>
        <input
          type="text"
          class="searchform__field"
          value={form.subject}
          onInput={(e) => update("subject", (e.target as HTMLInputElement).value)}
        />
      </label>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.hasWords}</span>
        <input
          type="text"
          class="searchform__field"
          value={form.hasWords}
          onInput={(e) => update("hasWords", (e.target as HTMLInputElement).value)}
        />
      </label>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.doesntHave}</span>
        <input
          type="text"
          class="searchform__field"
          value={form.doesntHave}
          onInput={(e) => update("doesntHave", (e.target as HTMLInputElement).value)}
        />
      </label>

      <div class="searchform__row">
        <span class="searchform__label">{strings.search.size}</span>
        <select
          class="searchform__select"
          aria-label={`${strings.search.size} ${strings.search.sizeOpLabel}`}
          value={form.sizeOp}
          onChange={(e) => update("sizeOp", (e.target as HTMLSelectElement).value as "" | SizeOp)}
        >
          <option value="">{strings.search.sizeAny}</option>
          <option value="larger">{strings.search.sizeLarger}</option>
          <option value="smaller">{strings.search.sizeSmaller}</option>
        </select>
        <input
          type="text"
          inputMode="numeric"
          class="searchform__field searchform__amount"
          aria-label={strings.search.sizeAmount}
          value={form.sizeAmount}
          onInput={(e) => update("sizeAmount", (e.target as HTMLInputElement).value)}
        />
        <select
          class="searchform__select"
          aria-label={strings.search.sizeUnit}
          value={form.sizeUnit}
          onChange={(e) => update("sizeUnit", (e.target as HTMLSelectElement).value as SizeUnit)}
        >
          <option value="bytes">{strings.search.units.bytes}</option>
          <option value="KB">{strings.search.units.KB}</option>
          <option value="MB">{strings.search.units.MB}</option>
        </select>
      </div>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.dateWithin}</span>
        <select
          class="searchform__select"
          value={form.dateWithin}
          onChange={(e) => update("dateWithin", (e.target as HTMLSelectElement).value as SearchFormState["dateWithin"])}
        >
          <option value="">{strings.search.dateAny}</option>
          {datePresets.map((preset) => (
            <option key={preset} value={preset}>
              {strings.search.dates[preset]}
            </option>
          ))}
        </select>
      </label>

      <label class="searchform__row">
        <span class="searchform__label">{strings.search.searchIn}</span>
        <select
          class="searchform__select"
          value={form.searchIn}
          onChange={(e) => update("searchIn", (e.target as HTMLSelectElement).value)}
        >
          <option value="">{strings.search.searchInAll}</option>
          {searchRoles.map((role) => (
            <option key={role} value={role}>
              {strings.shell.views[role]}
            </option>
          ))}
          {folders.map((folder) => (
            <option key={folder.id} value={folder.name}>
              {folder.name}
            </option>
          ))}
        </select>
      </label>

      <label class="searchform__row searchform__check">
        <input
          type="checkbox"
          checked={form.hasAttachment}
          onChange={(e) => update("hasAttachment", (e.target as HTMLInputElement).checked)}
        />
        <span class="searchform__label">{strings.search.hasAttachment}</span>
      </label>

      <button
        type="button"
        class="searchform__submit"
        disabled={built === ""}
        onClick={() => onSearch(built)}
      >
        {strings.search.submit}
      </button>
    </fieldset>
  );
}
