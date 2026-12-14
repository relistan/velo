// The per-app shell store (014, plan §2.4). It owns the session, the folder list
// and the bounded page cache, and it is the one place the shell talks to the API
// for the list. Every signal is created per instance, never at module level, so
// a test that mounts its own app shares nothing (TESTING §4.1, §12.2).
//
// Navigation is driven through the injected seam: the store subscribes to path
// changes, parses the route, and requests/renders the matching page.

import { computed, signal, type Signal } from "@preact/signals";
import type {
  ApiClient,
  ApiError,
  FoldersResponse,
  SessionResponse,
  ThreadDetail,
  ThreadDetailQuery,
  ThreadsResponse,
} from "../api/types";
import type { Clock } from "../clock";
import { formatRoute, parseRoute, type Route } from "../router/routes";
import type { Navigation } from "../router/navigation";

/** DetailState is what the conversation area renders (018). */
export type DetailState =
  | { readonly kind: "loading" }
  | { readonly kind: "ready"; readonly detail: ThreadDetail }
  | { readonly kind: "syncing"; readonly message: string }
  | { readonly kind: "error"; readonly message: string };

/** ListState is what the list area renders. */
export type ListState =
  | { readonly kind: "loading" }
  | { readonly kind: "ready"; readonly response: ThreadsResponse }
  | { readonly kind: "syncing"; readonly message: string }
  | { readonly kind: "error"; readonly message: string };

/** ShellDeps are the injected dependencies the store needs. */
export interface ShellDeps {
  readonly api: ApiClient;
  readonly navigation: Navigation;
  readonly clock: Clock;
  /** Locale and time zone for deterministic formatting (TESTING §3.1). */
  readonly locale: string;
  readonly timeZone: string;
  /** onSignedOut is called once when any request returns 401 signed_out. */
  readonly onSignedOut: () => void;
}

/** The page cache is bounded so a long session does not grow without limit. */
const maxCachedPages = 32;

/** ShellStore is the shell's state and behaviour. */
export interface ShellStore {
  readonly session: Signal<SessionResponse | null>;
  readonly folders: Signal<FoldersResponse | null>;
  readonly route: Signal<Route>;
  readonly listState: Signal<ListState>;
  /** detailState is what the conversation area renders when a key is open. */
  readonly detailState: Signal<DetailState>;
  /** title is the document title the shell shows (e.g. "Inbox (12) – Velo"). */
  readonly title: Signal<string>;
  /** navCollapsed is the menu button's state (nav hidden when true). */
  readonly navCollapsed: Signal<boolean>;
  /** toggleNav flips the navigation's visibility (033 refines it to a rail). */
  toggleNav(): void;
  /** setSession records the loaded session (settings drive the list shape). */
  setSession(s: SessionResponse): void;
  /** start subscribes to navigation and loads the first page; call once. */
  start(): Promise<void>;
  /** showRoute renders a route, pushing a history entry by default. */
  showRoute(route: Route, push?: boolean): Promise<void>;
  /** refresh bypasses the cache and refetches the current route. */
  refresh(): Promise<void>;
  /** dispose unsubscribes from navigation. */
  dispose(): void;
}

/** The cache key for one conversation detail: key + view + folder. */
function detailKey(key: string, query: ThreadDetailQuery): string {
  const view = query.view === "folder" ? `folder:${query.folder ?? ""}` : query.view;
  return `detail|${key}|${view}`;
}

/** The cache key for one list page: view + folder + page + size + row shape. */
function cacheKey(route: Route, size: number, conversationView: boolean): string {
  const view = route.view === "folder" ? `folder:${route.folderName ?? ""}` : route.view;
  return `${view}|p${route.page}|s${size}|c${conversationView ? 1 : 0}`;
}

/** stripLocation removes the query and hash, leaving the path. */
function stripLocation(path: string): string {
  return path.split("?")[0]?.split("#")[0] ?? "";
}

/** createShellStore builds a store per shell mount. */
export function createShellStore(deps: ShellDeps): ShellStore {
  const session = signal<SessionResponse | null>(null);
  const folders = signal<FoldersResponse | null>(null);
  const route = signal<Route>(parseRoute(deps.navigation.path()));
  const listState = signal<ListState>({ kind: "loading" });
  const detailState = signal<DetailState>({ kind: "loading" });
  const navCollapsed = signal(false);

  const cache = new Map<string, ThreadsResponse>();
  const detailCache = new Map<string, ThreadDetail>();
  // A per-key request sequence: a response is applied only if it is the latest
  // for its key, so two quick refreshes cannot apply out of order (§3).
  const sequences = new Map<string, number>();
  // A per-navigation generation: a response is applied only if the route it was
  // requested for is still the current route. This is what stops a stale page
  // for route A from overwriting route B after two quick navigations (§3).
  let generation = 0;

  const signedOutOnce = once(deps.onSignedOut);

  // pageSize and conversationView come from the session settings once loaded;
  // before that, sensible defaults keep a first render harmless.
  const pageSize = (): number => session.value?.settings.pageSize ?? 50;
  const conversationView = (): boolean => session.value?.settings.conversationView ?? true;

  const title = computed(() => {
    const label = viewLabel(route.value);
    const unread = unreadCount(route.value, folders.value);
    return unread > 0 ? `${label} (${unread}) – Velo` : `${label} – Velo`;
  });

  // syncTitle pushes the computed title through the injected seam.
  const syncTitle = (): void => {
    deps.navigation.setTitle(title.value);
  };

  const setCache = (key: string, response: ThreadsResponse): void => {
    // Re-insert to mark it most-recently used, then evict the oldest.
    cache.delete(key);
    cache.set(key, response);
    if (cache.size > maxCachedPages) {
      const oldest = cache.keys().next().value;
      if (oldest !== undefined) {
        cache.delete(oldest);
      }
    }
  };

  const isSignedOut = (err: unknown): boolean => {
    const apiErr = err as Partial<ApiError>;
    return apiErr.status === 401 && apiErr.code === "signed_out";
  };

  const handleError = (err: unknown): void => {
    if (isSignedOut(err)) {
      signedOutOnce();
      return;
    }

    const apiErr = err as Partial<ApiError>;
    if (apiErr.status === 503 && apiErr.code === "syncing") {
      listState.value = { kind: "syncing", message: apiErr.message ?? "" };
      return;
    }

    listState.value = { kind: "error", message: apiErr.message ?? "" };
  };

  const handleDetailError = (err: unknown): void => {
    if (isSignedOut(err)) {
      signedOutOnce();
      return;
    }

    const apiErr = err as Partial<ApiError>;
    if (apiErr.status === 503 && apiErr.code === "syncing") {
      detailState.value = { kind: "syncing", message: apiErr.message ?? "" };
      return;
    }

    detailState.value = { kind: "error", message: apiErr.message ?? "" };
  };

  // detailQueryFor builds the same view/folder the list uses, so an open from
  // Spam or a folder scopes the detail request too (plan §4.4).
  const detailQueryFor = (current: Route): ThreadDetailQuery => {
    const base = { view: current.view } as const;
    if (current.view !== "folder") {
      return base;
    }

    const resolved = resolveFolderId(current.folderName, folders.value);
    return resolved === undefined ? base : { ...base, folder: resolved };
  };

  const loadDetail = async (current: Route, useCache: boolean): Promise<void> => {
    const key = current.threadKey;
    if (key === undefined) {
      return;
    }

    const query = detailQueryFor(current);
    const cacheKey = detailKey(key, query);

    if (useCache) {
      const hit = detailCache.get(cacheKey);
      if (hit !== undefined) {
        detailState.value = { kind: "ready", detail: hit };
        return;
      }
    }

    const gen = generation;
    detailState.value = { kind: "loading" };

    try {
      const detail = await deps.api.thread(key, query);
      if (generation !== gen) {
        return;
      }

      detailCache.set(cacheKey, detail);
      detailState.value = { kind: "ready", detail };
    } catch (err) {
      if (generation !== gen) {
        return;
      }

      handleDetailError(err);
    }
  };

  const queryFor = (current: Route): Parameters<ApiClient["threads"]>[0] => {
    const base = { view: current.view, page: current.page, size: pageSize() } as const;
    if (current.view !== "folder") {
      return base;
    }

    // Resolve the folder name to its id against the loaded list. loadList
    // short-circuits an unknown name (below) before this is reached, so a
    // resolved id is present here for every folder request actually sent.
    const resolved = resolveFolderId(current.folderName, folders.value);
    return resolved === undefined ? base : { ...base, folder: resolved };
  };

  const loadList = async (current: Route, useCache: boolean): Promise<void> => {
    const key = cacheKey(current, pageSize(), conversationView());

    // An unknown folder name (a stale or hand-edited URL) has nothing to fetch:
    // show the empty state rather than sending an invalid `view=folder` request
    // the server would reject (plan §2.3).
    if (current.view === "folder" && resolveFolderId(current.folderName, folders.value) === undefined) {
      listState.value = { kind: "ready", response: { total: 0, items: [] } };
      return;
    }

    if (useCache) {
      const hit = cache.get(key);
      if (hit !== undefined) {
        // Touch for LRU, then render without a request (Back is instant).
        setCache(key, hit);
        listState.value = { kind: "ready", response: hit };
        return;
      }
    }

    const gen = generation;
    const seq = (sequences.get(key) ?? 0) + 1;
    sequences.set(key, seq);
    listState.value = { kind: "loading" };

    try {
      const response = await deps.api.threads(queryFor(current));
      // Drop a response for a route we have since left (a fast Inbox→Starred
      // click must never render Inbox mail under Starred), or one superseded by
      // a newer request for the same page.
      if (generation !== gen || sequences.get(key) !== seq) {
        return;
      }

      setCache(key, response);
      listState.value = { kind: "ready", response };
    } catch (err) {
      if (generation !== gen || sequences.get(key) !== seq) {
        return;
      }

      handleError(err);
    }
  };

  // applying suppresses the path subscription while showRoute drives it itself,
  // so a programmatic push does not double-load.
  let applying = false;

  const applyRoute = async (next: Route, useCache: boolean): Promise<void> => {
    generation++;
    route.value = next;
    syncTitle();

    if (next.threadKey !== undefined) {
      await loadDetail(next, useCache);
      return;
    }

    await loadList(next, useCache);
  };

  const onPathChange = (path: string): void => {
    if (applying) {
      return;
    }

    const next = parseRoute(path);
    // Normalise `/` and stray URLs to a canonical path.
    if (formatRoute(next) !== stripLocation(path)) {
      deps.navigation.replace(formatRoute(next));
      return;
    }

    void applyRoute(next, true);
  };

  const showRoute = async (next: Route, push = true): Promise<void> => {
    const path = formatRoute(next);
    if (push && stripLocation(deps.navigation.path()) !== path) {
      applying = true;
      try {
        deps.navigation.push(path);
      } finally {
        applying = false;
      }
    }

    await applyRoute(next, true);
  };

  const start = async (): Promise<void> => {
    unsubscribe = deps.navigation.subscribe(onPathChange);

    // Load the folder tree once; an error here is a syncing notice, not fatal.
    try {
      folders.value = await deps.api.folders();
    } catch (err) {
      if (isSignedOut(err)) {
        signedOutOnce();
        return;
      }

      folders.value = { folders: [], delim: "/" };
    }

    syncTitle();
    await applyRoute(route.value, true);
  };

  const refresh = async (): Promise<void> => {
    if (route.value.threadKey !== undefined) {
      await loadDetail(route.value, false);
      return;
    }

    await loadList(route.value, false);
  };

  let unsubscribe: (() => void) | undefined;

  return {
    session,
    folders,
    route,
    listState,
    detailState,
    title,
    navCollapsed,
    toggleNav: () => {
      navCollapsed.value = !navCollapsed.value;
    },
    setSession: (s) => {
      session.value = s;
    },
    start,
    showRoute,
    refresh,
    dispose: () => {
      unsubscribe?.();
      unsubscribe = undefined;
    },
  };
}

/** once wraps fn so it runs at most once. */
function once(fn: () => void): () => void {
  let done = false;
  return () => {
    if (!done) {
      done = true;
      fn();
    }
  };
}

/** viewLabel returns the navigation label for a route's view. */
export function viewLabel(route: Route): string {
  switch (route.view) {
    case "inbox":
      return "Inbox";
    case "starred":
      return "Starred";
    case "sent":
      return "Sent";
    case "drafts":
      return "Drafts";
    case "all":
      return "All Mail";
    case "spam":
      return "Spam";
    case "trash":
      return "Trash";
    case "folder":
      return route.folderName ?? "Folder";
  }
}

/** unreadCount returns the unread count a role view shows in the title. */
function unreadCount(route: Route, folders: FoldersResponse | null): number {
  if (folders === null) {
    return 0;
  }

  if (route.view === "inbox") {
    return folderUnread(folders, "inbox");
  }

  if (route.view === "folder") {
    const match = folders.folders.find((f) => f.name === route.folderName);
    return match?.unread ?? 0;
  }

  return 0;
}

/** folderUnread sums the unread counts of the folders carrying a role. */
function folderUnread(folders: FoldersResponse, role: string): number {
  return folders.folders.filter((f) => f.role === role).reduce((sum, f) => sum + f.unread, 0);
}

/** resolveFolderId finds a folder's id by its full name (names are unique). */
export function resolveFolderId(name: string | undefined, folders: FoldersResponse | null): number | undefined {
  if (name === undefined || folders === null) {
    return undefined;
  }

  return folders.folders.find((f) => f.name === name)?.id;
}
