// The pure route parser and formatter for the SPA shell (014, SPEC §15.2, plan
// §2.3). It covers the whole role-view + folder + page + trailing thread-key
// grammar the later items (conversation 018, search 030, settings 031) plug into.
//
// Total by design: an unknown or malformed path normalises to the inbox, so a
// reload of a stray URL never blanks the app.

/** The role views a message list can show (SPEC §15.2). */
export type RoleView = "inbox" | "starred" | "sent" | "drafts" | "all" | "spam" | "trash";

/**
 * A view is a role view, a named folder, a search (SPEC §15.2) or the settings
 * screen (031). A search carries its Gmail-syntax query in `query`; settings
 * carries its tab in `tab`.
 */
export type ViewName = RoleView | "folder" | "search" | "settings" | "status";

/** isScreenView reports a view that is a shell screen rather than a mail list. */
export function isScreenView(view: ViewName): view is "settings" | "status" {
  return view === "settings" || view === "status";
}

/** The settings tabs (031, SPEC §15.2). */
export type SettingsTab = "general" | "accounts";

/** The settings tabs in order; an unknown tab falls back to the first. */
export const settingsTabs: readonly SettingsTab[] = ["general", "accounts"];

/** isSettingsTab narrows a string to a SettingsTab. */
export function isSettingsTab(value: string): value is SettingsTab {
  return (settingsTabs as readonly string[]).includes(value);
}

/** A parsed route (SPEC §15.2). */
export interface Route {
  readonly view: ViewName;
  /** The full IMAP folder name, present only when view === "folder". */
  readonly folderName?: string;
  /** The search text, present only when view === "search" (030, SPEC §11.2). */
  readonly query?: string;
  /** The settings tab, present only when view === "settings" (031). */
  readonly tab?: SettingsTab;
  /** The 1-based page, defaulting to 1. */
  readonly page: number;
  /** A trailing conversation key, retained for 018/030/031. */
  readonly threadKey?: string;
}

const roleViews: readonly RoleView[] = [
  "inbox",
  "starred",
  "sent",
  "drafts",
  "all",
  "spam",
  "trash",
];

/** inboxRoute is the normalised fallback and the `/` destination. */
export const inboxRoute: Route = { view: "inbox", page: 1 };

/** isRoleView narrows a string to a RoleView. */
export function isRoleView(value: string): value is RoleView {
  return (roleViews as readonly string[]).includes(value);
}

/** decodeSegment decodes one percent-encoded segment, or null on a bad escape. */
function decodeSegment(segment: string): string | null {
  try {
    return decodeURIComponent(segment);
  } catch {
    return null;
  }
}

/** parsePageSegment returns the page number a `p<N>` segment names, else null. */
function parsePageSegment(segment: string): number | null {
  const match = /^p(\d+)$/.exec(segment);
  if (match === null) {
    return null;
  }

  const n = Number(match[1]);
  return Number.isInteger(n) && n >= 1 ? n : null;
}

/**
 * parseRoute turns a path into a Route. `/` and unknown or malformed paths
 * normalise to the inbox; `/folder/<encoded full name>` keeps the name intact
 * (the name is percent-encoded, so its own `/` separators are safe).
 */
export function parseRoute(path: string): Route {
  const withoutQuery = path.split("?")[0] ?? "";
  const segments = withoutQuery.split("/").filter((s) => s !== "");

  if (segments.length === 0) {
    return inboxRoute;
  }

  const head = segments[0] ?? "";
  let view: ViewName;
  let folderName: string | undefined;
  let query: string | undefined;
  let index: number;

  if (head === "folder") {
    const rawName = segments[1];
    if (rawName === undefined) {
      return inboxRoute;
    }

    const name = decodeSegment(rawName);
    if (name === null || name === "") {
      return inboxRoute;
    }

    view = "folder";
    folderName = name;
    index = 2;
  } else if (head === "search") {
    // /search/<encoded query>: the query segment is the decoded search text.
    // An absent, empty or undecodable query is malformed, not an empty search
    // (the API refuses a blank q), so it normalises to the inbox (030, plan §4).
    const rawQuery = segments[1];
    if (rawQuery === undefined) {
      return inboxRoute;
    }

    const text = decodeSegment(rawQuery);
    if (text === null || text.trim() === "") {
      return inboxRoute;
    }

    view = "search";
    query = text;
    index = 2;
  } else if (head === "settings") {
    // /settings/<tab>: an absent or unknown tab falls back to general. A
    // settings path is a shell screen, never normalised to the inbox (031).
    const rawTab = segments[1];
    let tab: SettingsTab = "general";
    if (rawTab !== undefined && isSettingsTab(rawTab)) {
      tab = rawTab;
    }

    view = "settings";
    index = segments[1] !== undefined ? 2 : 1;

    return withSettings({ view, tab, page: 1 }, segments.slice(index));
  } else if (head === "status") {
    return withSettings({ view: "status", page: 1 }, segments.slice(1));
  } else if (isRoleView(head)) {
    view = head;
    index = 1;
  } else {
    // Anything else is not a shell route.
    return inboxRoute;
  }

  const rest = segments.slice(index);
  let page = 1;
  let threadKey: string | undefined;

  if (rest.length > 0) {
    const maybePage = parsePageSegment(rest[0] ?? "");
    if (maybePage !== null) {
      page = maybePage;
      rest.shift();
    }
  }

  if (rest.length > 0) {
    const key = decodeSegment(rest[0] ?? "");
    if (key === null || key === "") {
      return inboxRoute;
    }

    threadKey = key;
    rest.shift();
  }

  // Any further segment is malformed.
  if (rest.length > 0) {
    return inboxRoute;
  }

  return withOptional({ view, page }, folderName, query, threadKey);
}

/** withOptional attaches the optional fields without leaving `undefined` keys. */
function withOptional(
  base: Route,
  folderName: string | undefined,
  query: string | undefined,
  threadKey: string | undefined,
): Route {
  const route: { -readonly [K in keyof Route]: Route[K] } = { ...base };
  if (folderName !== undefined) {
    route.folderName = folderName;
  }

  if (query !== undefined) {
    route.query = query;
  }

  if (threadKey !== undefined) {
    route.threadKey = threadKey;
  }

  return route;
}

/**
 * withSettings finishes a settings or status route: such a screen has no page, thread
 * key or further segment, so any such segment is malformed and normalises to the
 * inbox. The tab defaults to general.
 */
function withSettings(base: Route, rest: string[]): Route {
  if (rest.length > 0) {
    return inboxRoute;
  }

  return base;
}

/**
 * formatRoute renders a Route as a path. Page 1 is elided (`/inbox`, not
 * `/inbox/p1`); a folder name and a search query are percent-encoded so their
 * own separators, spaces, quotes and colons survive.
 */
export function formatRoute(route: Route): string {
  const parts: string[] = [];

  if (route.view === "folder") {
    parts.push("folder", encodeURIComponent(route.folderName ?? ""));
  } else if (route.view === "search") {
    parts.push("search", encodeURIComponent(route.query ?? ""));
  } else if (route.view === "settings") {
    parts.push("settings", route.tab ?? "general");
  } else {
    parts.push(route.view);
  }

  if (route.page > 1) {
    parts.push(`p${route.page}`);
  }

  if (route.threadKey !== undefined && route.threadKey !== "") {
    parts.push(encodeURIComponent(route.threadKey));
  }

  return `/${parts.join("/")}`;
}

/** normalizePath parses then re-formats a path, so `/` becomes `/inbox`. */
export function normalizePath(path: string): string {
  return formatRoute(parseRoute(path));
}
