import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import type { ApiClient, ApiError, Contact, DraftAddress } from "../app/api/types";
import type { Clock } from "../app/clock";
import { strings } from "../app/strings";
import { avatarFor } from "../app/list/avatar";
import type { RecipientField } from "./state";

// A recipient row: chips plus a combobox that queries GET /api/contacts?q= (026,
// SPEC §12.5, §15.5). Queries are debounced through the injected Clock and a
// later response never overwrites a newer one, so fast typing and a slow reply
// stay consistent (plan §3). The dropdown is keyboard-selectable and accessible
// (combobox/listbox roles), found by label in tests.

/** autocompleteDelay is the debounce before a contacts query fires. */
export const autocompleteDelay = 200;

/** RecipientRowProps are one recipient row's inputs. */
export interface RecipientRowProps {
  readonly label: string;
  readonly field: RecipientField;
  readonly recipients: readonly DraftAddress[];
  readonly api: ApiClient;
  readonly clock: Clock;
  readonly onAdd: (field: RecipientField, raw: string) => boolean;
  readonly onRemove: (field: RecipientField, addr: string) => void;
  /** onInvalid marks a rejected address inline (invalid before sending). */
  readonly onInvalid?: (field: RecipientField) => void;
  /** trailing renders after the field (the To row's Cc/Bcc reveal buttons). */
  readonly trailing?: JSX.Element | null;
}

/** RecipientRow renders chips and a debounced autocomplete combobox. */
export function RecipientRow(props: RecipientRowProps): JSX.Element {
  const { label, field, recipients, api, clock, onAdd, onRemove, onInvalid, trailing } = props;
  const [text, setText] = useState("");
  const [suggestions, setSuggestions] = useState<Contact[]>([]);
  const [active, setActive] = useState(-1);
  const [open, setOpen] = useState(false);

  // A per-query sequence; a stale response (a newer query has fired) is dropped.
  const seqRef = useRef(0);
  const timerRef = useRef<number | null>(null);

  useEffect(() => () => {
    if (timerRef.current !== null) {
      clock.clearTimeout(timerRef.current);
    }
  }, [clock]);

  const query = (q: string): void => {
    const seq = ++seqRef.current;

    void api.contacts(q).then(
      (res) => {
        if (seq !== seqRef.current) {
          return;
        }

        setSuggestions(res.contacts);
        setActive(res.contacts.length > 0 ? 0 : -1);
        setOpen(res.contacts.length > 0);
      },
      (err: unknown) => {
        if (seq !== seqRef.current) {
          return;
        }

        const apiErr = err as Partial<ApiError>;
        // A 503 syncing just means no autocomplete yet; a 401 is handled by the
        // shell's signed-out collapse. Neither is shown as an error here.
        if (apiErr.status === 401 || apiErr.status === 503) {
          return;
        }

        setSuggestions([]);
        setOpen(false);
      },
    );
  };

  const onChange = (value: string): void => {
    setText(value);

    if (timerRef.current !== null) {
      clock.clearTimeout(timerRef.current);
    }

    const q = value.trim();
    if (q === "") {
      seqRef.current++;
      setSuggestions([]);
      setOpen(false);
      return;
    }

    timerRef.current = clock.setTimeout(() => query(q), autocompleteDelay);
  };

  const commit = (raw: string): void => {
    if (!onAdd(field, raw)) {
      onInvalid?.(field);
      return;
    }

    setText("");
    setSuggestions([]);
    setOpen(false);
    setActive(-1);
  };

  const onKeyDown = (ev: KeyboardEvent): void => {
    const key = (ev as KeyboardEvent).key;
    // The DOM is the input's truth: a fast fill (autofill, paste, a programmatic
    // test) can deliver Enter before Preact has committed the onInput state, so
    // committing the closure's `text` would drop the address the person sees.
    const typed = (ev.currentTarget as HTMLInputElement).value.trim();

    if (key === "ArrowDown" && open) {
      ev.preventDefault();
      setActive((i) => Math.min(i + 1, suggestions.length - 1));
      return;
    }

    if (key === "ArrowUp" && open) {
      ev.preventDefault();
      setActive((i) => Math.max(i - 1, 0));
      return;
    }

    if (key === "Enter") {
      ev.preventDefault();
      if (open && active >= 0 && suggestions[active] !== undefined) {
        const pick = suggestions[active]!;
        commit(pick.name === "" ? pick.addr : `${pick.name} <${pick.addr}>`);
      } else {
        commit(typed);
      }
      return;
    }

    if (key === "," || key === ";" || key === "Tab") {
      if (typed !== "") {
        ev.preventDefault();
        commit(typed);
      }
      return;
    }

    if (key === "Escape") {
      setOpen(false);
    }
  };

  return (
    <div class="recipient-row">
      <label class="recipient-row__label" for={`recipient-${field}`}>
        {label}
      </label>
      <div class="recipient-row__field">
        {recipients.map((r) => (
          <RecipientChip key={r.addr} name={r.name} addr={r.addr} onRemove={() => onRemove(field, r.addr)} />
        ))}
        <input
          id={`recipient-${field}`}
          class="recipient-row__input"
          type="text"
          role="combobox"
          aria-expanded={open}
          aria-controls={`recipient-${field}-listbox`}
          aria-autocomplete="list"
          aria-label={label}
          value={text}
          placeholder={strings.compose.recipientPlaceholder}
          onInput={(ev) => onChange((ev.currentTarget as HTMLInputElement).value)}
          onKeyDown={onKeyDown}
        />
        {open ? (
          <ul id={`recipient-${field}-listbox`} class="recipient-row__list" role="listbox" aria-label={strings.compose.suggestions}>
            {suggestions.map((s, i) => (
              <li
                key={s.addr}
                role="option"
                aria-selected={i === active}
                class={i === active ? "recipient-row__option recipient-row__option--active" : "recipient-row__option"}
                onMouseDown={(ev) => {
                  ev.preventDefault();
                  commit(s.name === "" ? s.addr : `${s.name} <${s.addr}>`);
                }}
              >
                {s.name !== "" ? `${s.name} <${s.addr}>` : s.addr}
              </li>
            ))}
          </ul>
        ) : null}
      </div>
      {trailing ?? null}
    </div>
  );
}

/** RecipientChip is one recipient pill with a decorative initials avatar. */
function RecipientChip(props: {
  readonly name: string;
  readonly addr: string;
  readonly onRemove: () => void;
}): JSX.Element {
  const { name, addr, onRemove } = props;
  const label = name !== "" ? name : addr;
  const avatar = avatarFor(name, addr);

  return (
    <span class="recipient-chip">
      <span class={`avatar avatar--xs av-${avatar.tone}`} aria-hidden="true">
        {avatar.initials}
      </span>
      <span class="recipient-chip__text">{label}</span>
      <button
        type="button"
        class="recipient-chip__remove"
        aria-label={strings.compose.recipientRemove.replace("{name}", label)}
        onClick={onRemove}
      >
        ×
      </button>
    </span>
  );
}
