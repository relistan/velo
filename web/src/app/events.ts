// The event-stream seam (020, plan §2). This module owns the browser's
// EventSource, guarded by the ESLint override in eslint.config.js, exactly as
// api/http.ts owns fetch. Everything else consumes the injected
// EventSourceFactory through Deps, so tests drive the stream with
// FakeEventSource and never construct a real EventSource (TESTING §10).
//
// The payload types are an independent copy of the server's pinned §14.3 wire
// vocabulary (internal/events). Events are hints, never authoritative data: a
// missed frame costs at most a stale screen until the next one.

/** CountsFolder is one folder's totals in a `counts` event. */
export interface CountsFolder {
  readonly id: number;
  readonly total: number;
  readonly unread: number;
}

/** Counts updates navigation and the tab title (SPEC §14.3). */
export interface CountsEvent {
  readonly folders: CountsFolder[];
}

/** Changed tells the SPA which conversations and folders changed. */
export interface ChangedEvent {
  readonly threads: string[];
  readonly folders: number[];
}

/** Sync reports first-sync progress. */
export interface SyncEvent {
  readonly phase: string;
  readonly done: number;
  readonly total: number;
}

/** ActionFailed reports a refused action (produced by 021). */
export interface ActionFailedEvent {
  readonly action_id: string;
  readonly message: string;
}

/** Send reports an outbox transition (produced by 025). */
export interface SendEvent {
  readonly send_id: string;
  readonly state: string;
  readonly message?: string;
  /**
   * code is the closed failure reason (027, velo-5dw): `smtp_auth`, `too_large`,
   * `smtp_unreachable`, `smtp_tls`, `smtp_timeout`, `recipient_rejected`,
   * `sender_rejected`, `message_rejected`, `identity_rejected` or `mail_server_error`.
   */
  readonly code?: string;
  /** draft is the copy a refused send left behind, so a reopen can adopt it (027). */
  readonly draft?: SendDraftIdentity;
}

/** SendDraftIdentity is the identity of the draft copy a refused send left. */
export interface SendDraftIdentity {
  readonly message_id: string;
  readonly uid: number;
  readonly uidValidity: number;
}

/** SearchMore reports uncached server-side results are ready (029). */
export interface SearchMoreEvent {
  readonly query: string;
}

/** SignedOut reports that the user's credentials were refused (SPEC §5.5). */
export interface SignedOutEvent {
  readonly reason: string;
}

/** The §14.3 event names, as they appear on the `event:` line. */
export const eventNames = {
  counts: "counts",
  changed: "changed",
  sync: "sync",
  actionFailed: "action_failed",
  send: "send",
  searchMore: "search_more",
  signedOut: "signed_out",
} as const;

/** MessageEventLike is the slice of the DOM MessageEvent the handlers read. */
export interface MessageEventLike {
  readonly data: string;
}

/** EventSourceLike is the slice of EventSource the store subscribes to. */
export interface EventSourceLike {
  addEventListener(type: string, listener: (ev: MessageEventLike) => void): void;
  close(): void;
}

/** EventSourceFactory opens one stream; tests inject FakeEventSource. */
export type EventSourceFactory = (url: string) => EventSourceLike;

/**
 * browserEventSource is the production factory: the browser's EventSource,
 * which reconnects on its own (SPEC §14.3). It never reads a session or sends a
 * credential in the URL — the cookie rides along with the same-origin request.
 */
export function browserEventSource(url: string): EventSourceLike {
  return new EventSource(url);
}
