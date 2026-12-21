// The one module that formats dates and counts for the list (014, SPEC §15.3,
// TESTING §3.1/§5.1). It takes the clock, the locale and the time zone as
// explicit inputs, so a test passes `en-US`/`UTC` and never depends on the
// machine's TZ or language.
//
// Gmail's rule (SPEC §15.3): a time today ("2:14 PM"), "Mar 4" this year, and
// "3/4/25" before.

/** FormatInputs are the injected time/format dependencies. */
export interface FormatInputs {
  readonly now: Date;
  readonly locale: string;
  readonly timeZone: string;
}

/** sameDay reports whether two instants fall on the same calendar day. */
function sameDay(a: Date, b: Date, locale: string, timeZone: string): boolean {
  const fmt = new Intl.DateTimeFormat(locale, { timeZone, year: "numeric", month: "numeric", day: "numeric" });

  return fmt.format(a) === fmt.format(b);
}

/** sameYear reports whether two instants fall in the same calendar year. */
function sameYear(a: Date, b: Date, locale: string, timeZone: string): boolean {
  const fmt = new Intl.DateTimeFormat(locale, { timeZone, year: "numeric" });

  return fmt.format(a) === fmt.format(b);
}

/**
 * formatListDate renders a message date Gmail-style: the time when it is today,
 * "Mar 4" this year, and "3/4/25" before. An invalid date renders as empty.
 */
export function formatListDate(isoDate: string, inputs: FormatInputs): string {
  const date = new Date(isoDate);
  if (Number.isNaN(date.getTime())) {
    return "";
  }

  const { now, locale, timeZone } = inputs;

  if (sameDay(date, now, locale, timeZone)) {
    return new Intl.DateTimeFormat(locale, { timeZone, hour: "numeric", minute: "2-digit" }).format(date);
  }

  if (sameYear(date, now, locale, timeZone)) {
    return new Intl.DateTimeFormat(locale, { timeZone, month: "short", day: "numeric" }).format(date);
  }

  return new Intl.DateTimeFormat(locale, {
    timeZone,
    year: "2-digit",
    month: "numeric",
    day: "numeric",
  }).format(date);
}

/**
 * formatCount renders an integer with the locale's grouping (e.g. 2,345), for
 * the pagination range and the navigation counts.
 */
export function formatCount(n: number, locale: string): string {
  return new Intl.NumberFormat(locale).format(n);
}

/**
 * formatFullDate renders a message date in full, with the weekday and the time
 * ("Monday, March 4, 2024 at 2:14 PM"), for the printed header block (velo-92s),
 * where a relative "Mar 4" would not make sense on paper. An invalid date
 * renders as empty.
 */
export function formatFullDate(isoDate: string, inputs: { readonly locale: string; readonly timeZone: string }): string {
  const date = new Date(isoDate);
  if (Number.isNaN(date.getTime())) {
    return "";
  }

  return new Intl.DateTimeFormat(inputs.locale, {
    timeZone: inputs.timeZone,
    dateStyle: "full",
    timeStyle: "short",
  }).format(date);
}
