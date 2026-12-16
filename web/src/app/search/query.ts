// The advanced-search form model and the one place it becomes Gmail syntax
// (030, SPEC §11.3, plan §2). The form is a set of plain strings, so a
// controlled input binds to it directly and a test can assert the emitted query
// string without rendering anything.
//
// It emits only what `internal/search` parses (029, SPEC §11.1): an unknown
// operator or a malformed value would silently become a text term, so the
// builder never invents syntax. The trim/blank rule lives here too, so the
// search bar and the form agree on what "nothing to search for" means.

/** A "Date within" preset key; "" is any time. */
export type DatePreset = "1d" | "3d" | "1w" | "2w" | "1m" | "3m" | "6m" | "1y";

/** The date presets, in the order the form offers them. */
export const datePresets: readonly DatePreset[] = ["1d", "3d", "1w", "2w", "1m", "3m", "6m", "1y"];

/** daysForPreset is how far back each preset reaches (month = 30, year = 365). */
const daysForPreset: Record<DatePreset, number> = {
  "1d": 1,
  "3d": 3,
  "1w": 7,
  "2w": 14,
  "1m": 30,
  "3m": 90,
  "6m": 180,
  "1y": 365,
};

/** The role names "Search in" offers besides All Mail and the user's folders. */
export type SearchRole = "inbox" | "sent" | "drafts" | "spam" | "trash";

/** The roles "Search in" offers, in order. */
export const searchRoles: readonly SearchRole[] = ["inbox", "sent", "drafts", "spam", "trash"];

/** The size units the form offers; "bytes" has no suffix. */
export type SizeUnit = "bytes" | "KB" | "MB";

/** The size comparison the form offers. */
export type SizeOp = "larger" | "smaller";

/** SearchForm is the advanced-search form's values, all plain strings. */
export interface SearchForm {
  readonly from: string;
  readonly to: string;
  readonly subject: string;
  readonly hasWords: string;
  readonly doesntHave: string;
  /** "" means no size filter. */
  readonly sizeOp: "" | SizeOp;
  readonly sizeAmount: string;
  readonly sizeUnit: SizeUnit;
  /** "" means any time. */
  readonly dateWithin: "" | DatePreset;
  /** "" means all mail; a role name; or a folder name (emitted as `label:`). */
  readonly searchIn: string;
  readonly hasAttachment: boolean;
}

/** emptySearchForm is the form before the user touches it. */
export const emptySearchForm: SearchForm = {
  from: "",
  to: "",
  subject: "",
  hasWords: "",
  doesntHave: "",
  sizeOp: "",
  sizeAmount: "",
  sizeUnit: "MB",
  dateWithin: "",
  searchIn: "",
  hasAttachment: false,
};

/**
 * normalizeSearchText trims a search string and returns null when nothing is
 * left. The API refuses a blank `q` but accepts a whitespace-only one, so the
 * trim is the SPA's job (029 handoff, plan §1).
 */
export function normalizeSearchText(text: string): string | null {
  const trimmed = text.trim();

  return trimmed === "" ? null : trimmed;
}

/**
 * quoteValue renders one operator value: bare when the lexer would read it back
 * unchanged, and as a quoted phrase otherwise. A doubled inner quote is a
 * literal quote, exactly as the parser's readQuoted expects.
 */
export function quoteValue(value: string): string {
  const needsQuote =
    value === "" ||
    value === "OR" ||
    value.startsWith("-") ||
    [...value].some((ch) => ch === '"' || ch === "(" || ch === ")" || /\s/.test(ch));

  return needsQuote ? `"${value.replaceAll('"', '""')}"` : value;
}

/** isSearchRole reports whether a "Search in" value names a role. */
export function isSearchRole(value: string): value is SearchRole {
  return (searchRoles as readonly string[]).includes(value);
}

/** utcDay renders a Date's UTC calendar day as `YYYY/MM/DD`, the `after:` form. */
function utcDay(d: Date): string {
  const year = d.getUTCFullYear();
  const month = String(d.getUTCMonth() + 1).padStart(2, "0");
  const day = String(d.getUTCDate()).padStart(2, "0");

  return `${year}/${month}/${day}`;
}

/** sizeSuffix maps a unit to the operator suffix the parser accepts. */
function sizeSuffix(unit: SizeUnit): string {
  switch (unit) {
    case "KB":
      return "K";
    case "MB":
      return "M";
    case "bytes":
      return "";
  }
}

/**
 * buildSearchQuery turns the form into one Gmail-syntax string. An untouched
 * form yields "", which the bar refuses to submit (plan §6). A date preset is
 * resolved against the injected clock into an absolute `after:` day, so the
 * emitted query never depends on when it is later parsed (plan §3 decision 6).
 */
export function buildSearchQuery(form: SearchForm, opts: { readonly now: Date }): string {
  const parts: string[] = [];

  if (form.from.trim() !== "") {
    parts.push(`from:${quoteValue(form.from.trim())}`);
  }

  if (form.to.trim() !== "") {
    parts.push(`to:${quoteValue(form.to.trim())}`);
  }

  if (form.subject.trim() !== "") {
    parts.push(`subject:${quoteValue(form.subject.trim())}`);
  }

  // "Has the words" is free text: the user may type operators there on purpose,
  // which is how the form teaches the syntax (SPEC §11.3, P5).
  if (form.hasWords.trim() !== "") {
    parts.push(form.hasWords.trim());
  }

  // "Doesn't have" excludes each word, so several words each get their own
  // negation (implicit AND excludes both).
  if (form.doesntHave.trim() !== "") {
    for (const term of form.doesntHave.trim().split(/\s+/)) {
      parts.push(`-${quoteValue(term)}`);
    }
  }

  const amount = form.sizeAmount.trim();
  if (form.sizeOp !== "" && /^\d+$/.test(amount) && Number(amount) > 0) {
    parts.push(`${form.sizeOp}:${amount}${sizeSuffix(form.sizeUnit)}`);
  }

  if (form.dateWithin !== "") {
    const cutoff = new Date(opts.now.getTime() - daysForPreset[form.dateWithin] * 24 * 60 * 60 * 1000);
    parts.push(`after:${utcDay(cutoff)}`);
  }

  if (form.searchIn !== "") {
    parts.push(isSearchRole(form.searchIn) ? `in:${form.searchIn}` : `label:${quoteValue(form.searchIn)}`);
  }

  if (form.hasAttachment) {
    parts.push("has:attachment");
  }

  return parts.join(" ");
}
