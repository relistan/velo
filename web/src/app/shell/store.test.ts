import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { strings } from "../strings";
import { createShellStore } from "./store";
import type {
  DetailMessage,
  MessageSummary,
  SessionResponse,
  ThreadDetail,
  ThreadSummary,
  ThreadsResponse,
} from "../api/types";

// The shell store owns the session, folders and the bounded page cache (014,
// plan §2.4). These are direct unit tests: navigation, caching, out-of-order
// responses and the signed-out/503 paths, all without rendering.

const session: SessionResponse = {
  user: { id: 42, username: "[REDACTED_EMAIL]" },
  settings: {
    signature: "",
    senderName: "",
    senderAddress: "",
    conversationView: true,
    density: "default",
    pageSize: 50,
    undoSendSeconds: 5,
    images: "ask",
    theme: "system",
    shortcuts: true,
  },
  smtpCredentialsSet: false,
  smtpPasswordSet: false,
};

function page(total: number, subject: string): ThreadsResponse {
  return {
    total,
    items: [
      {
        key: `k-${subject}`,
        subject,
        participants: [{ name: "Ann", addr: "[REDACTED_EMAIL]" }],
        messageCount: 1,
        snippet: "s",
        date: "2024-03-04T14:14:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
      },
    ],
  };
}

function newStore(
  api: FakeApi,
  nav: FakeNavigation,
  onSignedOut: () => void = () => undefined,
  events?: FakeEventSourceFactory,
) {
  const store = createShellStore({
    api,
    navigation: nav,
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut,
    eventSource: events?.open,
  });
  store.setSession(session);
  return store;
}

describe("createShellStore", () => {
  it("loads the folder list and the current page on start", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 2 }], delim: "/" })
      .onThreads("inbox", page(1, "hello"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();

    expect(store.folders.value?.folders).toHaveLength(1);
    expect(store.listState.value.kind).toBe("ready");
    expect(nav.titleText()).toBe("Inbox (2) – Vélo");
    store.dispose();
  });

  it("brands the document title with the accented name and the unread count", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 20, unread: 12 }], delim: "/" })
      .onThreads("inbox", page(1, "hello"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();

    expect(strings.appName).toBe("Vélo");
    expect(nav.titleText()).toBe("Inbox (12) – Vélo");
    expect(nav.titleText()).not.toContain("Velo");
    store.dispose();
  });

  it("renders a cached page on Back with no second threads call", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreads("inbox", page(1, "inbox"))
      .onThreads("starred", page(1, "starred"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    await store.showRoute({ view: "starred", page: 1 });
    const before = api.calls.filter((c) => c.kind === "threads").length;

    // Back to inbox: cache hit, no request.
    nav.backTo("/inbox");
    await flush();
    const after = api.calls.filter((c) => c.kind === "threads").length;

    expect(after).toBe(before);
    expect(store.listState.value.kind).toBe("ready");
    store.dispose();
  });

  it("refetches on refresh, bypassing the cache", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("inbox", page(1, "inbox"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    const before = api.calls.filter((c) => c.kind === "threads").length;
    await store.refresh();
    const after = api.calls.filter((c) => c.kind === "threads").length;

    expect(after).toBe(before + 1);
    store.dispose();
  });

  it("does not reuse a cache entry across different page sizes", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("inbox", page(1, "inbox"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    const before = api.calls.filter((c) => c.kind === "threads").length;

    // Change the page size: the cache key must differ, so a request is made.
    store.setSession({ ...session, settings: { ...session.settings, pageSize: 25 } });
    await store.refresh();
    const after = api.calls.filter((c) => c.kind === "threads").length;

    expect(after).toBe(before + 1);
    store.dispose();
  });

  it("applies only the latest of two out-of-order responses", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    // The first request resolves slowly with "stale"; the second resolves at
    // once. Both target the same route/key, so the per-key sequence applies.
    let releaseFirst: () => void = () => undefined;
    const firstGate = new Promise<void>((resolve) => {
      releaseFirst = resolve;
    });
    let call = 0;
    api.threads = async () => {
      call++;
      if (call === 1) {
        await firstGate;
        return page(1, "stale");
      }
      return page(1, "current");
    };

    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    // Two refreshes of the same route; the second (latest) resolves first.
    const first = store.refresh();
    const second = store.refresh();

    await second;
    releaseFirst();
    await first;

    const state = store.listState.value;
    expect(state.kind).toBe("ready");
    if (state.kind === "ready") {
      const item = state.response.items[0];
      expect(item !== undefined && "subject" in item ? item.subject : "").toBe("current");
    }

    store.dispose();
  });

  it("does not let a stale response for route A overwrite route B", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    // Hold the inbox request, resolve the starred request first, then release
    // the stale inbox response last. The current route is starred, so the inbox
    // page must never render (plan §3, §5).
    let releaseInbox: () => void = () => undefined;
    const inboxGate = new Promise<ThreadsResponse>((resolve) => {
      releaseInbox = () => resolve(page(1, "inbox-stale"));
    });
    let inboxRequested = false;
    api.threads = async (query) => {
      if (query.view === "inbox") {
        inboxRequested = true;
        return inboxGate;
      }

      return page(1, "starred-current");
    };

    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    // Start the inbox load (held), then navigate to starred and let it resolve.
    const startPromise = store.start();
    await until(() => inboxRequested);
    await store.showRoute({ view: "starred", page: 1 });

    // Now release the stale inbox response; it must be dropped.
    releaseInbox();
    await startPromise;
    await flush();

    expect(store.route.value.view).toBe("starred");
    const state = store.listState.value;
    expect(state.kind).toBe("ready");
    if (state.kind === "ready") {
      const item = state.response.items[0];
      expect(item !== undefined && "subject" in item ? item.subject : "").toBe("starred-current");
    }

    store.dispose();
  });

  it("shows the empty state for an unknown folder without an invalid request", async () => {
    const api = new FakeApi().onFolders({
      folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 0, unread: 0 }],
      delim: "/",
    });
    const nav = new FakeNavigation("/folder/Gone");
    const store = newStore(api, nav);

    await store.start();

    expect(store.listState.value.kind).toBe("ready");
    if (store.listState.value.kind === "ready") {
      expect(store.listState.value.response.items).toHaveLength(0);
    }

    // No invalid `view=folder` (missing folder id) request was made.
    const folderCalls = api.calls.filter(
      (c) => c.kind === "threads" && c.query.view === "folder",
    );
    expect(folderCalls).toHaveLength(0);
    store.dispose();
  });

  it("collapses to signed-out once on a 401", async () => {
    let signedOut = 0;
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    api.threads = () => Promise.reject({ status: 401, code: "signed_out", message: "" });
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav, () => {
      signedOut++;
    });

    await store.start();

    expect(signedOut).toBe(1);
    store.dispose();
  });

  it("shows a syncing notice and a retry refetches", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    let attempts = 0;
    api.threads = async () => {
      attempts++;
      if (attempts === 1) {
        throw { status: 503, code: "syncing", message: "Getting mail ready" };
      }
      return page(1, "later");
    };
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    expect(store.listState.value.kind).toBe("syncing");

    await store.refresh();
    expect(store.listState.value.kind).toBe("ready");
    store.dispose();
  });
});

describe("createShellStore conversation detail", () => {
  function emptyDetail(key: string): ThreadDetail {
    return {
      key,
      subject: "Subject",
      folders: [],
      messages: [],
      unread: false,
      starred: false,
      hasAttachment: false,
    };
  }

  it("caches the detail so reopening from Back sends no second request", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreads("inbox", page(1, "hello"))
      .onThreadDetail("k1", emptyDetail("k1"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    expect(store.detailState.value.kind).toBe("ready");

    await store.showRoute({ view: "inbox", page: 1 });
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });

    expect(api.threadCalls()).toHaveLength(1);
    store.dispose();
  });

  it("recovers from a detail 404 as an error state", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreadDetailError({ status: 404, code: "not_found", message: "gone" });
    const nav = new FakeNavigation("/inbox/missing");
    const store = newStore(api, nav);

    await store.start();

    expect(store.detailState.value.kind).toBe("error");
    store.dispose();
  });

  it("marks an unread conversation read once when it is genuinely opened", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreadDetail("k1", {
        key: "k1",
        subject: "Subject",
        folders: [],
        unread: true,
        starred: false,
        hasAttachment: false,
        messages: [
          {
            id: 7,
            from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
            to: [],
            cc: [],
            replyTo: "",
            subject: "Subject",
            snippet: "",
            date: "2024-03-04T14:14:00Z",
            folders: [],
            unread: true,
            starred: false,
            hasAttachment: false,
            parts: [],
          },
        ],
      });
    const store = newStore(api, new FakeNavigation("/inbox"));

    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });

    await until(() => api.actionCalls().length === 1);
    expect(api.actionCalls()[0]).toMatchObject({ op: "mark_read", threads: ["k1"], view: "inbox" });
    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.unread).toBe(false);
    expect(store.detailState.value.detail.messages[0]?.unread).toBe(false);

    // Reopening a cached conversation is not a new navigation that re-marks it.
    await store.showRoute({ view: "inbox", page: 1 });
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    expect(api.actionCalls()).toHaveLength(1);
    store.dispose();
  });

  it("does not mark read on a hover prefetch or a failed open", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreadDetailError({ status: 404, code: "not_found", message: "gone" });
    const clock = new FakeClock();
    const store = createShellStore({
      api,
      navigation: new FakeNavigation("/inbox"),
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
    });
    store.setSession(session);

    store.prefetch("k1");
    clock.advance(150);
    await flush();
    expect(api.actionCalls()).toHaveLength(0);

    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    expect(store.detailState.value.kind).toBe("error");
    expect(api.actionCalls()).toHaveLength(0);
    store.dispose();
  });
});

describe("createShellStore read-state updates (velo-2dn)", () => {
  const inboxChip = { id: 1, name: "INBOX", role: "inbox" };
  const projectsChip = { id: 2, name: "Projects", role: null };
  const sentChip = { id: 3, name: "Sent", role: "sent" };

  function row(
    key: string,
    subject: string,
    unread: boolean,
    folders: readonly { id: number; name: string; role: string | null }[] = [inboxChip],
    messageCount = 1,
  ): ThreadSummary {
    return {
      key,
      subject,
      participants: [{ name: "Ann", addr: "[REDACTED_EMAIL]" }],
      messageCount,
      snippet: "s",
      date: "2024-03-04T14:14:00Z",
      folders: [...folders],
      unread,
      starred: false,
      hasAttachment: false,
    };
  }

  function detailMessage(
    id: number,
    unread: boolean,
    folders: readonly { id: number; name: string; role: string | null }[] = [inboxChip],
  ): DetailMessage {
    return {
      id,
      from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
      to: [],
      cc: [],
      replyTo: "",
      subject: "Thread",
      snippet: "",
      date: "2024-03-04T14:14:00Z",
      folders: [...folders],
      unread,
      starred: false,
      hasAttachment: false,
      parts: [],
    };
  }

  function detail(key: string, messages: readonly DetailMessage[]): ThreadDetail {
    const folders = new Map<number, { id: number; name: string; role: string | null }>();
    for (const m of messages) {
      for (const f of m.folders) {
        folders.set(f.id, f);
      }
    }

    return {
      key,
      subject: "Thread",
      folders: [...folders.values()],
      messages: [...messages],
      unread: messages.some((m) => m.unread),
      starred: false,
      hasAttachment: false,
    };
  }

  function unreadDetail(key: string): ThreadDetail {
    return detail(key, [detailMessage(7, true)]);
  }

  function folderUnread(store: ReturnType<typeof newStore>, id = 1): number | undefined {
    return store.folders.value?.folders.find((f) => f.id === id)?.unread;
  }

  function readyListRow(store: ReturnType<typeof newStore>, index = 0): boolean | undefined {
    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }

    return state.response.items[index]?.unread;
  }

  it("marks the cached row read and updates folder counts and title with no refetch", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 2 }],
        delim: "/",
      })
      .onThreads("inbox", { total: 2, items: [row("k1", "Unread one", true), row("k2", "Unread two", true)] })
      .onThreadDetail("k1", unreadDetail("k1"));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    expect(nav.titleText()).toBe("Inbox (2) – Vélo");

    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    await until(() => store.toasts.value.length > 0 && store.toasts.value[0]?.undo !== undefined);

    // The read-state update moved the folder count and title before any refetch.
    expect(folderUnread(store)).toBe(1);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.unread).toBe(false);
    expect(store.detailState.value.detail.messages[0]?.unread).toBe(false);

    // Returning to the list is a cache hit: no second threads request, and the
    // cached page already shows the opened row read.
    await store.showRoute({ view: "inbox", page: 1 });
    expect(api.calls.filter((c) => c.kind === "threads")).toHaveLength(1);
    expect(readyListRow(store)).toBe(false);

    // Reopening uses the cached read detail and does not mark-read again.
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    expect(api.threadCalls()).toHaveLength(1);
    expect(api.actionCalls()).toHaveLength(1);
    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.messages[0]?.unread).toBe(false);
    store.dispose();
  });

  it("shows the optimistic read, then reverts the row, detail and folder count when mark-read fails", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 1 }],
        delim: "/",
      })
      .onThreads("inbox", { total: 1, items: [row("k1", "Unread one", true)] })
      .onThreadDetail("k1", unreadDetail("k1"))
      .onActionError({ status: 502, code: "mail_server_error", message: "The mail server couldn't complete that change." })
      .holdActions();
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    await until(() => api.heldActionCount === 1);

    // Optimistic state while the request is in flight.
    expect(folderUnread(store)).toBe(0);
    expect(nav.titleText()).toBe("Inbox – Vélo");
    expect(readyListRow(store)).toBe(false);
    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.unread).toBe(false);
    expect(store.detailState.value.detail.messages[0]?.unread).toBe(false);

    api.releaseActions();
    await until(() => store.toasts.value.length > 0);

    expect(api.actionCalls()).toHaveLength(1);
    expect(folderUnread(store)).toBe(1);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.unread).toBe(true);
    expect(store.detailState.value.detail.messages[0]?.unread).toBe(true);

    await store.showRoute({ view: "inbox", page: 1 });
    expect(readyListRow(store)).toBe(true);
    store.dispose();
  });

  it("reverts only the unread rows of a mixed bulk mark-read on failure", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 1 }],
        delim: "/",
      })
      .onThreads("inbox", {
        total: 2,
        items: [row("k1", "Unread one", true), row("k2", "Already read", false)],
      })
      .onActionError({ status: 502, code: "mail_server_error", message: "Refused." })
      .holdActions();
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    const pending = store.performAction({ op: "mark_read", threads: ["k1", "k2"], view: "inbox" });
    await until(() => api.heldActionCount === 1);
    expect(readyListRow(store, 0)).toBe(false);
    expect(readyListRow(store, 1)).toBe(false);
    expect(folderUnread(store)).toBe(0);

    api.releaseActions();
    await pending;
    await flush();

    // k1 was unread so it comes back; k2 was already read and must stay read.
    expect(readyListRow(store, 0)).toBe(true);
    expect(readyListRow(store, 1)).toBe(false);
    expect(folderUnread(store)).toBe(1);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    store.dispose();
  });

  it("reverts only the messages that were unread in a multi-message conversation", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 1 }],
        delim: "/",
      })
      .onThreads("inbox", {
        total: 1,
        items: [row("k1", "Thread", true, [inboxChip], 2)],
      })
      .onThreadDetail("k1", detail("k1", [detailMessage(7, true), detailMessage(8, false)]))
      .onActionError({ status: 502, code: "mail_server_error", message: "Refused." })
      .holdActions();
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    await until(() => api.heldActionCount === 1);

    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.messages.map((m) => m.unread)).toEqual([false, false]);
    expect(folderUnread(store)).toBe(0);

    api.releaseActions();
    await until(() => store.toasts.value.length > 0);

    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    // The already-read second message must not flip to unread on revert.
    expect(store.detailState.value.detail.messages.map((m) => m.unread)).toEqual([true, false]);
    expect(store.detailState.value.detail.unread).toBe(true);
    expect(folderUnread(store)).toBe(1);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    store.dispose();
  });

  it("marks only the newest message unread and counts its folder", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [
          { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 },
          { id: 2, name: "Projects", parentId: null, role: null, total: 1, unread: 0 },
        ],
        delim: "/",
      })
      .onThreads("inbox", {
        total: 1,
        items: [row("k1", "Thread", false, [inboxChip, projectsChip], 2)],
      })
      .onThreadDetail("k1", detail("k1", [detailMessage(7, false, [projectsChip]), detailMessage(8, false)]));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    await store.performAction({ op: "mark_unread", threads: ["k1"], view: "inbox" });

    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    // The newest message (last in oldest-first order) is in INBOX; the older
    // message in Projects stays read and Projects' count is untouched.
    expect(store.detailState.value.detail.messages.map((m) => m.unread)).toEqual([false, true]);
    expect(folderUnread(store, 1)).toBe(1);
    expect(folderUnread(store, 2)).toBe(0);
    expect(readyListRow(store)).toBe(true);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    store.dispose();
  });

  it("counts each unread message once across detail, cached copies and the list", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 5, unread: 5 }],
        delim: "/",
      })
      .onThreads("inbox", {
        total: 2,
        items: [row("k1", "Thread", true, [inboxChip], 2), row("k2", "Other", true, [inboxChip], 1)],
      })
      .onThreadDetail("k1", detail("k1", [detailMessage(7, true), detailMessage(8, true)]));
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "k1" });
    await until(() => api.actionCalls().length === 1 && store.folders.value?.folders[0]?.unread === 3);

    // Two unread messages decrease the folder count by two (not once per
    // list row, detail state and cached copy) and the unrelated row stays put.
    expect(folderUnread(store)).toBe(3);
    if (store.detailState.value.kind !== "ready") {
      throw new Error("expected ready detail");
    }

    expect(store.detailState.value.detail.messages.map((m) => m.unread)).toEqual([false, false]);
    await flush();
    expect(folderUnread(store)).toBe(3);
    expect(nav.titleText()).toBe("Inbox (3) – Vélo");
    store.dispose();
  });

  it("does not decrement Sent when marking a multi-folder conversation read from the list", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [
          { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 1 },
          { id: 3, name: "Sent", parentId: null, role: "sent", total: 5, unread: 5 },
        ],
        delim: "/",
      })
      .onThreads("inbox", {
        total: 1,
        items: [row("k1", "Thread", true, [inboxChip, sentChip])],
      });
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    await store.performAction({ op: "mark_read", threads: ["k1"], view: "inbox" });

    expect(readyListRow(store)).toBe(false);
    expect(folderUnread(store, 1)).toBe(0);
    expect(folderUnread(store, 3)).toBe(5);
    expect(nav.titleText()).toBe("Inbox – Vélo");
    store.dispose();
  });

  it("does not increment a zero folder count when a clamped mark-read fails", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 }],
        delim: "/",
      })
      .onThreads("inbox", { total: 1, items: [row("k1", "Unread one", true)] })
      .onActionError({ status: 502, code: "mail_server_error", message: "Refused." })
      .holdActions();
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);

    await store.start();
    const pending = store.performAction({ op: "mark_read", threads: ["k1"], view: "inbox" });
    await until(() => api.heldActionCount === 1);
    expect(readyListRow(store)).toBe(false);
    expect(folderUnread(store)).toBe(0);

    api.releaseActions();
    await pending;
    await flush();

    expect(readyListRow(store)).toBe(true);
    expect(folderUnread(store)).toBe(0);
    store.dispose();
  });

  it("reverts a read update when action_failed arrives before a 200 reply", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 1 }],
        delim: "/",
      })
      .onThreads("inbox", { total: 1, items: [row("k1", "Unread one", true)] })
      .holdActions();
    const events = new FakeEventSourceFactory();
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav, () => undefined, events);

    await store.start();
    const pending = store.performAction({ op: "mark_read", threads: ["k1"], view: "inbox" });
    await until(() => api.heldActionCount === 1);
    expect(readyListRow(store)).toBe(false);
    expect(folderUnread(store)).toBe(0);
    expect(nav.titleText()).toBe("Inbox – Vélo");

    events.last()?.push("action_failed", { action_id: "action-1", message: "The mail server couldn't complete that change." });
    api.releaseActions();
    await pending;
    await until(() => store.toasts.value.length > 0 && readyListRow(store) === true);

    expect(store.toasts.value[0]?.message).toBe("The mail server couldn't complete that change.");
    expect(readyListRow(store)).toBe(true);
    expect(folderUnread(store)).toBe(1);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    store.dispose();
  });

  it("updates a message row and its folder count for mark_read and mark_unread", async () => {
    const messageRow: MessageSummary = {
      id: 9,
      threadKey: "k1",
      from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
      subject: "One message",
      snippet: "s",
      date: "2024-03-04T14:14:00Z",
      folder: { id: 1, name: "INBOX", role: "inbox" },
      unread: true,
      starred: false,
      hasAttachment: false,
    };
    const api = new FakeApi()
      .onFolders({
        folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 1 }],
        delim: "/",
      })
      .onThreads("inbox", { total: 1, items: [messageRow] });
    const nav = new FakeNavigation("/inbox");
    const store = newStore(api, nav);
    store.setSession({ ...session, settings: { ...session.settings, conversationView: false } });

    await store.start();
    await store.performAction({ op: "mark_read", messages: [9], view: "inbox" });
    expect((store.listState.value.kind === "ready" ? store.listState.value.response.items[0] : null)?.unread).toBe(false);
    expect(folderUnread(store)).toBe(0);
    expect(nav.titleText()).toBe("Inbox – Vélo");

    await store.performAction({ op: "mark_unread", messages: [9], view: "inbox" });
    expect((store.listState.value.kind === "ready" ? store.listState.value.response.items[0] : null)?.unread).toBe(true);
    expect(folderUnread(store)).toBe(1);
    expect(nav.titleText()).toBe("Inbox (1) – Vélo");
    store.dispose();
  });
});

// flush lets pending promise continuations run without any real timer.
async function flush(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

// until spins on microtasks until the predicate holds, without any sleeping.
async function until(predicate: () => boolean): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (predicate()) {
      return;
    }

    await Promise.resolve();
  }

  throw new Error("until: predicate never became true");
}

describe("createShellStore search (030)", () => {
  function searchPage(query: string, searching: boolean, total = 1): ThreadsResponse {
    return { total, items: [page(total, query).items[0]!], searching, query };
  }

  function searchStore(api: FakeApi, nav: FakeNavigation, clock = new FakeClock()) {
    const store = createShellStore({
      api,
      navigation: nav,
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
      eventSource: () => ({ addEventListener: () => undefined, close: () => undefined }),
    });
    store.setSession(session);
    return store;
  }

  it("sends one request per query, keeping two queries in separate cache entries", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreads("search:quokka", searchPage("quokka", false))
      .onThreads("search:wombat", searchPage("wombat", false));
    const nav = new FakeNavigation("/search/quokka");
    const store = searchStore(api, nav);

    await store.start();
    await store.showRoute({ view: "search", query: "wombat", page: 1 });
    const searches = () => api.calls.filter((c) => c.kind === "threads" && c.query.view === "search");

    // Two distinct queries: two requests, each carrying its own q.
    expect(searches().map((c) => (c.kind === "threads" ? c.query.q : ""))).toEqual(["quokka", "wombat"]);

    // Back to quokka: served from its own cache entry, no third request.
    await store.showRoute({ view: "search", query: "quokka", page: 1 });
    expect(searches()).toHaveLength(2);
    store.dispose();
  });

  it("keeps the query through pagination and sends it with each page", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("search:quokka", searchPage("quokka", false));
    const nav = new FakeNavigation("/search/quokka");
    const store = searchStore(api, nav);

    await store.start();
    await store.showRoute({ view: "search", query: "quokka", page: 2 });

    const last = api.calls.filter((c) => c.kind === "threads").at(-1);
    expect(last?.kind === "threads" ? last.query.q : undefined).toBe("quokka");
    expect(last?.kind === "threads" ? last.query.page : undefined).toBe(2);
    store.dispose();
  });

  it("opens a row with view=search and no q", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreads("search:quokka", searchPage("quokka", false))
      .onThreadDetail("k1", {
        key: "k1",
        subject: "Quokka",
        folders: [],
        messages: [],
        unread: false,
        starred: false,
        hasAttachment: false,
      });
    const nav = new FakeNavigation("/search/quokka");
    const store = searchStore(api, nav);

    await store.start();
    await store.showRoute({ view: "search", query: "quokka", page: 1, threadKey: "k1" });

    const detail = api.threadCalls().at(-1);
    expect(detail?.query).toEqual({ view: "search" });
    store.dispose();
  });

  it("raises the notice from the answer and clears it on a matching search_more, refetching once", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    // The first answer reports a running pass. The refetch after search_more
    // answers with the merged rows and, as the server does for every search
    // request, searching=true because it submits another pass: that answer must
    // not bring the notice back.
    let calls = 0;
    api.threads = async (query) => {
      calls++;

      return searchPage(query.q ?? "", true);
    };
    const nav = new FakeNavigation("/search/quokka");
    const events = new FakeEventSourceFactory();
    const store = createShellStore({
      api,
      navigation: nav,
      clock: new FakeClock(),
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
      eventSource: events.open,
    });
    store.setSession(session);

    await store.start();
    expect(store.searching.value).toBe(true);
    expect(calls).toBe(1);

    events.last()?.push("search_more", { query: "quokka" });
    await flush();

    // The notice is gone and exactly one refetch ran.
    expect(store.searching.value).toBe(false);
    expect(calls).toBe(2);
    store.dispose();
  });

  it("clears the notice without a refetch on a search_more that merged nothing", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("search:quokka", searchPage("quokka", true));
    const nav = new FakeNavigation("/search/quokka");
    const events = new FakeEventSourceFactory();
    const store = createShellStore({
      api,
      navigation: nav,
      clock: new FakeClock(),
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
      eventSource: events.open,
    });
    store.setSession(session);

    await store.start();
    expect(store.searching.value).toBe(true);
    const before = api.calls.filter((c) => c.kind === "threads").length;

    events.last()?.push("search_more", { query: "quokka", merged: false });
    await flush();

    expect(store.searching.value).toBe(false);
    expect(api.calls.filter((c) => c.kind === "threads").length).toBe(before);
    store.dispose();
  });

  it("refetches when a list read overlaps a star, so a stale answer cannot unstar the row", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    const answers: ((response: ThreadsResponse) => void)[] = [];
    api.threads = () => new Promise<ThreadsResponse>((resolve) => answers.push(resolve));
    const events = new FakeEventSourceFactory();
    const store = createShellStore({
      api,
      navigation: new FakeNavigation("/search/quokka"),
      clock: new FakeClock(),
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
      eventSource: events.open,
    });
    store.setSession(session);
    const row = searchPage("quokka", false).items[0]!;
    const unstarred = { ...searchPage("quokka", false), items: [{ ...row, starred: false }] };
    const starredRow = () => {
      const state = store.listState.value;
      return state.kind === "ready" && state.response.items[0]?.starred;
    };

    const started = store.start();
    await flush();
    answers[0]!(unstarred);
    await started;

    events.last()?.push("changed", { threads: [], folders: [] });
    await flush();
    expect(answers).toHaveLength(2);
    await store.actOnCurrentOrSelection("star");
    answers[1]!(unstarred);
    await flush();

    expect(answers).toHaveLength(3);
    answers[2]!({ ...unstarred, items: [{ ...row, starred: true }] });
    await flush();
    expect(starredRow()).toBe(true);
    store.dispose();
  });

  it("does not raise the notice when search_more overtakes the searching answer", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    const events = new FakeEventSourceFactory();
    let calls = 0;
    api.threads = async (query) => {
      calls++;
      events.last()?.push("search_more", { query: "quokka", merged: false });

      return searchPage(query.q ?? "", true);
    };
    const nav = new FakeNavigation("/search/quokka");
    const store = createShellStore({
      api,
      navigation: nav,
      clock: new FakeClock(),
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
      eventSource: events.open,
    });
    store.setSession(session);

    await store.start();

    expect(store.searching.value).toBe(false);
    expect(calls).toBe(1);
    store.dispose();
  });

  it("ignores a search_more for another query", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("search:quokka", searchPage("quokka", true));
    const nav = new FakeNavigation("/search/quokka");
    const events = new FakeEventSourceFactory();
    const store = createShellStore({
      api,
      navigation: nav,
      clock: new FakeClock(),
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
      eventSource: events.open,
    });
    store.setSession(session);

    await store.start();
    const before = api.calls.filter((c) => c.kind === "threads").length;
    events.last()?.push("search_more", { query: "wombat" });
    await flush();

    expect(store.searching.value).toBe(true);
    expect(api.calls.filter((c) => c.kind === "threads").length).toBe(before);
    store.dispose();
  });

  it("clears the notice on a later non-searching answer", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" });
    let calls = 0;
    api.threads = async (query) => {
      calls++;

      return searchPage(query.q ?? "", calls === 1, 1);
    };
    const nav = new FakeNavigation("/search/quokka");
    const store = searchStore(api, nav);

    await store.start();
    expect(store.searching.value).toBe(true);

    await store.refresh();
    expect(store.searching.value).toBe(false);
    store.dispose();
  });

  it("drops the notice at the client deadline with no refetch", async () => {
    const clock = new FakeClock();
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("search:quokka", searchPage("quokka", true));
    const nav = new FakeNavigation("/search/quokka");
    const store = searchStore(api, nav, clock);

    await store.start();
    expect(store.searching.value).toBe(true);

    const before = api.calls.filter((c) => c.kind === "threads").length;
    clock.advance(30_000);
    await flush();

    expect(store.searching.value).toBe(false);
    expect(api.calls.filter((c) => c.kind === "threads").length).toBe(before);
    store.dispose();
  });

  it("replaces the URL with the canonical key from a stale-key detail and sends no second request", async () => {
    const api = new FakeApi()
      .onFolders({ folders: [], delim: "/" })
      .onThreads("search:quokka", searchPage("quokka", false))
      .onThreadDetail("old-key", {
        key: "canonical-key",
        subject: "Quokka",
        folders: [],
        messages: [],
        unread: false,
        starred: false,
        hasAttachment: false,
      });
    const nav = new FakeNavigation("/search/quokka/old-key");
    const store = searchStore(api, nav);

    await store.start();
    await flush();

    expect(nav.path()).toBe("/search/quokka/canonical-key");
    expect(store.route.value.threadKey).toBe("canonical-key");
    // Only the one detail request was made; the replace did not refetch.
    expect(api.threadCalls()).toHaveLength(1);
    store.dispose();
  });
});

describe("createShellStore settings (031)", () => {
  it("loads no threads for a settings route", async () => {
    const api = new FakeApi().onFolders({ folders: [], delim: "/" }).onThreads("inbox", { total: 0, items: [] });
    const nav = new FakeNavigation("/settings/general");
    const store = newStore(api, nav);

    await store.start();

    // No /api/threads request is made for a shell screen.
    expect(api.calls.some((c) => c.kind === "threads")).toBe(false);
    expect(store.route.value).toEqual({ view: "settings", tab: "general", page: 1 });
    store.dispose();
  });

  it("signOut(false) collapses to sign-in via onSignedOut", async () => {
    const api = new FakeApi();
    let signedOut = 0;
    const store = newStore(api, new FakeNavigation("/inbox"), () => {
      signedOut++;
    });

    await store.signOut(false);

    expect(api.calls.some((c) => c.kind === "signOut" && c.others === false)).toBe(true);
    expect(signedOut).toBe(1);
    store.dispose();
  });

  it("signOut(true) keeps the session (no onSignedOut)", async () => {
    const api = new FakeApi();
    let signedOut = 0;
    const store = newStore(api, new FakeNavigation("/inbox"), () => {
      signedOut++;
    });

    await store.signOut(true);

    expect(api.calls.some((c) => c.kind === "signOut" && c.others === true)).toBe(true);
    expect(signedOut).toBe(0);
    store.dispose();
  });
});
