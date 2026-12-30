// The per-app shell store (014, plan §2.4). It owns the session, the folder list
// and the bounded page cache, and it is the one place the shell talks to the API
// for the list. Every signal is created per instance, never at module level, so
// a test that mounts its own app shares nothing (TESTING §4.1, §12.2).
//
// Navigation is driven through the injected seam: the store subscribes to path
// changes, parses the route, and requests/renders the matching page.

import { computed, signal, type Signal } from "@preact/signals";
import type {
  ActionKind,
  ActionRequest,
  ApiClient,
  ApiError,
  FoldersResponse,
  MessageSummary,
  SessionResponse,
  ThreadDetail,
  ThreadDetailQuery,
  ThreadSummary,
  ThreadsResponse,
  SendResponse,
  ViewKind,
  ParsedDraft,
  ParsedDraftAttachment,
} from "../api/types";
import { folderNotEmptyCode } from "../api/types";
import type { Clock } from "../clock";
import type { ConfirmFn } from "../confirm";
import type { RandomSource } from "../random";
import type { Viewport } from "../viewport";
import { createComposeStore, type ComposeSeed, type ComposeStore } from "../../compose/state";
import { clampComposeSizeToViewport, type ComposeSize } from "../../compose/resize";
import { seedForward, seedReply } from "../../compose/seed";
import { identityOf } from "../conversation/collapse";
import { plainCarriage } from "../../compose/plain";
import type { DetailMessage } from "../api/types";
import { eventNames, type EventSourceFactory, type EventSourceLike } from "../events";
import { createToastStore, type Toast, type ToastAction } from "../toast/toasts";
import { selfAddresses } from "../identity";
import { strings } from "../strings";
import { formatRoute, isScreenView, parseRoute, type Route } from "../router/routes";
import type { Navigation } from "../router/navigation";
import {
  isThreadRow,
  rowKey,
  selectBy,
  selectRange,
  targetsFor,
  toggle as toggleSelection,
} from "../keyboard/selection";
import type { SelectFilter } from "../keyboard/commands";
import { clampIndex, step as stepIndex } from "../keyboard/rovingFocus";
import { baseRequest } from "./actionRequest";
import { canDrop } from "./listInteractions";
import { createReadStateEvents, type ReadStateEffect, type ReadStateUpdate } from "./readState";

// draftAttachments maps a parsed draft's in-place parts and pending uploads onto
// the compose store's attachment list. A reopened draft must carry both, or its
// next full save would drop them (037 B3/B4).
function draftAttachments(parsed: ParsedDraft): { uploadId: string; name: string; type: string; size?: number }[] {
  const out: { uploadId: string; name: string; type: string; size?: number }[] = [];
  const seen = new Set<string>();

  for (const a of [...(parsed.attachments ?? []), ...(parsed.pendingAttachments ?? [])] as ParsedDraftAttachment[]) {
    const uploadId = a.uploadId ?? "";
    if (uploadId === "" || seen.has(uploadId)) {
      continue;
    }

    seen.add(uploadId);
    out.push({ uploadId, name: a.name, type: a.type, ...(a.size > 0 ? { size: a.size } : {}) });
  }

  return out;
}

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

/** SyncProgress is the first-sync status indicator (SPEC §14.3). */
export interface SyncProgress {
  readonly phase: string;
  readonly done: number;
  readonly total: number;
  /** folder names the folder being synced, when the worker reported one. */
  readonly folder?: string;
}

/**
 * ConnectionState is the backend reachability shown by the top-bar light
 * (velo-47r): connecting before the event stream opens, connected while it is
 * up, and disconnected when the stream errors and the browser retries.
 */
export type ConnectionState = "connecting" | "connected" | "disconnected";

/** FocusTarget names a control the keyboard asked to receive focus (032). */
export type FocusTarget =
  | { readonly kind: "row"; readonly key: string }
  | { readonly kind: "search" }
  | { readonly kind: "conversationHeading" }
  | { readonly kind: "conversationToolbar" }
  | { readonly kind: "message"; readonly direction: 1 | -1 };

/** FocusRequest is a sequenced focus target so repeat requests re-fire effects. */
export interface FocusRequest {
  readonly seq: number;
  readonly target: FocusTarget;
}

/**
 * NavOverride is the navigation's explicit user choice (033, SPEC §15.9):
 * `null` follows the breakpoint (a rail wide, a drawer below 768 px),
 * `expanded`/`collapsed` win until the person changes them again.
 */
export type NavOverride = "expanded" | "collapsed" | null;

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
  /**
   * eventSource opens the §14.3 stream (020). When omitted the shell runs with
   * no live events (the pre-020 behaviour), which keeps older tests unchanged.
   */
  readonly eventSource?: EventSourceFactory;
  /**
   * random mints compose draft keys (026, TESTING §3.4). When omitted the shell
   * cannot open a compose window; older tests never do.
   */
  readonly random?: RandomSource;
  /**
   * viewport tells the menu button whether a press opens a drawer (below
   * 768 px) or widens/collapses the rail (033, SPEC §15.9). When omitted the
   * shell behaves as a wide screen, which keeps older tests unchanged.
   */
  readonly viewport?: Viewport;
  /** confirm asks before deleting a non-empty folder (037, TESTING §4.5). */
  readonly confirm?: ConfirmFn;
}

/** The page cache is bounded so a long session does not grow without limit. */
const maxCachedPages = 32;

/** The hover dwell before a prefetch request, on the injected clock (034). */
const prefetchDelayMs = 150;

/** ShellStore is the shell's state and behaviour. */
export interface ShellStore {
  readonly session: Signal<SessionResponse | null>;
  readonly folders: Signal<FoldersResponse | null>;
  readonly route: Signal<Route>;
  readonly listState: Signal<ListState>;
  /**
   * searching is true while the current search route's server pass runs: the
   * list shows "Searching older mail…" in a polite live region (030, SPEC §11.2).
   */
  readonly searching: Signal<boolean>;
  /** detailState is what the conversation area renders when a key is open. */
  readonly detailState: Signal<DetailState>;
  /** title is the document title the shell shows (e.g. "Inbox (12) – Vélo"). */
  readonly title: Signal<string>;
  /**
   * nav is the navigation's explicit user override (033, SPEC §15.9). `null`
   * means "follow the breakpoint": a rail on a wide screen, a drawer below
   * 768 px. `expanded`/`collapsed` are a person's explicit choice and win until
   * they change again.
   */
  readonly nav: Signal<NavOverride>;
  /** narrow is true below the 768 px drawer breakpoint (033, SPEC §15.9). */
  readonly narrow: Signal<boolean>;
  /**
   * drawerOpen is true below 768 px while the person has the navigation drawer
   * open; it drives the backdrop, `aria-modal`/`aria-expanded` and focus. Always
   * false on a wide screen (the rail is always present there).
   */
  readonly drawerOpen: Signal<boolean>;
  /** navOpen is the resolved visibility the chrome renders (rail or drawer). */
  readonly navOpen: Signal<boolean>;
  /**
   * navExpanded is what the menu button's `aria-expanded` reports: the fuller
   * shape (labels and folders) is shown. In the rail band that is only true once
   * the person expands it, even though the icon rail itself is visible (033).
   */
  readonly navExpanded: Signal<boolean>;
  /**
   * rail is true in the 768–1279 px band, where the nav is an icon rail by
   * default and the menu button's first press expands it (033, SPEC §15.9).
   */
  readonly rail: Signal<boolean>;
  /** folderSectionOpen is the Folders section's manual expand state (default collapsed). */
  readonly folderSectionOpen: Signal<boolean>;
  /** expandedFolders is the set of folder ids whose children are manually expanded. */
  readonly expandedFolders: Signal<ReadonlySet<number>>;
  /** syncProgress is the first-sync status indicator, or null when idle. */
  readonly syncProgress: Signal<SyncProgress | null>;
  /** connection reports backend reachability for the top-bar status light. */
  readonly connection: Signal<ConnectionState>;
  /**
   * announce is the last view-change message for the polite live region (033,
   * SPEC §15.8), or null before the first change.
   */
  readonly announce: Signal<string | null>;
  /** toasts are the bottom-left notifications (SPEC §15.2). */
  readonly toasts: Signal<Toast[]>;
  /**
   * selection is the set of selected row keys (032, SPEC §15.6/§15.8). `x`
   * toggles the active row, `* a` selects the page; it drives `aria-selected`
   * and the actions act on it.
   */
  readonly selection: Signal<ReadonlySet<string>>;
  /** activeIndex is the roving-focus row index into the current page (-1 empty). */
  readonly activeIndex: Signal<number>;
  /** helpOpen shows the shortcut dialog built from the key map (032). */
  readonly helpOpen: Signal<boolean>;
  /** pickerOpen shows the go-to/move folder picker (032, `v`/`l`/`g l`). */
  readonly pickerOpen: Signal<boolean>;
  /** pickerMode says whether the open folder picker moves or navigates. */
  readonly pickerMode: Signal<"go" | "move">;
  /** pendingPrefix is the `g`/`*` prefix awaiting its second key, or null. */
  readonly pendingPrefix: Signal<string | null>;
  /**
   * dragKeys is the row-key payload of an in-progress native drag (034), or
   * null. A selected row drags the selection; an unselected row drags itself.
   */
  readonly dragKeys: Signal<ReadonlySet<string> | null>;
  /** dropTarget is the folder name under an acceptable drag, or null. */
  readonly dropTarget: Signal<string | null>;
  /** focusRequest names the control the keyboard last asked to focus. */
  readonly focusRequest: Signal<FocusRequest | null>;
  openHelp(): void;
  closeHelp(): void;
  openPicker(mode?: "go" | "move"): void;
  closePicker(): void;
  setPendingPrefix(prefix: string | null): void;
  /** requestFocus asks the view to move focus (row, search, heading, toolbar). */
  requestFocus(target: FocusTarget): void;
  /** listItems returns the current page's rows (empty when not ready). */
  listItems(): readonly (ThreadSummary | MessageSummary)[];
  /** activeItem returns the roving-focus row, or null. */
  activeItem(): ThreadSummary | MessageSummary | null;
  /** moveActive moves the active row by ±1 within the page. */
  moveActive(delta: 1 | -1): void;
  /** setActiveRow points the roving focus at a row key (a row was focused). */
  setActiveRow(key: string): void;
  /** selectActive toggles the active row's selection (`x`). */
  selectActive(): void;
  /**
   * selectRow is a click on a row's select affordance (SPEC §15.3). A plain
   * click toggles the row and makes it the anchor; with `range` it selects (or
   * deselects, as the anchor is) every row from the anchor to this one, keeps
   * other selections, and moves the anchor here.
   */
  selectRow(key: string, range: boolean): void;
  /** selectFilter applies a `*` filter to the page. */
  selectFilter(filter: SelectFilter): void;
  /** clearSelection empties the selection. */
  clearSelection(): void;
  /** actOnRow applies an action to exactly one row (checkbox/star/hover). */
  actOnRow(item: ThreadSummary | MessageSummary, op: ActionKind, target?: string): Promise<void>;
  /** prefetch schedules a 150 ms non-mutating detail read on pointer hover. */
  prefetch(threadKey: string): void;
  /** cancelPrefetch cancels a pending hover timer (leave/unmount/route/action). */
  cancelPrefetch(): void;
  /** beginDrag records the drag payload (selected rows or the one row). */
  beginDrag(keys: ReadonlySet<string>): void;
  /** endDrag clears the payload and target (drop, leave, Esc, blur, unmount). */
  endDrag(): void;
  /** setDropTarget records the folder under an acceptable drag. */
  setDropTarget(name: string | null): void;
  /** canDropOnFolder reports whether a folder accepts the current drag. */
  canDropOnFolder(name: string): boolean;
  /** dropOnFolder moves the dragged rows to a folder through the move op. */
  dropOnFolder(name: string): Promise<void>;
  /**
   * actOnCurrentOrSelection applies an action to the selection if any, else the
   * open conversation, else the active row. It is a no-op where the target is
   * absent, so a keystroke never throws (032 plan §4).
   */
  actOnCurrentOrSelection(op: ActionKind, target?: string): Promise<void>;
  /** openActive opens the roving-focus row and moves focus to the heading. */
  openActive(): void;
  /** backToList returns to the list, restoring focus to the row left. */
  backToList(): void;
  /** stepConversation moves to the newer (+1) or older (-1) cached conversation. */
  stepConversation(delta: 1 | -1): void;
  /** archiveAndStep archives the open conversation then opens its neighbour. */
  archiveAndStep(delta: 1 | -1): Promise<void>;
  /**
   * undoNewest runs the newest undoable toast's Undo, exactly as its button
   * would (032 plan §3.4). A no-op when no toast carries Undo.
   */
  undoNewest(): void;
  /**
   * compose is the active (most recently opened) docked window, or null when
   * none is open (026). Kept for callers that act on one window.
   */
  readonly compose: Signal<ComposeStore | null>;
  /**
   * composeWindows is the ordered docked-window collection (038, SPEC §15.5):
   * index 0 docks rightmost, later windows dock to its left.
   */
  readonly composeWindows: Signal<readonly ComposeStore[]>;
  /** openCompose opens a new-message window beside any already open. */
  openCompose(seed?: ComposeSeed): void;
  /** reply opens an inline compose seeded from the conversation's last message. */
  replyTo(message: DetailMessage, mode: "reply" | "reply_all" | "forward"): void;
  /** claimInlineFocus is true once, for the draft replyTo has just opened. */
  claimInlineFocus(draft: ComposeStore): boolean;
  /**
   * inlineReply is the inline compose under the last message (038, SPEC §15.4),
   * or null. It holds the exact store the popout adopts, so content survives.
   */
  readonly inlineReply: Signal<ComposeStore | null>;
  /**
   * inlineReplyThread is the thread key the inline draft was started under
   * (038, SPEC §15.4). The conversation renders the draft only while its own
   * thread key matches, so a reply can never appear under another conversation.
   */
  readonly inlineReplyThread: Signal<string | null>;
  /** popOutInline moves the inline draft into the docked window collection. */
  popOutInline(): void;
  /** closeInline closes the inline draft, full-saving it first. */
  closeInline(): void;
  /** openDraft parses a stored draft back into compose state (SPEC §12.1). */
  openDraft(id: number, messageId?: string): Promise<void>;
  /** closeCompose removes one window (its draft key) or the active one. */
  closeCompose(key?: string): void;
  /** showToast adds a toast; the caller may attach Undo. */
  showToast(message: string, options?: { tone?: "info" | "error"; undo?: () => void; action?: ToastAction }): number;
  /** dismissToast removes a toast (never throws on an unknown id). */
  dismissToast(id: number): void;
  /**
   * toggleNav is the menu button (033, SPEC §15.9). On a wide screen it widens
   * or collapses the rail; below 768 px it closes or opens the drawer.
   */
  toggleNav(): void;
  /** closeNav closes the drawer (a link, the backdrop or Esc); a no-op wide. */
  closeNav(): void;
  /** toggleFolderSection flips the Folders section's expanded state. */
  toggleFolderSection(): void;
  /** toggleFolder flips one folder node's expanded state. */
  toggleFolder(id: number): void;
  /** createFolder makes a folder and reloads the navigation tree (037). */
  createFolder(name: string): Promise<boolean>;
  /** renameFolder renames a folder in place and reloads the tree (037). */
  renameFolder(id: number, name: string): Promise<boolean>;
  /**
   * deleteFolder removes a folder, confirming with its message count when it is
   * not empty (SPEC §8.2). It never calls the API before confirmation.
   */
  deleteFolder(id: number, currentName: string): Promise<boolean>;
  /** setSession records the loaded session (settings drive the list shape). */
  setSession(s: SessionResponse): void;
  /** start subscribes to navigation and loads the first page; call once. */
  start(): Promise<void>;
  /** showRoute renders a route, pushing a history entry by default. */
  showRoute(route: Route, push?: boolean): Promise<void>;
  /** refresh bypasses the cache and refetches the current route. */
  refresh(): Promise<void>;
  /** performAction optimistically applies an action then calls the API (021). */
  performAction(req: ActionRequest): Promise<void>;
  /** undoAction inverts a previously applied action (021). */
  undoAction(id: string): Promise<void>;
  /** undoSend cancels an armed send and reopens its retained draft (027). */
  undoSend(id: string): Promise<void>;
  /**
   * signOut signs this session out (collapsing to sign-in) or, with others,
   * every other session while keeping this one (031, SPEC §5.5).
   */
  signOut(others: boolean): Promise<void>;
  /** dispose unsubscribes from navigation. */
  dispose(): void;
}

/**
 * sameDetail compares two conversation details by value. Details are plain JSON
 * from the API, so a serialized comparison is exact and key-order stable
 * enough: both sides come from the same server encoder.
 */
function sameDetail(a: ThreadDetail, b: ThreadDetail): boolean {
  return a === b || JSON.stringify(a) === JSON.stringify(b);
}

/** The cache key for one conversation detail: key + view + folder. */
function detailKey(key: string, query: ThreadDetailQuery): string {
  const view = query.view === "folder" ? `folder:${query.folder ?? ""}` : query.view;
  return `detail|${key}|${view}`;
}

/** The cache key for one list page: view + folder/query + page + size + row shape. */
function cacheKey(route: Route, size: number, conversationView: boolean): string {
  const view =
    route.view === "folder"
      ? `folder:${route.folderName ?? ""}`
      : route.view === "search"
        ? `search:${route.query ?? ""}`
        : route.view;
  return `${view}|p${route.page}|s${size}|c${conversationView ? 1 : 0}`;
}

/** routeOfCacheKey recovers the view a cacheKey names. */
function routeOfCacheKey(key: string): Route {
  const view = key.slice(0, key.lastIndexOf("|p"));
  if (view.startsWith("folder:")) {
    return { view: "folder", folderName: view.slice("folder:".length), page: 1 };
  }

  if (view.startsWith("search:")) {
    return { view: "search", query: view.slice("search:".length), page: 1 };
  }

  return { view: view as Route["view"], page: 1 };
}

/**
 * searchNoticeDeadlineMs bounds the "Searching older mail…" notice on the
 * injected clock. The deadline ends the notice without refetching, so a silent
 * or failed pass can never become a false completeness claim (030 plan §3).
 */
const searchNoticeDeadlineMs = 30_000;

/** stripLocation removes the query and hash, leaving the path. */
function stripLocation(path: string): string {
  return path.split("?")[0]?.split("#")[0] ?? "";
}

/**
 * viewIdentity is the part of a route that a live region announcement names: the
 * view, its folder or search query, and an open conversation. A page step keeps
 * the same identity, so paging is not announced (033, SPEC §15.8).
 */
function viewIdentity(route: Route): string {
  const view = route.view === "folder" ? `folder:${route.folderName ?? ""}` : route.view === "search" ? `search:${route.query ?? ""}` : route.view;
  return route.threadKey === undefined ? view : `${view}/${route.threadKey}`;
}

/** createShellStore builds a store per shell mount. */
export function createShellStore(deps: ShellDeps): ShellStore {
  const session = signal<SessionResponse | null>(null);
  const folders = signal<FoldersResponse | null>(null);
  const route = signal<Route>(parseRoute(deps.navigation.path()));
  const listState = signal<ListState>({ kind: "loading" });
  const detailState = signal<DetailState>({ kind: "loading" });
  // The navigation override and the resolved drawer/rail state (033). The
  // breakpoint itself is a CSS matter; this signal is only the person's choice
  // plus enough state to drive the drawer's aria-modal/backdrop and focus.
  const nav = signal<NavOverride>(null);
  const initialViewport = deps.viewport;
  const narrow = signal(initialViewport?.narrow() ?? false);
  // The 768–1279 px band: an icon rail by default whose menu press expands it
  // (033, SPEC §15.9). CSS owns the actual width; this only steers the toggle.
  const rail = signal(initialViewport?.rail() ?? false);
  // Below 768 px the navigation is a drawer: closed until the menu button opens
  // it, unlike the wide rail which is present by default (SPEC §15.9).
  const drawerOpen = signal(false);
  // The Folders section and each parent folder start collapsed (051, SPEC
  // §15.2); the Navigation component derives the route-forces-open state.
  const folderSectionOpen = signal(false);
  const expandedFolders = signal<ReadonlySet<number>>(new Set());
  // The resolved visibility the chrome renders. Wide: the rail follows the
  // override (expanded unless collapsed). Narrow: only an open drawer shows.
  // navOpen is whole-nav visibility: a narrow screen shows it only while the
  // drawer is open; a wide/rail screen shows it unless explicitly collapsed to
  // zero width. The *rail* band is still "open" — its folders are hidden by CSS,
  // not made inert, because the role views stay reachable as glyph links.
  const navOpen = computed(() => (narrow.value ? drawerOpen.value : nav.value !== "collapsed"));
  const navExpanded = computed(() => {
    if (narrow.value) {
      return drawerOpen.value;
    }

    return rail.value ? nav.value === "expanded" : nav.value !== "collapsed";
  });
  const announce = signal<string | null>(null);
  const syncProgress = signal<SyncProgress | null>(null);
  const connection = signal<ConnectionState>("connecting");
  // searching is the "Searching older mail…" notice (030). It is true only for a
  // search route whose latest answer said a server pass is running, and it is
  // cleared on a matching `search_more`, a later non-searching answer, a route
  // change, or the deadline below.
  const searching = signal(false);
  let searchNoticeTimer: number | undefined;

  // The docked compose windows (026, 038). Opening another adds a window beside
  // the existing ones instead of replacing them; each store owns its own state
  // and the shell only holds the ordered collection. Index 0 docks rightmost.
  const composeWindows = signal<readonly ComposeStore[]>([]);
  const compose = signal<ComposeStore | null>(null);
  const inlineReply = signal<ComposeStore | null>(null);
  const inlineReplyThread = signal<string | null>(null);
  // Not a signal: claiming it must not repaint, and a later mount must not see it.
  let unfocusedReply: ComposeStore | null = null;
  const claimInlineFocus = (draft: ComposeStore): boolean => {
    const claimed = unfocusedReply === draft;
    if (claimed) {
      unfocusedReply = null;
    }

    return claimed;
  };
  // The last docked-window size chosen this session is the default for new
  // windows (velo-ql7). It is per-shell UI state, never persisted on the server;
  // a remembered size is still clamped to the current viewport on open.
  let rememberedComposeSize: ComposeSize | undefined;
  const composeViewport = (): { width: number; height: number } => ({
    width: deps.viewport?.width() ?? 1024,
    height: deps.viewport?.height() ?? 768,
  });
  const composeSize = (): ComposeSize | undefined => {
    if (rememberedComposeSize === undefined) {
      return undefined;
    }

    return clampComposeSizeToViewport(rememberedComposeSize, composeViewport());
  };
  const rememberComposeSize = (next: ComposeSize): void => {
    rememberedComposeSize = clampComposeSizeToViewport(next, composeViewport());
  };

  // composeWindowCap bounds simultaneously docked windows; past it the oldest
  // still-open window is minimized rather than dropped (038 plan §3).
  const composeWindowCap = 4;

  const setComposeWindows = (list: readonly ComposeStore[]): void => {
    composeWindows.value = list;
    compose.value = list[list.length - 1] ?? null;
  };

  const isRetained = (store: ComposeStore): boolean => {
    for (const retained of retainedSends.values()) {
      if (retained === store) {
        return true;
      }
    }

    return false;
  };

  // pruneComposeWindows drops windows that are closed and not retained for Undo
  // Send / Open draft, so a long session does not grow the collection.
  const pruneComposeWindows = (list: readonly ComposeStore[]): ComposeStore[] =>
    list.filter((w) => w.open.value || isRetained(w));

  // addComposeWindow appends a window at the left end, minimizing the oldest
  // still-open one when the cap would be exceeded.
  const addComposeWindow = (store: ComposeStore): void => {
    const current = pruneComposeWindows(composeWindows.value);
    const open = current.filter((w) => w.open.value && !w.minimized.value);

    if (open.length >= composeWindowCap) {
      void open[0]?.minimize();
    }

    setComposeWindows([...current, store]);
  };

  // removeComposeWindow removes one window (reflowing the rest) and disposes it.
  const removeComposeWindow = (store: ComposeStore): void => {
    setComposeWindows(composeWindows.value.filter((w) => w !== store));
    store.dispose();
  };

  // The keyboard layer's screen state (032, SPEC §15.6/§15.8). These are per-mount
  // signals like the rest, never module-level (TESTING §12.2).
  const selection = signal<ReadonlySet<string>>(new Set());
  // selectionAnchor is the row key a shift-click ranges from: the row last
  // toggled by click or `x`. It is not a signal; nothing renders from it.
  let selectionAnchor: string | null = null;
  const activeIndex = signal(-1);
  const helpOpen = signal(false);
  const pickerOpen = signal(false);
  const pickerMode = signal<"go" | "move">("go");
  const pendingPrefix = signal<string | null>(null);
  const focusRequest = signal<FocusRequest | null>(null);
  let focusSeq = 0;
  const dragKeys = signal<ReadonlySet<string> | null>(null);
  const dropTarget = signal<string | null>(null);

  const requestFocus = (target: FocusTarget): void => {
    focusSeq++;
    focusRequest.value = { seq: focusSeq, target };
  };

  // Accepted send stores are retained, keyed by send_id, so Undo Send and an
  // "Open draft" recovery reopen the exact content without a parse-back (027,
  // SPEC §12.3, P1). Bounded to the recent few and dropped on undo, on sent, or
  // when superseded by a newer send.
  const maxRetainedSends = 5;
  const retainedSends = new Map<string, ComposeStore>();

  const retainSend = (store: ComposeStore, sendID: string): void => {
    retainedSends.set(sendID, store);
    while (retainedSends.size > maxRetainedSends) {
      const oldest = retainedSends.keys().next().value;
      if (oldest === undefined) {
        break;
      }

      retainedSends.delete(oldest);
    }
  };

  const reopenRetained = (sendID: string, identity?: { messageId: string; uid: number; uidValidity: number }): boolean => {
    const retained = retainedSends.get(sendID);
    if (retained === undefined) {
      return false;
    }

    retainedSends.delete(sendID);

    // Adopt the server's live draft copy before any further save, so the next
    // save supersedes the copy the send appended rather than claiming a stale
    // identity and manufacturing a duplicate (027 B3, SPEC §12.1).
    if (identity !== undefined) {
      retained.adoptIdentity(identity);
    }

    retained.open.value = true;
    retained.minimized.value = false;

    // Bring the exact retained store back beside any other open windows, active
    // and leftmost, so undo and failure recovery reopen the right content once
    // even with several windows open (038 plan §4).
    const others = composeWindows.value.filter((w) => w !== retained);
    setComposeWindows([...others, retained]);

    return true;
  };

  // acceptSend runs when a send is armed: it retains the store, closes the
  // window and shows the arm-time toast (SPEC §12.3 step 3). Undo is valid only
  // now, so the toast is driven by this response, not the later `sent` event.
  const acceptSend = (store: ComposeStore, res: SendResponse): void => {
    // A send from the inline editor leaves it; the toast carries Undo/Open
    // draft, which reopen the retained store in the docked collection (038).
    if (inlineReply.value === store) {
      inlineReply.value = null;
      inlineReplyThread.value = null;
    }

    retainSend(store, res.send_id);
    const sendID = res.send_id;
    showToast(strings.toast.sent, {
      undo: () => void undoSend(sendID),
      action: { label: strings.toast.viewMessage, run: () => void showRoute({ view: "sent", page: 1 }) },
    });
  };

  const openCompose = (seed: ComposeSeed = { mode: "new" }): void => {
    if (deps.random === undefined) {
      return;
    }

    // Opening another window no longer supersedes the open one: both stay
    // docked and each keeps autosaving independently (038, SPEC §15.5). A
    // closed, non-retained window is pruned by addComposeWindow.
    const store = createComposeStore(seed, {
      api: deps.api,
      random: deps.random,
      clock: deps.clock,
      signature: session.value?.settings.signature ?? "",
      onSendAccepted: (res) => acceptSend(store, res),
      size: composeSize(),
      viewport: composeViewport(),
      onResize: rememberComposeSize,
      onDiscardStart: (messageId) => discardDraftRow(messageId),
      onDiscardFailed: (message) => showToast(message, { tone: "error" }),
    });
    addComposeWindow(store);
  };

  const replyTo = (message: DetailMessage, mode: "reply" | "reply_all" | "forward"): void => {
    if (deps.random === undefined) {
      return;
    }

    const seed = mode === "forward" ? seedForward(message) : seedReply(message, selfAddresses(session.value), mode === "reply_all");

    // A reply/forward starts inline under the last message (038, SPEC §15.4).
    // Only "pop out" promotes it to a docked window; its draft key and server
    // identity are minted once here, so the popout is the same draft, never a
    // second copy. A newer reply replaces the previous inline draft, filing it
    // with a full save first so no typed text is lost.
    const prev = inlineReply.value;
    if (prev !== null) {
      if (prev.open.value) {
        void prev.save(true);
      } else {
        prev.cancelPendingAutosave();
      }

      prev.dispose();
    }

    const current = createComposeStore(seed, {
      api: deps.api,
      random: deps.random,
      clock: deps.clock,
      signature: session.value?.settings.signature ?? "",
      onSendAccepted: (res) => acceptSend(current, res),
      size: composeSize(),
      viewport: composeViewport(),
      onResize: rememberComposeSize,
      onDiscardStart: (messageId) => discardDraftRow(messageId),
      onDiscardFailed: (message) => showToast(message, { tone: "error" }),
    });
    unfocusedReply = current;
    inlineReply.value = current;
    inlineReplyThread.value = route.value.threadKey ?? null;

    // Append the quoted/forwarded body from the sanitized original below the
    // typed text and signature (§15.5). If the
    // fetch fails or the draft is popped out first, the store is the same one,
    // so the quote lands in whichever surface now shows it.
    void deps.api.messageHTML(message.id).then((bodyHTML) =>
      import("../../compose/quote").then((q) => {
        const quote = mode === "forward" ? q.forwardBlock(quoteOriginal(message, bodyHTML)) :
          q.replyQuote(quoteOriginal(message, bodyHTML));
        current.seedQuote(quote);
      })).catch((err: unknown) => {
      current.quotePending.value = false;
      const reason = (err as Partial<ApiError>).message;
      showToast(reason !== undefined && reason !== "" ? reason : strings.actions.failed, { tone: "error" });
    });
  };

  const popOutInline = (): void => {
    const current = inlineReply.value;
    if (current === null) {
      return;
    }

    inlineReply.value = null;
    inlineReplyThread.value = null;
    current.prepareDockedSize();
    addComposeWindow(current);
  };

  const closeInline = (): void => {
    const current = inlineReply.value;
    if (current === null) {
      return;
    }

    inlineReply.value = null;
    inlineReplyThread.value = null;
    void current.close();
  };

  // openDraft reopens a stored draft (SPEC §12.1): the parse-back carries both
  // the compose content and the server copy, so the reopened window adopts the
  // identity its next save must supersede instead of appending a duplicate.
  const openDraft = async (id: number, messageId?: string): Promise<void> => {
    let parsed: ParsedDraft;
    try {
      parsed = await deps.api.readDraft(id, messageId);
    } catch (err) {
      const message = (err as Partial<ApiError>).message;
      showToast(message !== undefined && message !== "" ? message : strings.actions.failed, { tone: "error" });
      return;
    }

    openCompose({
      mode: "new",
      messageId: parsed.messageId,
      to: parsed.to,
      cc: parsed.cc,
      subject: parsed.subject,
      // A plain-text draft parses back with body.text and no HTML. Seed the same
      // escaped paragraph carriage the plain editor writes, so the textarea shows
      // the text verbatim and the next full save sends the same text/plain
      // instead of treating it as markup (037 B3').
      body: parsed.body.plain === true ? plainCarriage((parsed.body.text ?? "").replace(/\n$/, "")) : parsed.body.html,
      plain: parsed.body.plain === true,
      attachments: draftAttachments(parsed),
      omittedAttachments: (parsed.pendingAttachments ?? []).length > 0,
      inReplyTo: parsed.inReplyTo,
      references: parsed.references,
      forwardedFrom: parsed.forwardedFrom,
    });

    const current = compose.value;
    if (current !== null) {
      current.cc.value = parsed.cc;
      current.bcc.value = parsed.bcc;
      current.adoptIdentity({ messageId: parsed.messageId, uid: parsed.uid, uidValidity: parsed.uidValidity });
    }
  };

  const closeCompose = (key?: string): void => {
    const target = key === undefined ? compose.value : composeWindows.value.find((w) => w.draftKey === key) ?? null;
    if (target !== null) {
      removeComposeWindow(target);
    }
  };

  const toastStore = createToastStore(deps.clock);
  const toasts = toastStore.toasts;
  const showToast = (message: string, options: { tone?: "info" | "error"; undo?: () => void; action?: ToastAction } = {}): number =>
    toastStore.show(message, options);
  const dismissToast = (id: number): void => toastStore.dismiss(id);
  // undoNewest drives `z` through the same Undo path a toast button uses, so a
  // shortcut and a click undo the same thing (032 plan §3.4).
  const undoNewest = (): void => {
    const toast = toastStore.newestUndoable();
    if (toast === null) {
      return;
    }

    toast.undo?.();
    toastStore.dismiss(toast.id);
  };
  const disposeToasts = (): void => toastStore.dispose();

  const cache = new Map<string, ThreadsResponse>();
  const detailCache = new Map<string, ThreadDetail>();
  // A prefetch (034) lands in the same detail cache a genuine open reads, but is
  // marked so the open still issues its normal non-prefetch GET and marks read
  // (SPEC §15.1 P6, §15.4).
  const prefetchedDetails = new Set<string>();
  const prefetchesInFlight = new Set<string>();
  let prefetchTimer: number | undefined;
  // A per-key request sequence: a response is applied only if it is the latest
  // for its key, so two quick refreshes cannot apply out of order (§3).
  const sequences = new Map<string, number>();
  // readyListKey names the page the current ready list represents, so a
  // background refresh of that same page can swap rows without unmounting the
  // grid (and losing a focused row or a dialog's focus restore target).
  let readyListKey: string | null = null;
  // A per-navigation generation: a response is applied only if the route it was
  // requested for is still the current route. This is what stops a stale page
  // for route A from overwriting route B after two quick navigations (§3).
  let generation = 0;

  // signedOutState lets a late prefetch answer stand down once any request has
  // collapsed the shell to sign-in (034 plan §4.5).
  let signedOutState = false;
  const signedOutOnce = once(() => {
    signedOutState = true;
    deps.onSignedOut();
  });

  // pageSize and conversationView come from the session settings once loaded;
  // before that, sensible defaults keep a first render harmless.
  const pageSize = (): number => session.value?.settings.pageSize ?? 50;
  const conversationView = (): boolean => session.value?.settings.conversationView ?? true;

  const title = computed(() => {
    const label = viewLabel(route.value);
    const unread = unreadCount(route.value, folders.value);
    return unread > 0 ? `${label} (${unread}) – ${strings.appName}` : `${label} – ${strings.appName}`;
  });

  // syncTitle pushes the computed title through the injected seam.
  const syncTitle = (): void => {
    deps.navigation.setTitle(title.value);
  };

  // applyCounts merges a counts hint into the folder list and the title (SPEC
  // §14.3). Unknown folders are ignored; a match updates total/unread in place.
  const applyCounts = (folders2: readonly { id: number; total: number; unread: number }[]): void => {
    const current = folders.value;
    if (current === null) {
      return;
    }

    const byID = new Map(folders2.map((f) => [f.id, f]));
    folders.value = {
      ...current,
      folders: current.folders.map((f) => {
        const update = byID.get(f.id);
        return update === undefined ? f : { ...f, total: update.total, unread: update.unread };
      }),
    };
    syncTitle();
  };

  // readState is the per-store read-state event bus (velo-2dn). The mark-read
  // path emits one update; this subscriber is the list store's application of
  // it: rows in the visible page, every cached page, the open conversation and
  // its cached copies, and folder unread counts/title all move together, so
  // Back reads the cached page already marked read with no refetch. It returns
  // an undo handle that restores exactly the cells this update changed when
  // the action fails (velo-2dn review).
  const readState = createReadStateEvents();

  type ListRowChange = { readonly match: (item: ThreadSummary | MessageSummary) => boolean; readonly from: boolean };
  type DetailChange = { readonly id: number; readonly from: boolean };

  // unambiguousFolderIDs picks the folder chips whose unread count a message
  // transition certainly affects. A folder unread count counts messages, so a
  // union of copies across folders (e.g. INBOX and Sent) or several candidate
  // folders is ambiguous: rely on the server counts hint instead of guessing
  // and decrementing the wrong folder (velo-2dn review).
  const unambiguousFolderIDs = (folders: readonly { id: number; role: string | null }[]): number[] => {
    const unique = [...new Map(folders.map((f) => [f.id, f])).values()];
    if (unique.length === 0) {
      return [];
    }

    if (unique.length === 1) {
      return [unique[0]!.id];
    }

    // Outbound folders normally hold copies that are already read when a
    // conversation is opened/marked read; if exactly one inbound folder
    // remains, it is the affected one.
    const inbound = unique.filter((f) => f.role !== "sent" && f.role !== "drafts");
    return inbound.length === 1 ? [inbound[0]!.id] : [];
  };

  const applyReadState = (update: ReadStateUpdate): ReadStateEffect | null => {
    const threadKeys = new Set(update.threads);
    const messageIDs = new Set(update.messages ?? []);
    if (threadKeys.size === 0 && messageIDs.size === 0) {
      return null;
    }

    const direction = update.unread ? 1 : -1;
    const folderDeltas = new Map<number, number>();
    // counted dedupes one transition per row identity across the cache, the
    // visible page and the open conversation, so no folder is adjusted twice.
    const counted = new Set<string>();
    const undos: (() => boolean)[] = [];

    const addFolderDelta = (key: string, folderIDs: readonly number[]): boolean => {
      if (counted.has(key) || folderIDs.length === 0) {
        return false;
      }

      counted.add(key);
      for (const id of new Set(folderIDs)) {
        folderDeltas.set(id, (folderDeltas.get(id) ?? 0) + direction);
      }

      return true;
    };

    // threadRowFolderIDs returns the delta targets for a list row when no
    // detail is cached. A multi-message thread's row only says it is unread
    // somewhere; count that case from the detail or the server hint. A
    // mark_unread over a thread flags one message, so the folder is exact.
    const threadRowFolderIDs = (item: ThreadSummary): number[] => {
      const folders = unambiguousFolderIDs(item.folders);
      if (folders.length === 0 || (!update.unread && item.messageCount !== 1)) {
        return [];
      }

      return folders;
    };

    const rowMatches = (item: ThreadSummary | MessageSummary): boolean =>
      "key" in item ? threadKeys.has(item.key) : messageIDs.has(item.id) || threadKeys.has(item.threadKey);

    const updateList = (
      response: ThreadsResponse,
    ): { readonly response: ThreadsResponse; readonly changes: readonly ListRowChange[] } => {
      const changes: ListRowChange[] = [];
      const items = response.items.map((item) => {
        if (!rowMatches(item) || item.unread === update.unread) {
          return item;
        }

        const from = item.unread;
        if ("key" in item) {
          changes.push({ match: (candidate) => "key" in candidate && candidate.key === item.key, from });
          addFolderDelta(`thread:${item.key}`, threadRowFolderIDs(item));
        } else {
          changes.push({ match: (candidate) => !("key" in candidate) && candidate.id === item.id, from });
          addFolderDelta(`message:${item.id}`, [item.folder.id]);
        }

        return { ...item, unread: update.unread };
      });

      return {
        response: changes.length > 0 ? { ...response, items } : response,
        changes,
      };
    };

    const revertList = (response: ThreadsResponse, changes: readonly ListRowChange[]): ThreadsResponse => {
      let touched = false;
      const items = response.items.map((item) => {
        if (item.unread !== update.unread) {
          return item;
        }

        const change = changes.find((candidate) => candidate.match(item));
        if (change === undefined || change.from === item.unread) {
          return item;
        }

        touched = true;
        return { ...item, unread: change.from };
      });

      return touched ? { ...response, items } : response;
    };

    const updateDetail = (
      detail: ThreadDetail,
    ): { readonly detail: ThreadDetail; readonly changes: readonly DetailChange[] } => {
      const wholeThread = threadKeys.has(detail.key);
      if (!wholeThread && !detail.messages.some((m) => messageIDs.has(m.id))) {
        return { detail, changes: [] };
      }

      let targets: DetailMessage[];
      if (wholeThread && update.unread) {
        // mark_unread over a whole thread flags only the newest message
        // (oldest-first detail order; the server's planFlagNewest). If it is
        // already unread the server plan is a no-op.
        const newest = detail.messages.at(-1);
        targets = newest !== undefined && newest.unread !== update.unread ? [newest] : [];
      } else if (wholeThread) {
        // mark_read runs over every unread message in the conversation.
        targets = detail.messages.filter((m) => m.unread !== update.unread);
      } else {
        targets = detail.messages.filter((m) => messageIDs.has(m.id) && m.unread !== update.unread);
      }

      if (targets.length === 0) {
        return { detail, changes: [] };
      }

      const changes: DetailChange[] = [];
      let countedThread = false;
      for (const m of targets) {
        changes.push({ id: m.id, from: m.unread });
        const folders = m.folders.length > 0 ? m.folders : detail.folders;
        if (addFolderDelta(`message:${m.id}`, unambiguousFolderIDs(folders))) {
          countedThread = true;
        }
      }

      if (wholeThread && countedThread) {
        counted.add(`thread:${detail.key}`);
      }

      const targetIDs = new Set(targets.map((m) => m.id));
      const messages = detail.messages.map((m) => (targetIDs.has(m.id) ? { ...m, unread: update.unread } : m));

      return {
        detail: { ...detail, messages, unread: messages.some((m) => m.unread) },
        changes,
      };
    };

    const revertDetail = (detail: ThreadDetail, changes: readonly DetailChange[]): ThreadDetail => {
      const prior = new Map(changes.map((change) => [change.id, change.from]));
      let touched = false;
      const messages = detail.messages.map((m) => {
        const from = prior.get(m.id);
        if (from === undefined || m.unread !== update.unread) {
          return m;
        }

        touched = true;
        return { ...m, unread: from };
      });

      if (!touched) {
        return detail;
      }

      return { ...detail, messages, unread: messages.some((m) => m.unread) };
    };

    const detail = detailState.value;
    if (detail.kind === "ready") {
      const next = updateDetail(detail.detail);
      if (next.detail !== detail.detail) {
        detailState.value = { kind: "ready", detail: next.detail };
        const key = detail.detail.key;
        undos.push(() => {
          const current = detailState.value;
          if (current.kind !== "ready" || current.detail.key !== key) {
            return false;
          }

          const reverted = revertDetail(current.detail, next.changes);
          if (reverted === current.detail) {
            return false;
          }

          detailState.value = { kind: "ready", detail: reverted };
          return true;
        });
      }
    }

    for (const [key, cached] of [...detailCache]) {
      const next = updateDetail(cached);
      if (next.detail !== cached) {
        detailCache.set(key, next.detail);
        undos.push(() => {
          const current = detailCache.get(key);
          if (current === undefined) {
            return false;
          }

          const reverted = revertDetail(current, next.changes);
          if (reverted === current) {
            return false;
          }

          detailCache.set(key, reverted);
          return true;
        });
      }
    }

    for (const [key, response] of [...cache]) {
      const next = updateList(response);
      if (next.response !== response) {
        cache.set(key, next.response);
        undos.push(() => {
          const current = cache.get(key);
          if (current === undefined) {
            return false;
          }

          const reverted = revertList(current, next.changes);
          if (reverted === current) {
            return false;
          }

          cache.set(key, reverted);
          return true;
        });
      }
    }

    const list = listState.value;
    if (list.kind === "ready") {
      const next = updateList(list.response);
      if (next.response !== list.response) {
        listState.value = { kind: "ready", response: next.response };
        undos.push(() => {
          const current = listState.value;
          if (current.kind !== "ready") {
            return false;
          }

          const reverted = revertList(current.response, next.changes);
          if (reverted === current.response) {
            return false;
          }

          listState.value = { kind: "ready", response: reverted };
          return true;
        });
      }
    }

    // Folder counts are adjusted by the delta actually applied after clamping
    // at zero, so reverting a failed action cannot invent an extra unread
    // message (e.g. mark-read from zero then fail stays zero).
    const currentFolders = folders.value;
    if (currentFolders !== null && folderDeltas.size > 0) {
      const applied: [number, number][] = [];
      const nextFolders = currentFolders.folders.map((f) => {
        const delta = folderDeltas.get(f.id);
        if (delta === undefined || delta === 0) {
          return f;
        }

        const unread = Math.max(0, f.unread + delta);
        if (unread === f.unread) {
          return f;
        }

        applied.push([f.id, unread - f.unread]);
        return { ...f, unread };
      });

      if (applied.length > 0) {
        folders.value = { ...currentFolders, folders: nextFolders };
        syncTitle();
        undos.push(() => {
          const current = folders.value;
          if (current === null) {
            return false;
          }

          let touched = false;
          const reverted = current.folders.map((f) => {
            const entry = applied.find(([id]) => id === f.id);
            if (entry === undefined) {
              return f;
            }

            const unread = Math.max(0, f.unread - entry[1]);
            if (unread === f.unread) {
              return f;
            }

            touched = true;
            return { ...f, unread };
          });

          if (!touched) {
            return false;
          }

          folders.value = { ...current, folders: reverted };
          syncTitle();
          return true;
        });
      }
    }

    if (undos.length === 0) {
      return null;
    }

    let reverted = false;
    return {
      revert: () => {
        if (reverted) {
          return false;
        }

        reverted = true;
        let changed = false;
        for (let i = undos.length - 1; i >= 0; i--) {
          if (undos[i]!()) {
            changed = true;
          }
        }

        return changed;
      },
    };
  };
  const unsubscribeReadState = readState.subscribe(applyReadState);

  // dropStaleCopies forgets the cached pages and conversations a changed hint
  // makes out of date, so the next visit reads them again.
  const dropStaleCopies = (folderIDs: ReadonlySet<number>, threadKeys: ReadonlySet<string>): void => {
    const broad = folderIDs.size === 0 && threadKeys.size === 0;
    for (const key of [...cache.keys()]) {
      if (broad || listMatchesFolder(routeOfCacheKey(key), folders.value, folderIDs)) {
        cache.delete(key);
      }
    }

    for (const [key, detail] of [...detailCache]) {
      if (broad || threadKeys.has(detail.key)) {
        detailCache.delete(key);
      }
    }
  };

  // refetchIfAffected refreshes the visible page or conversation only when the
  // changed hint names it (SPEC §14.3). Folders are compared by id, threads by
  // key, and an empty affected set means "everything" (a broad pass).
  const refetchIfAffected = (changed: { threads: readonly string[]; folders: readonly number[] }): void => {
    const current = route.value;
    const folderIDs = new Set(changed.folders);
    const threadKeys = new Set(changed.threads);
    const broad = folderIDs.size === 0 && threadKeys.size === 0;
    dropStaleCopies(folderIDs, threadKeys);

    if (current.threadKey !== undefined) {
      const affected =
        broad || threadKeys.has(current.threadKey) || detailMatchesFolder(current, folders.value, folderIDs);
      if (affected) {
        void loadDetail(current, false);
      }

      return;
    }

    // An empty folder tree means the first read raced the worker's sync; a
    // changed hint cannot match a folder it does not yet know about, so reload
    // the tree and the visible page instead of dropping the hint (037).
    if (folders.value !== null && folders.value.folders.length === 0) {
      void recoverFromEmptyFirstSync();
      return;
    }

    const affected = broad || listMatchesFolder(current, folders.value, folderIDs);
    if (affected) {
      void loadList(current, false);
    }
  };

  // refreshSentAndDrafts invalidates the Sent and Drafts cache entries and
  // reloads the visible one, so a delivered send files into view (027).
  const refreshSentAndDrafts = (): void => {
    for (const key of [...cache.keys()]) {
      if (key.startsWith("sent|") || key.startsWith("drafts|")) {
        cache.delete(key);
      }
    }

    if (route.value.view === "sent" || route.value.view === "drafts") {
      void loadList(route.value, false);
    }
  };

  // handleSendEvent reacts to a `send` transition (027, SPEC §12.3, §18). A
  // `failed` event is a toast whose Open draft reopens the retained store; the
  // closed code selects the recovery wording, never the server's raw text (P2).
  // A `sent` event confirms delivery and refreshes Sent/Drafts with no second
  // toast, because the arm-time toast already showed "Message sent."
  const handleSendEvent = (payload: {
    state?: string;
    message?: string;
    send_id?: string;
    code?: string;
    draft?: { message_id?: string; uid?: number; uidValidity?: number };
  } | null): void => {
    if (payload === null) {
      return;
    }

    if (payload.state === "sent") {
      if (payload.send_id !== undefined) {
        retainedSends.delete(payload.send_id);
      }

      refreshSentAndDrafts();

      return;
    }

    if (payload.state !== "failed") {
      return;
    }

    // The closed code wins over the server's message: an auth refusal says
    // sending is blocked (sign-in untouched, §18), every other known code has its
    // own short wording, and a code this build does not know shows the server's
    // already-safe text (P2). No raw SMTP text reaches the user.
    const message = sendFailureMessage(payload.code, payload.message);
    const sendID = payload.send_id;
    // The failure event carries the draft copy the send left behind, so Open
    // draft reopens it on that copy rather than a stale identity (027 B3).
    const identity = draftIdentityOf(payload.draft);
    const canReopen = sendID !== undefined && retainedSends.has(sendID);
    showToast(message, {
      tone: "error",
      ...(canReopen && sendID !== undefined
        ? { action: { label: strings.toast.openDraft, run: () => reopenRetained(sendID, identity) } }
        : {}),
      // An SMTP-auth refusal has a path to the fix: Settings' Accounts section
      // holds the separate sending password (037, SPEC §5.6).
      ...(payload.code === "smtp_auth"
        ? { action: { label: strings.toast.updateCredentials, run: () => void showRoute({ view: "settings", tab: "accounts", page: 1 }) } }
        : {}),
    });

    refreshSentAndDrafts();
  };

  // handleEvent dispatches one §14.3 event. A malformed payload is ignored rather
  // than thrown: events are hints and one bad frame must not break the stream.
  const handleEvent = (type: string, data: string): void => {
    switch (type) {
      case "counts": {
        const payload = parseJSON<{ folders?: { id: number; total: number; unread: number }[] }>(data);
        if (payload?.folders !== undefined) {
          applyCounts(payload.folders);
        }

        return;
      }
      case "changed": {
        const payload = parseJSON<{ threads?: string[]; folders?: number[] }>(data);
        if (payload !== null) {
          refetchIfAffected({ threads: payload.threads ?? [], folders: payload.folders ?? [] });
        }

        return;
      }
      case "sync": {
        const payload = parseJSON<{ phase: string; done: number; total: number; folder?: string }>(data);
        if (payload === null) {
          return;
        }

        if (payload.phase === "done") {
          syncProgress.value = null;
          // The first sign-in read can race the worker's initial sync: the
          // folder tree can come back empty, or populate while the list answers
          // empty or syncing. Once the first sync finishes, reload the tree and
          // the visible page so the mail appears without a manual refresh (037,
          // SPEC §8.1).
          void reconcileFirstSync();
        } else {
          syncProgress.value = {
            phase: payload.phase,
            done: payload.done,
            total: payload.total,
            ...(payload.folder !== undefined && payload.folder !== "" ? { folder: payload.folder } : {}),
          };
        }

        return;
      }
      case "action_failed": {
        const payload = parseJSON<{ action_id?: string; message?: string }>(data);
        const message = payload?.message ?? strings.actions.failed;
        // The worker publishes this before the HTTP response reaches the acting
        // tab, so an in-flight action's own failure is toasted by performAction
        // instead; other tabs (or a later event) still get the toast. The
        // refresh runs either way so the screen returns to the truth.
        if (inFlight === 0) {
          showToast(message, { tone: "error" });
        } else {
          // Hold it until the reply arrives: a delete answers 200 before the
          // worker runs, so its failure cannot be replaced by an HTTP error.
          pendingFailures.push({ id: payload?.action_id ?? "", message });
        }

        // A failed draft discard carries no action id; release its hidden row
        // before the reload so the server's copy shows again.
        if (payload?.action_id === undefined || payload.action_id === "") {
          recoverFailedDiscards();
        }

        void refresh();

        return;
      }
      case "send": {
        const payload = parseJSON<{
          state?: string;
          message?: string;
          send_id?: string;
          code?: string;
          draft?: { message_id?: string; uid?: number; uidValidity?: number };
        }>(data);
        handleSendEvent(payload);

        return;
      }
      case "search_more": {
        // 029 publishes the query as typed. The server-pass hits are now in the
        // cache, so the notice drops and one refetch shows them (SPEC §14.3,
        // §11.2). A pass that merged nothing (`merged` false) still ends the
        // notice, but there is nothing new to show, so it refetches nothing and
        // cannot re-arm a pass. A notice for another query, or for a route the
        // user has left, refetches nothing (030 plan §4).
        const payload = parseJSON<{ query?: string; merged?: boolean }>(data);
        if (payload?.query === undefined) {
          return;
        }

        const current = route.value;
        if (current.view !== "search" || current.threadKey !== undefined || current.query !== payload.query) {
          return;
        }

        searchPassesFinished++;
        clearSearchNotice();
        if (payload.merged === false) {
          // Cached answers for this query still say `searching`; drop that so a
          // Back to them does not raise the notice again.
          for (const [key, hit] of [...cache.entries()]) {
            if (key.startsWith(`search:${payload.query}|`) && hit.searching === true) {
              setCache(key, { ...hit, searching: false });
            }
          }

          return;
        }

        for (const key of [...cache.keys()]) {
          if (key.startsWith(`search:${payload.query}|`)) {
            cache.delete(key);
          }
        }

        void loadList(current, false, true);

        return;
      }
      case "signed_out": {
        eventSource?.close();
        eventSource = undefined;
        signedOutOnce();

        return;
      }
    }
  };

  // reconcileFirstSync reloads the folder tree and the visible page after the
  // first sync finishes. Either the tree or the list can have raced the worker,
  // so re-reading both converges without waiting for another event.
  const reconcileFirstSync = async (): Promise<void> => {
    if (signedOutState) {
      return;
    }

    await reloadFolders();

    if (signedOutState || isScreenView(route.value.view)) {
      return;
    }

    await refresh();
  };

  // recoverFromEmptyFirstSync repairs a changed hint that arrived while the
  // folder tree was still empty: an empty tree cannot match a folder id.
  const recoverFromEmptyFirstSync = async (): Promise<void> => {
    if (folders.value === null || folders.value.folders.length > 0) {
      return;
    }

    await reconcileFirstSync();
  };

  // reconcileAfterStreamOpen closes the gap between the first HTTP reads and
  // the event stream: a sync that finished in that window published its `done`
  // frame before the subscription existed. Re-reading the tree and the visible
  // page on open makes that state converge without waiting for another event.
  const reconcileAfterStreamOpen = async (): Promise<void> => {
    if (signedOutState || eventSource === undefined) {
      return;
    }

    await reconcileFirstSync();
  };

  let startSettled = false;
  let streamOpenedBeforeStart = false;

  // connectEvents opens the stream once (020, plan §3): subscribe in start,
  // dispose on unmount, never per render.
  const connectEvents = (): void => {
    if (deps.eventSource === undefined || eventSource !== undefined) {
      return;
    }

    const source = deps.eventSource("/api/events");
    eventSource = source;

    for (const name of Object.values(eventNames)) {
      source.addEventListener(name, (ev) => handleEvent(name, ev.data));
    }

    // The stream's open/error events are the backend reachability signal the
    // top-bar light reports (velo-47r). EventSource reconnects on its own, so
    // no timer or extra health probe is needed.
    source.addEventListener("open", () => {
      connection.value = "connected";
      if (startSettled) {
        void reconcileAfterStreamOpen();
      } else {
        streamOpenedBeforeStart = true;
      }
    });
    source.addEventListener("error", () => {
      connection.value = "disconnected";
    });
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
      readyListKey = null;
      listState.value = { kind: "syncing", message: apiErr.message ?? "" };
      return;
    }

    readyListKey = null;
    listState.value = { kind: "error", message: apiErr.message ?? "" };
  };

  const handleDetailError = (err: unknown, key: string): void => {
    if (isSignedOut(err)) {
      signedOutOnce();
      return;
    }

    const apiErr = err as Partial<ApiError>;

    // A failed background revalidation of the conversation being read keeps it
    // on screen: replacing it with an error unmounts the view and loses the
    // reader's place (velo-0l0). A transient failure (network, 5xx) is not worth
    // that; a 404 means the thread is gone, so it still replaces the view.
    const transient = apiErr.status === undefined || apiErr.status >= 500;
    if (transient && showingDetail(key)) {
      if (apiErr.code !== "syncing") {
        showToast(strings.conversation.refreshFailed, { tone: "error" });
      }

      return;
    }

    if (apiErr.status === 503 && apiErr.code === "syncing") {
      detailState.value = { kind: "syncing", message: apiErr.message ?? "" };
      return;
    }

    detailState.value = { kind: "error", message: apiErr.message ?? "" };
  };

  // prefetch reads a row's conversation into the detail cache without marking it
  // read (034 plan §4.5). It runs only on pointer hover, after a 150 ms dwell
  // on the injected clock; leaving, unmount, a route/action change, a modal or a
  // drag cancels it before it fires. A cached or in-flight key is skipped, and
  // failures stay silent (404/503), except a 401 that signs out once.
  const schedulePrefetch = (threadKey: string): void => {
    cancelPrefetch();
    if (
      signedOutState ||
      dragKeys.value !== null ||
      route.value.threadKey === threadKey ||
      pickerOpen.value ||
      helpOpen.value
    ) {
      return;
    }

    const current = route.value;
    if (isScreenView(current.view)) {
      return;
    }

    const query = detailQueryFor(current);
    const key = detailKey(threadKey, query);
    if (detailCache.has(key) || prefetchesInFlight.has(key)) {
      return;
    }

    prefetchTimer = deps.clock.setTimeout(() => {
      prefetchTimer = undefined;
      if (signedOutState || detailCache.has(key) || prefetchesInFlight.has(key)) {
        return;
      }

      prefetchesInFlight.add(key);
      deps.api
        .thread(threadKey, { ...query, prefetch: true })
        .then((detail) => {
          prefetchesInFlight.delete(key);
          if (signedOutState) {
            return;
          }

          const canonicalKey = detail.key !== "" ? detail.key : threadKey;
          detailCache.set(key, detail);
          detailCache.set(detailKey(canonicalKey, query), detail);
          prefetchedDetails.add(key);
          prefetchedDetails.add(detailKey(canonicalKey, query));
        })
        .catch((err: unknown) => {
          prefetchesInFlight.delete(key);
          if (isSignedOut(err)) {
            signedOutOnce();
          }
          // Every other prefetch failure is silent: a hover is not a request
          // the person made, so it never toasts or replaces the screen.
        });
    }, prefetchDelayMs);
  };

  const cancelPrefetch = (): void => {
    if (prefetchTimer !== undefined) {
      deps.clock.clearTimeout(prefetchTimer);
      prefetchTimer = undefined;
    }
  };

  // detailQueryFor builds the same view/folder the list uses, so an open from
  // Spam or a folder scopes the detail request too (plan §4.4). A settings route
  // never opens a conversation, so it is not reachable here.
  const detailQueryFor = (current: Route): ThreadDetailQuery => {
    const base = { view: current.view as ViewKind } as const;
    if (current.view !== "folder") {
      return base;
    }

    const resolved = resolveFolderId(current.folderName, folders.value);
    return resolved === undefined ? base : { ...base, folder: resolved };
  };

  // showingDetail reports whether the conversation area already renders this
  // thread. A background revalidation (a changed hint, a refresh) then keeps it
  // on screen instead of flashing the loading state, which would unmount the
  // view and its message frames and throw the reader back to the top (velo-0l0).
  const showingDetail = (key: string): boolean => {
    const shown = detailState.value;
    return shown.kind === "ready" && shown.detail.key === key;
  };

  const loadDetail = async (current: Route, useCache: boolean): Promise<ThreadDetail | null> => {
    const key = current.threadKey;
    if (key === undefined) {
      return null;
    }

    const query = detailQueryFor(current);
    const cacheKey = detailKey(key, query);

    // Any cached hit paints immediately, prefetched or not. A genuine open of a
    // prefetched entry still issues the normal non-prefetch GET (which marks it
    // read, SPEC §15.4) and refreshes the cache when it lands; only a
    // non-prefetched hit short-circuits with no request (034 plan §4.5).
    const cached = useCache ? detailCache.get(cacheKey) : undefined;
    if (cached !== undefined) {
      detailState.value = { kind: "ready", detail: cached };
      if (!prefetchedDetails.has(cacheKey)) {
        return null;
      }
    } else if (!showingDetail(key)) {
      detailState.value = { kind: "loading" };
    }

    const gen = generation;

    // Re-reading the conversation on screen must not mark it read, or a Mark
    // unread or an Undo made here or in another tab would not survive it. Mail
    // that arrived since it was shown still is, but marking covers the whole
    // conversation, so not while something already shown is unread.
    const shown = detailState.value;
    const known =
      !useCache && shown.kind === "ready" && shown.detail.key === key
        ? new Set(shown.detail.messages.map(identityOf))
        : null;
    let marking = known === null;

    try {
      let detail = await deps.api.thread(key, marking ? query : { ...query, prefetch: true });
      const unread = detail.messages.filter((m) => m.unread);
      if (known !== null && generation === gen && unread.length > 0 && unread.every((m) => !known.has(identityOf(m)))) {
        marking = true;
        detail = await deps.api.thread(key, query);
      }

      if (generation !== gen) {
        return null;
      }

      // 029 answers a merged/renamed key with the conversation's canonical key.
      // The SPA's job (SPEC §14.1) is to put that key in the URL: replace, not
      // refetch, so the detail already fetched renders and bookmarks survive
      // (030 plan §3 decision 5).
      const canonicalKey = detail.key !== "" ? detail.key : key;
      // A normal read supersedes its prefetch: later opens use the cache.
      prefetchedDetails.delete(cacheKey);
      prefetchedDetails.delete(detailKey(canonicalKey, query));
      detailCache.set(cacheKey, detail);
      detailCache.set(detailKey(canonicalKey, query), detail);
      // Left unread by a non-marking read: treated like a prefetch, so the next
      // open marks it.
      if (!marking && detail.unread) {
        prefetchedDetails.add(cacheKey);
        prefetchedDetails.add(detailKey(canonicalKey, query));
      }

      if (canonicalKey !== key) {
        const nextRoute: Route = { ...current, threadKey: canonicalKey };
        route.value = nextRoute;
        applying = true;
        try {
          deps.navigation.replace(formatRoute(nextRoute));
        } finally {
          applying = false;
        }
      }

      // A revalidation that returns the same conversation keeps the object the
      // view already renders, so nothing re-renders under the reader.
      const shown = detailState.value;
      if (shown.kind === "ready" && sameDetail(shown.detail, detail)) {
        return detail;
      }

      detailState.value = { kind: "ready", detail };
      return detail;
    } catch (err) {
      if (generation !== gen) {
        return null;
      }

      handleDetailError(err, key);
      return null;
    }
  };

  const queryFor = (current: Route): Parameters<ApiClient["threads"]>[0] => {
    // A settings route is a shell screen, never a list: applyRoute branches
    // before this is reached, so this cast is safe (031).
    const base = { view: current.view as ViewKind, page: current.page, size: pageSize() } as const;
    if (current.view === "search") {
      // The query always travels with the request; the server refuses a blank q
      // (029), so a search route never reaches here without one.
      return { ...base, q: current.query ?? "" };
    }

    if (current.view !== "folder") {
      return base;
    }

    // Resolve the folder name to its id against the loaded list. loadList
    // short-circuits an unknown name (below) before this is reached, so a
    // resolved id is present here for every folder request actually sent.
    const resolved = resolveFolderId(current.folderName, folders.value);
    return resolved === undefined ? base : { ...base, folder: resolved };
  };

  // setSearchNotice drives the "Searching older mail…" notice (030, SPEC
  // §11.2). It never refetches on its deadline: the deadline just stops the
  // claim, so a silent pass can never look complete indefinitely.
  const clearSearchNotice = (): void => {
    if (searchNoticeTimer !== undefined) {
      deps.clock.clearTimeout(searchNoticeTimer);
      searchNoticeTimer = undefined;
    }

    searching.value = false;
  };

  const setSearchNotice = (active: boolean): void => {
    if (!active) {
      clearSearchNotice();
      return;
    }

    if (searchNoticeTimer !== undefined) {
      deps.clock.clearTimeout(searchNoticeTimer);
    }

    searching.value = true;
    searchNoticeTimer = deps.clock.setTimeout(() => {
      searchNoticeTimer = undefined;
      searching.value = false;
    }, searchNoticeDeadlineMs);
  };

  // searchPassesFinished counts `search_more` events for the current query. The
  // event stream can overtake the HTTP answer that started the pass, and a
  // no-op pass publishes only once, so a late `searching` must not be believed.
  let searchPassesFinished = 0;

  // A list read that overlaps an action may have been answered from before the
  // action applied, so these counts tell performAction to read the page again.
  let listReadsStarted = 0;
  let listReadsPending = 0;

  // loadList fetches the current page. `merged` marks the one refetch that shows
  // a finished server pass: the server answers every search request with
  // `searching` while it submits another pass, but this answer is the merged
  // result and the pass is already done, so it must not re-raise the notice.
  const loadList = async (current: Route, useCache: boolean, merged = false): Promise<void> => {
    const key = cacheKey(current, pageSize(), conversationView());

    // An unknown folder name (a stale or hand-edited URL) has nothing to fetch:
    // show the empty state rather than sending an invalid `view=folder` request
    // the server would reject (plan §2.3).
    if (current.view === "folder" && resolveFolderId(current.folderName, folders.value) === undefined) {
      readyListKey = key;
      listState.value = { kind: "ready", response: { total: 0, items: [] } };
      return;
    }

    if (useCache) {
      const hit = cache.get(key);
      if (hit !== undefined) {
        // Touch for LRU, then render without a request (Back is instant).
        setCache(key, hit);
        readyListKey = key;
        listState.value = { kind: "ready", response: hit };
        if (current.view === "search") {
          setSearchNotice(hit.searching === true);
        }

        return;
      }
    }

    const gen = generation;
    const seq = (sequences.get(key) ?? 0) + 1;
    sequences.set(key, seq);
    if (!(listState.value.kind === "ready" && readyListKey === key)) {
      readyListKey = null;
      listState.value = { kind: "loading" };
    }

    const passesBefore = searchPassesFinished;
    listReadsStarted++;
    listReadsPending++;

    try {
      const response = await deps.api.threads(queryFor(current));
      // Drop a response for a route we have since left (a fast Inbox→Starred
      // click must never render Inbox mail under Starred), or one superseded by
      // a newer request for the same page.
      if (generation !== gen || sequences.get(key) !== seq) {
        return;
      }

      const passFinished = merged || searchPassesFinished !== passesBefore;
      const answer = passFinished && response.searching === true ? { ...response, searching: false } : response;
      const shown = withoutPendingDiscards(key, answer);
      setCache(key, shown);
      readyListKey = key;
      listState.value = { kind: "ready", response: shown };
      if (current.view === "search") {
        // The notice follows the answer: `searching` raises it, a later answer
        // without it (the merge is done) drops it (030 plan §3). The refetch after
        // `search_more` is the merge itself, so it never raises the notice.
        setSearchNotice(shown.searching === true);
      }
    } catch (err) {
      if (generation !== gen || sequences.get(key) !== seq) {
        return;
      }

      handleError(err);
    } finally {
      listReadsPending--;
    }
  };

  // applying suppresses the path subscription while showRoute drives it itself,
  // so a programmatic push does not double-load.
  let applying = false;

  const applyRoute = async (next: Route, useCache: boolean): Promise<void> => {
    generation++;
    cancelPrefetch();

    // Leaving a search (or changing the query) ends any notice at once, so a
    // stale one never outlives the results it described (030 plan §3).
    const previous = route.value;
    if (next.view !== "search" || previous.view !== "search" || previous.query !== next.query) {
      clearSearchNotice();
    }

    route.value = next;
    syncTitle();

    // Navigating from the drawer closes it (below 768 px); the wide rail is not
    // affected. A person picked a destination, so the overlay has done its job
    // (033, SPEC §15.9).
    drawerOpen.value = false;

    // Announce a *view* change (not a page step) in the polite live region, so a
    // screen reader follows the navigation without the title or a toast
    // (033, SPEC §15.8). A page step within one view is silent.
    if (viewIdentity(previous) !== viewIdentity(next)) {
      announce.value = viewLabel(next);
    }

    // A route change to another page clears a transient selection (it belonged
    // to the page we left); the open/back paths re-set a specific index after
    // (032 plan §1, §4).
    if (next.threadKey === undefined && formatRoute(previous) !== formatRoute(next)) {
      selection.value = new Set();
      selectionAnchor = null;
    }

    // Settings and status are shell screens, not lists: they load no threads.
    if (isScreenView(next.view)) {
      readyListKey = null;
      listState.value = { kind: "ready", response: { total: 0, items: [] } };
      return;
    }

    if (next.threadKey !== undefined) {
      const opened = await loadDetail(next, useCache);
      // Opening a conversation marks it read through the normal action path,
      // once per navigation. A prefetch, refresh or failed load never reaches
      // here with a ready detail, and a later Mark unread is not undone by a
      // re-render because this runs only for the navigation itself.
      if (opened !== null && opened.unread) {
        void performAction({
          op: "mark_read",
          ...baseRequest(route.value, folders.value, [opened.key]),
        });
      }

      return;
    }

    await loadList(next, useCache);
    // After a fresh page loads, the first row is the roving-focus target, so the
    // tab order always has exactly one tabbable row (SPEC §15.8).
    activeIndex.value = listItems().length > 0 ? 0 : -1;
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

    // Follow both breakpoints so the menu button and drawer stay in step when
    // the window is resized across either crossing (033, SPEC §15.9). The
    // subscription lives with the store and is removed on dispose, so no
    // listener outlives the mount.
    unsubscribeViewport = deps.viewport?.subscribe((next) => {
      narrow.value = next.narrow;
      rail.value = next.rail;
      // Leaving the narrow breakpoint closes any open drawer; the wide rail
      // takes over from the override.
      if (!next.narrow) {
        drawerOpen.value = false;
      }
    });

    // Open the §14.3 stream before the first load so an early `changed` is not
    // missed; a missing factory (older tests) simply runs without events.
    connectEvents();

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
    startSettled = true;
    if (streamOpenedBeforeStart) {
      streamOpenedBeforeStart = false;
      void reconcileAfterStreamOpen();
    }
  };

  const refresh = async (): Promise<void> => {
    if (route.value.threadKey !== undefined) {
      await loadDetail(route.value, false);
      return;
    }

    await loadList(route.value, false);
  };

  // inFlight counts actions this tab has sent but not yet seen an HTTP outcome
  // for. The worker publishes action_failed synchronously *before* the HTTP
  // response arrives, so the acting tab cannot correlate it by action_id; it
  // suppresses the duplicate toast while an action is in flight instead (plan
  // review note). The refresh still runs.
  let inFlight = 0;
  // pendingFailures holds action_failed events seen while an action is in
  // flight, so a reply can claim its own error (velo-e1m: an async delete
  // answers 200, leaving the event as its only failure signal).
  let pendingFailures: { id: string; message: string }[] = [];

  const applyOptimistic = (req: ActionRequest): void => {
    const keys = new Set(req.threads ?? []);
    const ids = new Set(req.messages ?? []);
    const removes =
      req.op === "archive" ||
      req.op === "delete" ||
      req.op === "delete_forever" ||
      req.op === "move" ||
      req.op === "not_spam" ||
      req.op === "empty_trash" ||
      req.op === "empty_junk";
    const empties = req.op === "empty_trash" || req.op === "empty_junk";

    const matchesThread = (key: string): boolean => empties || keys.has(key);
    const matchesMessage = (id: number, threadKey: string): boolean => empties || ids.has(id) || keys.has(threadKey);

    const list = listState.value;
    if (list.kind !== "ready" || !removes) {
      return;
    }

    const items = list.response.items.filter(
      (item) => !("key" in item ? matchesThread(item.key) : matchesMessage(item.id, item.threadKey)),
    );
    const removed = list.response.items.length - items.length;
    listState.value = {
      kind: "ready",
      response: { total: Math.max(0, list.response.total - removed), items },
    };
    // After an optimistic removal, drop gone keys so the toolbar count never
    // names mail that has left the page (034 plan §5).
    const present = new Set(items.map(rowKey));
    const kept = [...selection.value].filter((key) => present.has(key));
    if (kept.length !== selection.value.size) {
      selection.value = new Set(kept);
    }
  };

  // applyStar shows a star or unstar in every view this tab holds, not only the
  // visible one, and returns how to take it back.
  const applyStar = (req: ActionRequest): (() => void) => {
    const starred = req.op === "star";
    const keys = new Set(req.threads ?? []);
    const ids = new Set(req.messages ?? []);
    // The keys of conversations named by message id, and whether each still has
    // a star, as far as the loaded conversations say.
    const stillStarred = new Map<string, boolean>();
    const undos: (() => void)[] = [];

    const patchDetail = (detail: ThreadDetail): ThreadDetail => {
      const whole = keys.has(detail.key);
      if (!whole && !detail.messages.some((m) => ids.has(m.id))) {
        return detail;
      }

      // Star marks the newest message only; unstar clears them all (SPEC §8.4).
      const newest = detail.messages.length - 1;
      const messages = detail.messages.map((m, i) =>
        ids.has(m.id) || (whole && (!starred || i === newest)) ? { ...m, starred } : m,
      );
      const any = starred || messages.some((m) => m.starred);
      stillStarred.set(detail.key, any);
      return { ...detail, messages, starred: any };
    };

    for (const [key, cached] of [...detailCache]) {
      const next = patchDetail(cached);
      if (next !== cached) {
        detailCache.set(key, next);
        undos.push(() => {
          if (detailCache.get(key) === next) {
            detailCache.set(key, cached);
          } else {
            detailCache.delete(key);
          }
        });
      }
    }

    const detail = detailState.value;
    if (detail.kind === "ready") {
      const patched = patchDetail(detail.detail);
      if (patched !== detail.detail) {
        const next: DetailState = { kind: "ready", detail: patched };
        detailState.value = next;
        undos.push(() => {
          if (detailState.value === next) {
            detailState.value = detail;
          }
        });
      }
    }

    // Unstarring whole conversations takes them out of the Starred view. Any
    // other change to its membership is the server's to answer.
    const patchPage = (response: ThreadsResponse, inStarred: boolean): ThreadsResponse => {
      let touched = false;
      const items = response.items.flatMap((item) => {
        const thread = "key" in item;
        const threadKey = thread ? item.key : item.threadKey;
        const hit = keys.has(threadKey) || (thread ? stillStarred.has(item.key) : ids.has(item.id));
        if (!hit) {
          return [item];
        }

        touched = true;
        if (inStarred && !starred && keys.has(threadKey)) {
          return [];
        }

        return [{ ...item, starred: thread ? (stillStarred.get(item.key) ?? starred) : starred }];
      });
      if (!touched) {
        return response;
      }

      return { ...response, total: Math.max(0, response.total - (response.items.length - items.length)), items };
    };

    for (const [key, cached] of [...cache]) {
      const inStarred = key.startsWith("starred|");
      // A cached Starred page cannot be given a row it never had, so it is read
      // again on the next visit.
      const next = inStarred && (starred || ids.size > 0) ? undefined : patchPage(cached, inStarred);
      if (next === cached) {
        continue;
      }

      if (next === undefined) {
        cache.delete(key);
      } else {
        cache.set(key, next);
      }

      undos.push(() => {
        if (cache.get(key) === next) {
          cache.set(key, cached);
        } else {
          cache.delete(key);
        }
      });
    }

    const list = listState.value;
    if (list.kind === "ready") {
      const response = patchPage(list.response, route.value.view === "starred");
      if (response !== list.response) {
        const next: ListState = { kind: "ready", response };
        const selected = selection.value;
        listState.value = next;
        const present = new Set(response.items.map(rowKey));
        selection.value = new Set([...selected].filter((key) => present.has(key)));
        undos.push(() => {
          if (listState.value === next) {
            listState.value = list;
            selection.value = selected;
          }
        });
      }
    }

    return () => {
      for (const undo of undos) {
        undo();
      }
    };
  };

  const isDeleteAction = (op: ActionKind): boolean =>
    op === "delete" || op === "delete_forever" || op === "empty_trash" || op === "empty_junk";

  // deleteSnapshot captures the pre-delete screen so a failed delete can put
  // the row and an open conversation back immediately (velo-e1m). It also keeps
  // the page cache in step: returning from a conversation reads the cached list,
  // so a deleted row must leave both the visible list and the cache.
  const applyOptimisticDelete = (
    req: ActionRequest,
  ): {
    list: ListState;
    detail: DetailState;
    active: number;
    selection: ReadonlySet<string>;
    cache: Map<string, ThreadsResponse>;
  } => {
    const snapshot = {
      list: listState.value,
      detail: detailState.value,
      active: activeIndex.value,
      selection: selection.value,
      cache: new Map(cache),
    };

    applyOptimistic(req);

    // Drop the deleted rows from cached list pages too, so Back is instant and
    // does not resurrect what the optimistic removal just hid. An empty action
    // applies to the current role view only, never to every cached page.
    for (const [key, response] of cache) {
      if ((req.op === "empty_trash" || req.op === "empty_junk") && !key.startsWith(`${req.view}|`)) {
        continue;
      }

      const items = response.items.filter((item) => {
        if (req.op === "empty_trash" || req.op === "empty_junk") {
          return false;
        }

        if ("key" in item) {
          return !(req.threads ?? []).includes(item.key);
        }

        return !(req.messages ?? []).includes(item.id) && !(req.threads ?? []).includes(item.threadKey);
      });
      if (items.length !== response.items.length) {
        setCache(key, { ...response, total: Math.max(0, response.total - (response.items.length - items.length)), items });
      }
    }

    if (route.value.threadKey !== undefined) {
      backToList();
    }

    return snapshot;
  };

  // activeDiscards are draft rows hidden by a discard, keyed by the draft's
  // Message-ID (velo-r6u), with the cached page keys that held them. A draft's
  // Message-ID is the one identity that survives its saves (each save appends a
  // new copy with a new row id and UID) and that a Drafts row exposes, so a draft
  // reopened from the list and one composed this session are hidden the same way.
  // The server answers 204 when a delete is only queued, so the worker may
  // still be deleting after the HTTP call succeeds: a list reload in that
  // window must not bring the row back. A marker is in flight until the
  // HTTP delete settles; a settled one is kept for a grace window and then
  // expires, because a discard can succeed without deleting (the copy changed or
  // vanished, so the worker leaves it alone) and the row must not stay hidden
  // forever. Settled markers expire on the injected Clock; in-flight markers
  // are never evicted.
  const discardGraceMs = 30_000;
  type DiscardMarker = { readonly keys: readonly string[]; settled: boolean; timer: number | undefined };
  const activeDiscards = new Map<string, DiscardMarker>();

  const dropDiscard = (messageId: string): void => {
    const marker = activeDiscards.get(messageId);
    if (marker?.timer !== undefined) {
      deps.clock.clearTimeout(marker.timer);
    }

    activeDiscards.delete(messageId);
  };

  const clearDiscards = (): void => {
    for (const messageId of [...activeDiscards.keys()]) {
      dropDiscard(messageId);
    }
  };

  type HiddenRow = { readonly item: MessageSummary; readonly index: number };
  const isRowFor = (item: ThreadSummary | MessageSummary, messageId: string): item is MessageSummary =>
    !("key" in item) && item.messageId === messageId;

  // filteredPages are the cache keys a freshly fetched page was stored under
  // after a hidden row was filtered out of it. Those pages are stale once the
  // hiding ends (the server may have kept the row), so expiry and recovery drop
  // them along with the pages the discard itself hid the row from.
  const filteredPages = new Set<string>();

  // withoutPendingDiscards drops rows whose discard is still held hidden from a
  // freshly fetched page, noting the cache key it will be stored under.
  const withoutPendingDiscards = (key: string, response: ThreadsResponse): ThreadsResponse => {
    if (activeDiscards.size === 0) {
      return response;
    }

    const items = response.items.filter(
      (item) => "key" in item || item.messageId === undefined || !activeDiscards.has(item.messageId),
    );
    if (items.length === response.items.length) {
      return response;
    }

    filteredPages.add(key);
    return { ...response, total: Math.max(0, response.total - (response.items.length - items.length)), items };
  };

  const dropFilteredPages = (): void => {
    for (const key of filteredPages) {
      cache.delete(key);
    }

    filteredPages.clear();
  };

  const hideRow = (
    response: ThreadsResponse,
    messageId: string,
  ): { response: ThreadsResponse; hidden: HiddenRow | null } => {
    const index = response.items.findIndex((item) => isRowFor(item, messageId));
    const item = response.items[index];
    if (item === undefined || "key" in item) {
      return { response, hidden: null };
    }

    return {
      response: { ...response, total: Math.max(0, response.total - 1), items: response.items.filter((_, i) => i !== index) },
      hidden: { item, index },
    };
  };

  const unhideRow = (response: ThreadsResponse, hidden: HiddenRow, messageId: string): ThreadsResponse => {
    if (response.items.some((item) => isRowFor(item, messageId))) {
      return response;
    }

    const items = [...response.items];
    items.splice(Math.min(hidden.index, items.length), 0, hidden.item);
    return { ...response, total: response.total + 1, items };
  };

  // adjustFolderTotal moves a folder's message total, clamped at zero; it returns
  // the delta actually applied so a rollback inverts exactly that.
  const adjustFolderTotal = (folderID: number, delta: number): number => {
    const current = folders.value;
    const folder = current?.folders.find((f) => f.id === folderID);
    if (current === null || folder === undefined) {
      return 0;
    }

    const total = Math.max(0, folder.total + delta);
    if (total === folder.total) {
      return 0;
    }

    folders.value = { ...current, folders: current.folders.map((f) => (f.id === folderID ? { ...f, total } : f)) };
    return total - folder.total;
  };

  // discardDraftRow is the list side of a draft discard (velo-9fc). The compose
  // window has already closed; this hides the draft's row from the visible page,
  // every cached page and the Drafts count right away, and returns the callback
  // the background delete reports to. A failure puts the row back where it was;
  // a success keeps it hidden. The row is found by the draft's Message-ID
  // (velo-r6u), so a draft composed or autosaved this session is hidden as well
  // as one reopened from the list. A draft whose row is on no loaded page has
  // nothing to hide, so its lists are reloaded once the delete lands.
  const discardDraftRow = (messageId: string): ((ok: boolean) => void) => {
    const hiddenInCache = new Map<string, HiddenRow>();
    for (const [key, response] of cache) {
      const next = hideRow(response, messageId);
      if (next.hidden !== null) {
        cache.set(key, next.response);
        hiddenInCache.set(key, next.hidden);
      }
    }

    const visibleKey = cacheKey(route.value, pageSize(), conversationView());
    let hiddenVisible: HiddenRow | null = null;
    const list = listState.value;
    if (list.kind === "ready") {
      const next = hideRow(list.response, messageId);
      if (next.hidden !== null) {
        hiddenVisible = next.hidden;
        listState.value = { kind: "ready", response: next.response };
        // Drop a selection that named the vanished row, as the other removals do.
        const present = new Set(next.response.items.map(rowKey));
        const kept = [...selection.value].filter((key) => present.has(key));
        if (kept.length !== selection.value.size) {
          selection.value = new Set(kept);
        }
      }
    }

    // The draft counted in its own folder's total, whichever list showed it.
    const folderID = (hiddenVisible ?? [...hiddenInCache.values()][0])?.item.folder.id;
    const applied = folderID === undefined ? 0 : adjustFolderTotal(folderID, -1);

    const nothingHidden = hiddenVisible === null && hiddenInCache.size === 0;
    activeDiscards.set(messageId, { keys: [...hiddenInCache.keys()], settled: false, timer: undefined });

    return (ok) => {
      // A worker failure event may already have recovered this discard, reloading
      // the lists and counts: nothing is left to roll back or to keep hidden.
      const marker = activeDiscards.get(messageId);
      if (marker === undefined) {
        return;
      }

      if (ok) {
        // Queued, not necessarily done (204): keep the row hidden through the
        // grace window, then let the server's truth decide.
        marker.settled = true;
        marker.timer = deps.clock.setTimeout(() => expireDiscard(messageId), discardGraceMs);
        if (nothingHidden) {
          refreshSentAndDrafts();
        }

        return;
      }

      dropDiscard(messageId);
      // Pages fetched meanwhile were filtered of this row, which the server keeps.
      dropFilteredPages();

      for (const [key, hidden] of hiddenInCache) {
        const cached = cache.get(key);
        if (cached !== undefined) {
          cache.set(key, unhideRow(cached, hidden, messageId));
        }
      }

      const now = listState.value;
      if (hiddenVisible !== null && now.kind === "ready" && cacheKey(route.value, pageSize(), conversationView()) === visibleKey) {
        listState.value = { kind: "ready", response: unhideRow(now.response, hiddenVisible, messageId) };
      }

      if (folderID !== undefined && applied !== 0) {
        adjustFolderTotal(folderID, -applied);
      }
    };
  };

  // refetchFoldersQuietly refreshes the folder counts; a failure leaves them as
  // they are, since a count is not worth an error state.
  const refetchFoldersQuietly = (): void => {
    void deps.api.folders().then(
      (next) => {
        folders.value = next;
        syncTitle();
      },
      (err: unknown) => {
        if (isSignedOut(err)) {
          signedOutOnce();
        }
      },
    );
  };

  // reloadDraftsQuietly refetches the visible Drafts page and swaps it in without
  // the loading state, so a row the server really deleted does not flicker and
  // one it still has simply reappears.
  const reloadDraftsQuietly = async (): Promise<void> => {
    const current = route.value;
    if (current.view !== "drafts" || current.threadKey !== undefined) {
      return;
    }

    const key = cacheKey(current, pageSize(), conversationView());
    const gen = generation;
    const seq = (sequences.get(key) ?? 0) + 1;
    sequences.set(key, seq);

    try {
      const response = withoutPendingDiscards(key, await deps.api.threads(queryFor(current)));
      if (generation !== gen || sequences.get(key) !== seq) {
        return;
      }

      setCache(key, response);
      readyListKey = key;
      listState.value = { kind: "ready", response };
    } catch (err) {
      if (isSignedOut(err)) {
        signedOutOnce();
      }
    }
  };

  // expireDiscard ends a settled marker's grace window: the row is no longer
  // held hidden, so a copy the server kept (a discard that found the draft
  // changed or gone and left it alone) comes back, and the counts follow.
  const expireDiscard = (messageId: string): void => {
    const marker = activeDiscards.get(messageId);
    if (marker === undefined) {
      return;
    }

    dropDiscard(messageId);
    for (const key of marker.keys) {
      cache.delete(key);
    }

    dropFilteredPages();
    refetchFoldersQuietly();
    void reloadDraftsQuietly();
  };

  // recoverFailedDiscards runs on a worker failure that names no action: a draft
  // discard answers 204 once queued, so an IMAP failure reaches the SPA only as
  // that event (velo-e1m). The event does not say which discard failed, so every
  // hidden row is released and the server's truth is reloaded: the cached pages
  // that held them are dropped, the folder counts are refetched, and the caller
  // reloads the visible page.
  const recoverFailedDiscards = (): void => {
    if (activeDiscards.size === 0) {
      return;
    }

    for (const marker of activeDiscards.values()) {
      for (const key of marker.keys) {
        cache.delete(key);
      }
    }

    dropFilteredPages();
    clearDiscards();
    refetchFoldersQuietly();
  };

  const performAction = async (req: ActionRequest): Promise<void> => {
    cancelPrefetch();
    endDrag();
    // A read/unread action changes state through the read-state event bus: the
    // list store subscribes and applies the row flags, cached pages, folder
    // unread counts and title (velo-2dn). It is emitted from here, the code path
    // that issues the mark-read call, and reverted if the call fails.
    const readUpdate: ReadStateUpdate | undefined =
      req.op === "mark_read" || req.op === "mark_unread"
        ? {
            threads: req.threads ?? [],
            ...(req.messages !== undefined ? { messages: req.messages } : {}),
            unread: req.op === "mark_unread",
          }
        : undefined;
    const deleteSnapshot = isDeleteAction(req.op) ? applyOptimisticDelete(req) : undefined;
    const revertStar = req.op === "star" || req.op === "unstar" ? applyStar(req) : undefined;
    if (deleteSnapshot === undefined && revertStar === undefined && readUpdate === undefined) {
      applyOptimistic(req);
    }
    const readEffect = readUpdate === undefined ? null : readState.emit(readUpdate);

    // Marking the open conversation unread returns to the list, where the row
    // now reads bold/unread (velo-mpz). The store owns this so the toolbar and
    // the keyboard shortcut behave the same; the optimistic read update above
    // already touched the cache the list paints on Back.
    const openKey = route.value.threadKey;
    if (
      req.op === "mark_unread" &&
      openKey !== undefined &&
      ((req.threads ?? []).includes(openKey) ||
        (req.messages ?? []).some(
          (id) =>
            detailState.value.kind === "ready" &&
            detailState.value.detail.messages.some((message) => message.id === id),
        ))
    ) {
      backToList();
    }

    inFlight++;
    const readsStartedBefore = listReadsStarted;
    const readsWerePending = listReadsPending > 0;

    try {
      const reply = await deps.api.performAction(req);
      const failed = takePendingFailure(reply.action_id);
      if (failed !== null) {
        // A worker failure settled before the reply (an async delete answers
        // 200), so the event is this action's outcome, not a second report.
        // Revert any optimistic read or star change before showing the failure.
        readEffect?.revert();
        revertStar?.();
        showToast(failed, { tone: "error" });
      } else if (reply.undoable) {
        showToast(actionDoneLabel(req.op), { undo: () => void undoAction(reply.action_id) });
      }

      // A delete replies before the worker has applied it, so reading again
      // here could bring the row back.
      if (!isDeleteAction(req.op) && (readsWerePending || listReadsStarted !== readsStartedBefore)) {
        void refresh();
      }
    } catch (err) {
      const apiErr = err as Partial<ApiError>;
      if (isSignedOut(err)) {
        signedOutOnce();
        return;
      }

      // The HTTP outcome names the failure: drop the worker's duplicate event.
      takePendingFailure("");

      if (readEffect !== null) {
        // Put the rows (and their folder counts/title) back to their prior
        // state before refreshing the server's truth.
        readEffect.revert();
      }

      revertStar?.();

      if (deleteSnapshot !== undefined) {
        // A delete failure restores the rows and any open conversation at once,
        // then refreshes the server's truth in the background (velo-e1m).
        listState.value = deleteSnapshot.list;
        detailState.value = deleteSnapshot.detail;
        activeIndex.value = deleteSnapshot.active;
        selection.value = deleteSnapshot.selection;
        cache.clear();
        for (const [key, value] of deleteSnapshot.cache) {
          cache.set(key, value);
        }
        void refresh();
      } else {
        await refresh();
      }
      showToast(apiErr.message ?? strings.actions.failed, { tone: "error" });
    } finally {
      finishInFlight();
    }
  };

  // finishInFlight settles the in-flight count and reports any worker failure
  // that no reply claimed (a failure for another tab, or one that arrived after
  // its reply was already gone).
  const finishInFlight = (): void => {
    inFlight--;
    if (inFlight > 0 || pendingFailures.length === 0) {
      return;
    }

    const leftovers = pendingFailures;
    pendingFailures = [];
    for (const failure of leftovers) {
      showToast(failure.message, { tone: "error" });
    }
  };

  // takePendingFailure claims the pending action_failed event for a reply. An
  // empty id claims the newest (an HTTP error has no id to match); it returns
  // null when nothing is waiting.
  const takePendingFailure = (actionID: string): string | null => {
    if (pendingFailures.length === 0) {
      return null;
    }

    const index =
      actionID === ""
        ? pendingFailures.length - 1
        : pendingFailures.findIndex((failure) => failure.id === actionID);
    if (index < 0) {
      return null;
    }

    const [failure] = pendingFailures.splice(index, 1);

    return failure?.message ?? null;
  };

  const undoAction = async (id: string): Promise<void> => {
    inFlight++;

    try {
      await deps.api.undoAction(id);
    } catch (err) {
      if (isSignedOut(err)) {
        signedOutOnce();
        return;
      }

      const apiErr = err as Partial<ApiError>;
      showToast(apiErr.message ?? strings.actions.undoFailed, { tone: "error" });
    } finally {
      finishInFlight();
    }

    await refresh();
  };

  const undoSend = async (id: string): Promise<void> => {
    try {
      const res = await deps.api.undoSend(id);
      // Reopen the retained store on the copy the undo returns, so its next save
      // supersedes that copy instead of orphaning it (027 B3).
      const reopened = reopenRetained(id, {
        messageId: res.message_id,
        uid: res.uid,
        uidValidity: res.uidValidity,
      });
      if (!reopened) {
        // The window was evicted after the send; the undo still succeeded, so
        // say why no window opened rather than failing silently (027 note 3).
        showToast(strings.toast.openDraftFailed, { tone: "error" });
      }
    } catch (err) {
      if (isSignedOut(err)) {
        signedOutOnce();
        return;
      }

      const apiErr = err as Partial<ApiError>;
      // At or after the deadline the API is 404: the message was delivered, so
      // report it and refresh rather than pretending the undo worked (027).
      if (apiErr.status === 404) {
        // The retained store is for a message that is now delivered: drop it so
        // a later `send{failed}` cannot reopen a stale window (027 note 2).
        retainedSends.delete(id);
        showToast(strings.toast.undoSendFailed, { tone: "error" });
      } else {
        showToast(apiErr.message ?? strings.actions.undoFailed, { tone: "error" });
      }

      // The message was likely delivered: refresh what the user sees so the
      // screen returns to the truth (027).
      refreshSentAndDrafts();
      await refresh();

      return;
    }

    refreshSentAndDrafts();
  };

  let unsubscribe: (() => void) | undefined;
  let unsubscribeViewport: (() => void) | undefined;
  let eventSource: EventSourceLike | undefined;

  // --- Keyboard-driven list state (032, SPEC §15.6/§15.8) -------------------

  const listItems = (): readonly (ThreadSummary | MessageSummary)[] => {
    const list = listState.value;
    return list.kind === "ready" ? list.response.items : [];
  };

  // activeItem repairs a stale index against the current page, so a shortened
  // list never leaves the roving focus past its end (plan §4).
  const activeItem = (): ThreadSummary | MessageSummary | null => {
    const items = listItems();
    const index = clampIndex(activeIndex.value, items.length);
    return index < 0 ? null : items[index] ?? null;
  };

  const setActiveRow = (key: string): void => {
    const index = listItems().findIndex((item) => rowKey(item) === key);
    if (index >= 0) {
      activeIndex.value = index;
    }
  };

  const moveActive = (delta: 1 | -1): void => {
    const items = listItems();
    const next = stepIndex(activeIndex.value, items.length, delta);
    activeIndex.value = next;
    const item = next < 0 ? null : items[next] ?? null;
    if (item !== null) {
      requestFocus({ kind: "row", key: rowKey(item) });
    }
  };

  const selectActive = (): void => {
    const item = activeItem();
    if (item === null) {
      return;
    }

    selection.value = toggleSelection(selection.value, rowKey(item));
    selectionAnchor = rowKey(item);
  };

  // selectRow is the pointer's one selection path (checkbox and shift-click on
  // a row). The anchor is a key, not an index, so a row that has since left the
  // page stops matching and the next shift-click acts as a plain one.
  const selectRow = (key: string, range: boolean): void => {
    selection.value = range
      ? selectRange(listItems(), selection.value, selectionAnchor, key)
      : toggleSelection(selection.value, key);
    selectionAnchor = key;
  };

  const selectFilter = (filter: SelectFilter): void => {
    selection.value = selectBy(listItems(), filter);
    selectionAnchor = null;
  };

  const clearSelection = (): void => {
    selection.value = new Set();
    selectionAnchor = null;
  };

  // actOnRow applies an action to exactly one row, for the checkbox's star and
  // the hover controls (034 plan §4.3). It never opens the conversation.
  const actOnRow = async (item: ThreadSummary | MessageSummary, op: ActionKind, target?: string): Promise<void> => {
    const current = route.value;
    const extra = target !== undefined ? { target } : {};
    if (isThreadRow(item)) {
      await performAction({ op, ...baseRequest(current, folders.value, [item.key]), ...extra });
    } else {
      await performAction({ op, ...baseRequest(current, folders.value, []), messages: [item.id], ...extra });
    }
  };

  // Drag payload and target (034 plan §4.4). The dropped keys are resolved in
  // render order, so one drop always sends one view-scoped move.
  const beginDrag = (keys: ReadonlySet<string>): void => {
    cancelPrefetch();
    dragKeys.value = keys.size === 0 ? null : new Set(keys);
  };

  const endDrag = (): void => {
    dragKeys.value = null;
    dropTarget.value = null;
  };

  const setDropTarget = (name: string | null): void => {
    if (name === null) {
      dropTarget.value = null;
      return;
    }

    const keys = dragKeys.value;
    dropTarget.value =
      keys !== null && canDrop(route.value, folders.value, listItems(), keys, name) ? name : null;
  };

  const canDropOnFolder = (name: string): boolean => {
    const keys = dragKeys.value;
    return keys !== null && canDrop(route.value, folders.value, listItems(), keys, name);
  };

  const dropOnFolder = async (name: string): Promise<void> => {
    const keys = dragKeys.value;
    endDrag();
    if (keys === null || !canDrop(route.value, folders.value, listItems(), keys, name)) {
      return;
    }

    const targets = targetsFor(listItems(), keys);
    const base = baseRequest(route.value, folders.value, targets.threads);
    await performAction({
      op: "move",
      ...base,
      ...(targets.messages.length > 0 ? { messages: targets.messages } : {}),
      ...(targets.threads.length === 0 ? { threads: undefined } : {}),
      target: name,
    });
  };

  // openActive opens the roving-focus row; the conversation heading then takes
  // focus as the view renders (SPEC §15.8).
  const openActive = (): void => {
    const item = activeItem();
    if (item === null) {
      return;
    }

    // A draft row reopens compose instead of a read-only conversation; the
    // message id is the parse-back key (SPEC §12.1).
    if (route.value.view === "drafts" && !isThreadRow(item)) {
      void openDraft(item.id, item.messageId);
      return;
    }

    const key = isThreadRow(item) ? item.key : item.threadKey;
    void showRoute({ ...route.value, threadKey: key }).then(() => {
      requestFocus({ kind: "conversationHeading" });
    });
  };

  const backToList = (): void => {
    if (route.value.threadKey === undefined) {
      return;
    }

    const key = route.value.threadKey;
    const { threadKey: _threadKey, ...rest } = route.value;
    void showRoute(rest).then(() => {
      // Restore the roving focus to the row we left (SPEC §15.8).
      const items = listItems();
      const index = items.findIndex((item) => rowKey(item) === key);
      if (index >= 0) {
        activeIndex.value = index;
      }

      requestFocus({ kind: "row", key });
    });
  };

  // neighbourKey returns the conversation one step older (-1) or newer (+1)
  // within the loaded page, or undefined at the end (plan §3.6). Rows are
  // newest-first, so older is the next row down and newer is the row above.
  const neighbourKey = (key: string, delta: 1 | -1): string | undefined => {
    const items = listItems();
    const index = items.findIndex((item) => rowKey(item) === key);
    if (index < 0) {
      return undefined;
    }

    const target = items[index - delta];
    if (target === undefined) {
      return undefined;
    }

    return isThreadRow(target) ? target.key : target.threadKey;
  };

  const stepConversation = (delta: 1 | -1): void => {
    const current = route.value;
    if (current.threadKey === undefined) {
      return;
    }

    const next = neighbourKey(current.threadKey, delta);
    if (next !== undefined) {
      void showRoute({ ...current, threadKey: next });
    }
  };

  const archiveAndStep = async (delta: 1 | -1): Promise<void> => {
    const current = route.value;
    if (current.threadKey === undefined) {
      return;
    }

    // Resolve the neighbour before archiving removes the row.
    const next = neighbourKey(current.threadKey, delta);
    await performAction({ op: "archive", ...baseRequest(current, folders.value, [current.threadKey]) });

    if (next !== undefined) {
      await showRoute({ ...current, threadKey: next });
    } else {
      backToList();
    }
  };

  // actOnCurrentOrSelection picks its target the way a click would: the selection
  // if any, else the open conversation, else the active row. A missing target is
  // a no-op, so a keystroke never throws (plan §4).
  const actOnCurrentOrSelection = async (op: ActionKind, target?: string): Promise<void> => {
    const current = route.value;
    const extra = target !== undefined ? { target } : {};

    if (selection.value.size > 0) {
      const selected = targetsFor(listItems(), selection.value);
      const base = baseRequest(current, folders.value, selected.threads);
      await performAction({
        op,
        ...base,
        ...(selected.messages.length > 0 ? { messages: selected.messages } : {}),
        ...(selected.threads.length === 0 ? { threads: undefined } : {}),
        ...extra,
      });
      return;
    }

    if (current.threadKey !== undefined) {
      await performAction({ op, ...baseRequest(current, folders.value, [current.threadKey]), ...extra });
      return;
    }

    const item = activeItem();
    if (item === null) {
      return;
    }

    if (isThreadRow(item)) {
      await performAction({ op, ...baseRequest(current, folders.value, [item.key]), ...extra });
    } else {
      await performAction({ op, ...baseRequest(current, folders.value, []), messages: [item.id], ...extra });
    }
  };

  // signOut signs this session out (collapsing to sign-in) or all others while
  // keeping this one (031, SPEC §5.5). A 401 on self sign-out is still success.
  const signOut = async (others: boolean): Promise<void> => {
    try {
      await deps.api.signOut(others);
    } catch (err) {
      if (!isSignedOut(err)) {
        const apiErr = err as Partial<ApiError>;
        showToast(apiErr.message ?? strings.settings.signOutOthersFailed, { tone: "error" });
        return;
      }
    }

    if (!others) {
      signedOutOnce();
    }
  };

  // reloadFolders refreshes the tree after a create, rename or delete, and
  // re-checks a folder route that the change may have removed (037).
  const reloadFolders = async (): Promise<void> => {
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

    if (route.value.view === "folder" && resolveFolderId(route.value.folderName, folders.value) === undefined) {
      await showRoute({ view: "inbox", page: 1 });
    }
  };

  const folderFailed = (err: unknown): void => {
    if (isSignedOut(err)) {
      signedOutOnce();
      return;
    }

    const apiErr = err as Partial<ApiError>;
    showToast(apiErr.message ?? strings.shell.folderActionFailed, { tone: "error" });
  };

  const createFolder = async (name: string): Promise<boolean> => {
    const trimmed = name.trim();
    if (trimmed === "") {
      showToast(strings.shell.folderNameRequired, { tone: "error" });
      return false;
    }

    // The API resolves a parent by cached folder id, not by name (013). Sending
    // the route's name would make a create under a folder a top-level create.
    const parentId = resolveFolderId(route.value.view === "folder" ? route.value.folderName : undefined, folders.value);
    const parent = parentId === undefined ? undefined : String(parentId);

    try {
      await deps.api.createFolder(parent === undefined ? { name: trimmed } : { name: trimmed, parent });
      await reloadFolders();
      showToast(strings.shell.folderCreated);
      return true;
    } catch (err) {
      folderFailed(err);
      return false;
    }
  };

  const renameFolder = async (id: number, name: string): Promise<boolean> => {
    const trimmed = name.trim();
    if (trimmed === "") {
      showToast(strings.shell.folderNameRequired, { tone: "error" });
      return false;
    }

    const folder = folders.value?.folders.find((f) => f.id === id);
    const parent = folder?.parentId == null ? undefined : String(folder.parentId);

    try {
      await deps.api.renameFolder(id, parent === undefined ? { name: trimmed } : { name: trimmed, parent });
      await reloadFolders();
      showToast(strings.shell.folderRenamed);
      return true;
    } catch (err) {
      folderFailed(err);
      return false;
    }
  };

  // deleteFolder confirms a non-empty delete with the count the server's
  // refusal named, then retries with force; an empty folder deletes directly.
  const deleteFolder = async (id: number, currentName: string): Promise<boolean> => {
    const folder = folders.value?.folders.find((f) => f.id === id);
    const count = folder?.total ?? 0;
    const confirm = deps.confirm ?? (() => false);

    try {
      await deps.api.deleteFolder(id, false);
    } catch (err) {
      const apiErr = err as Partial<ApiError>;
      if (apiErr.code !== folderNotEmptyCode) {
        folderFailed(err);
        return false;
      }

      const prompt = strings.shell.deleteFolderNonEmptyConfirm.replace("{count}", String(count));
      if (!confirm(prompt)) {
        return false;
      }

      try {
        await deps.api.deleteFolder(id, true);
      } catch (retryErr) {
        folderFailed(retryErr);
        return false;
      }
    }

    if (route.value.view === "folder" && route.value.folderName === currentName) {
      await showRoute({ view: "inbox", page: 1 });
    }

    await reloadFolders();
    showToast(strings.shell.folderDeleted);

    return true;
  };

  return {
    session,
    folders,
    route,
    listState,
    searching,
    detailState,
    title,
    nav,
    narrow,
    drawerOpen,
    navOpen,
    navExpanded,
    rail,
    folderSectionOpen,
    expandedFolders,
    syncProgress,
    connection,
    announce,
    toasts,
    compose,
    composeWindows,
    selection,
    dragKeys,
    dropTarget,
    activeIndex,
    helpOpen,
    pickerOpen,
    pendingPrefix,
    focusRequest,
    openHelp: () => {
      helpOpen.value = true;
    },
    closeHelp: () => {
      helpOpen.value = false;
    },
    pickerMode,
    openPicker: (mode = "go") => {
      pickerMode.value = mode;
      pickerOpen.value = true;
    },
    closePicker: () => {
      pickerOpen.value = false;
    },
    setPendingPrefix: (prefix) => {
      pendingPrefix.value = prefix;
    },
    requestFocus,
    listItems,
    activeItem,
    moveActive,
    setActiveRow,
    selectActive,
    selectRow,
    selectFilter,
    clearSelection,
    actOnRow,
    prefetch: schedulePrefetch,
    cancelPrefetch,
    beginDrag,
    endDrag,
    setDropTarget,
    canDropOnFolder,
    dropOnFolder,
    actOnCurrentOrSelection,
    openActive,
    backToList,
    stepConversation,
    archiveAndStep,
    undoNewest,
    openCompose,
    replyTo,
    inlineReply,
    inlineReplyThread,
    claimInlineFocus,
    popOutInline,
    closeInline,
    openDraft,
    closeCompose,
    showToast,
    dismissToast,
    toggleNav: () => {
      if (narrow.value) {
        // Below 768 px the menu button opens or closes the drawer, regardless of
        // any earlier desktop rail choice (SPEC §15.9).
        drawerOpen.value = !drawerOpen.value;
        return;
      }

      // In the 768–1279 px rail band the nav starts as a visible icon rail, so
      // the first press expands it to reveal labels and folders and a second
      // returns to the icon rail (not zero width — the rail stays reachable).
      // At full width the nav is already expanded, so the first press collapses
      // it away entirely (SPEC §15.9).
      if (rail.value) {
        nav.value = nav.value === "expanded" ? null : "expanded";
        return;
      }

      nav.value = nav.value === "collapsed" ? "expanded" : "collapsed";
    },
    closeNav: () => {
      if (narrow.value) {
        drawerOpen.value = false;
      }
    },
    toggleFolderSection: () => {
      folderSectionOpen.value = !folderSectionOpen.value;
    },
    toggleFolder: (id) => {
      const next = new Set(expandedFolders.value);
      if (next.has(id)) {
        next.delete(id);
      } else {
        next.add(id);
      }

      expandedFolders.value = next;
    },
    createFolder,
    renameFolder,
    deleteFolder,
    setSession: (s) => {
      session.value = s;
    },
    start,
    showRoute,
    refresh,
    performAction,
    undoAction,
    undoSend,
    signOut,
    dispose: () => {
      unsubscribe?.();
      unsubscribe = undefined;
      unsubscribeViewport?.();
      unsubscribeViewport = undefined;
      unsubscribeReadState();
      eventSource?.close();
      eventSource = undefined;
      clearSearchNotice();
      cancelPrefetch();
      endDrag();
      clearDiscards();
      inlineReply.value?.dispose();
      inlineReply.value = null;
      inlineReplyThread.value = null;
      for (const win of composeWindows.value) {
        win.dispose();
      }

      composeWindows.value = [];
      compose.value = null;
      for (const retained of retainedSends.values()) {
        retained.dispose();
      }

      retainedSends.clear();
      disposeToasts();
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
    case "search":
      return strings.search.resultsLabel;
    case "folder":
      return route.folderName ?? "Folder";
    case "settings":
      return strings.settings.title;
    case "status":
      return strings.status.title;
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

/** parseJSON decodes a frame's data, returning null on a malformed payload. */
function parseJSON<T>(data: string): T | null {
  try {
    return JSON.parse(data) as T;
  } catch {
    return null;
  }
}

/**
 * sendFailureMessage picks the toast text for a send{failed} event from its closed
 * code (SPEC §12.3, §18): the auth refusal's blocked-sending text, the catalogue's
 * wording for every other known code, else the event's own already-safe message,
 * else the generic action failure. The server's raw reply never reaches here (P2).
 */
function sendFailureMessage(code: string | undefined, message: string | undefined): string {
  if (code === "smtp_auth") {
    return strings.toast.sendBlocked;
  }

  const known = code === undefined ? undefined : strings.toast.sendFailed[code];
  if (known !== undefined) {
    return known;
  }

  return message !== undefined && message !== "" ? message : strings.actions.failed;
}

/**
 * draftIdentityOf turns a send{failed} event's draft field into the identity a
 * reopened store adopts (027 B3), or undefined when the event carried none (a
 * send that appended no copy, or a malformed frame). A zero uid or empty
 * Message-ID is not an identity, so the store falls back to a fresh save.
 */
function draftIdentityOf(
  draft: { message_id?: string; uid?: number; uidValidity?: number } | undefined,
): { messageId: string; uid: number; uidValidity: number } | undefined {
  if (draft === undefined || draft.message_id === undefined || draft.message_id === "" || draft.uid === undefined || draft.uid === 0) {
    return undefined;
  }

  return { messageId: draft.message_id, uid: draft.uid, uidValidity: draft.uidValidity ?? 0 };
}

/**
 * viewCoversFolder reports whether a folder belongs to a role view's scope
 * (SPEC §8.3). The route view vocabulary and the on-disk folder roles differ:
 * Spam is the `junk` role, Starred spans every folder except junk/trash, and All
 * Mail is the `all` folder when present, otherwise every non-junk/trash folder.
 * A `folder` view is handled by id and never reaches here.
 */
function viewCoversFolder(route: Route, folder: FoldersResponse["folders"][number]): boolean {
  switch (route.view) {
    case "inbox":
    case "sent":
    case "drafts":
    case "trash":
      return folder.role === route.view;
    case "spam":
      return folder.role === "junk";
    case "all":
      return folder.role === "all" || (folder.role !== "junk" && folder.role !== "trash");
    case "starred":
      // A flag view over every folder except junk/trash (SPEC §8.3), so any
      // non-junk/trash folder change may add or remove a starred message.
      return folder.role !== "junk" && folder.role !== "trash";
    case "search":
      // A search's scope is the query's own; any folder change may reshape the
      // result set, so it is never assumed unaffected (030).
      return true;
    case "folder":
      return false;
    case "status":
    case "settings":
      // These screens show no mail list, so no folder change affects one.
      return false;
  }
}

/**
 * folderScopeMatches reports whether a changed-folders set affects the current
 * route. A folder view compares its resolved id; a role view is affected when
 * any folder in that view's scope changed.
 */
function folderScopeMatches(
  route: Route,
  folders: FoldersResponse | null,
  changed: ReadonlySet<number>,
): boolean {
  if (folders === null) {
    return false;
  }

  if (route.view === "folder") {
    const id = resolveFolderId(route.folderName, folders);
    return id !== undefined && changed.has(id);
  }

  return folders.folders.some((f) => changed.has(f.id) && viewCoversFolder(route, f));
}

/**
 * listMatchesFolder reports whether a changed-folders set affects the visible
 * list route.
 */
function listMatchesFolder(
  route: Route,
  folders: FoldersResponse | null,
  changed: ReadonlySet<number>,
): boolean {
  return folderScopeMatches(route, folders, changed);
}

/**
 * detailMatchesFolder reports whether a changed-folders set affects the open
 * conversation's folder scope. Thread-key matches are ORed by the caller; a
 * folder change in the view's scope also refreshes the open conversation.
 */
function detailMatchesFolder(
  route: Route,
  folders: FoldersResponse | null,
  changed: ReadonlySet<number>,
): boolean {
  return folderScopeMatches(route, folders, changed);
}

/** actionDoneLabel returns the success toast text for an action (021). */
function actionDoneLabel(op: ActionRequest["op"]): string {
  switch (op) {
    case "archive":
      return strings.actions.archived;
    case "delete":
      return strings.actions.deleted;
    case "delete_forever":
      return strings.actions.deletedForever;
    case "empty_trash":
    case "empty_junk":
      return strings.actions.emptied;
    case "not_spam":
      return strings.actions.notSpam;
    case "star":
      return strings.actions.starred;
    case "unstar":
      return strings.actions.unstarred;
    case "mark_read":
      return strings.actions.markedRead;
    case "mark_unread":
      return strings.actions.markedUnread;
    case "move":
      return strings.actions.moved;
    default:
      return strings.actions.moved;
  }
}

/** quoteOriginal adapts a detail message + its fetched body to the quote module. */
function quoteOriginal(m: DetailMessage, html: string): import("../../compose/quote").QuoteOriginal {
  return {
    from: m.from,
    to: m.to,
    cc: m.cc,
    subject: m.subject,
    date: new Date(m.date),
    html,
  };
}
