import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { createShellStore } from "./store";
import type { ApiError, SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";

// The shell store's handling of the §14.3 event stream (020, plan §5). Driven by
// FakeEventSource and FakeClock: push delivers a frame and returns after the
// handler ran, so every assertion is synchronous and no real timer or socket is
// involved (TESTING §3.1, §10).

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

const folders = {
  folders: [
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 2 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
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

function detail(key: string): ThreadDetail {
  return {
    key,
    subject: "subject",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    messages: [],
    unread: false,
    starred: false,
    hasAttachment: false,
  };
}

function newStore(
  api: FakeApi,
  nav: FakeNavigation,
  events: FakeEventSourceFactory,
  clock = new FakeClock(),
  onSignedOut: () => void = () => undefined,
) {
  const store = createShellStore({
    api,
    navigation: nav,
    clock,
    eventSource: events.open,
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut,
  });
  store.setSession(session);
  return store;
}

function threadCalls(api: FakeApi): number {
  return api.calls.filter((c) => c.kind === "threads").length;
}

/** flush drains the resolved-promise chain the recovery path awaits. */
async function flush(): Promise<void> {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve();
  }
}

describe("shell events", () => {
  it("opens exactly one stream on start and disposes it on dispose", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    // A second start (a re-render) must not open a duplicate stream.
    await store.start();

    expect(events.sources).toHaveLength(1);
    expect(events.sources[0]?.url).toBe("/api/events");
    expect(events.sources[0]).toBeTruthy();

    store.dispose();
    expect(events.sources[0]?.closed).toBe(true);
  });

  it("tracks the connection state from the stream open and error events", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.connection.value).toBe("connecting");

    events.last()?.open();
    expect(store.connection.value).toBe("connected");

    events.last()?.fail();
    expect(store.connection.value).toBe("disconnected");

    events.last()?.open();
    expect(store.connection.value).toBe("connected");
    store.dispose();
  });

  it("reconciles folders and the visible page when the stream opens after an empty first read", async () => {
    // The first HTTP reads can finish before the SSE subscription exists, so
    // the worker's first-sync `done` frame is published with no listener. The
    // stream's open event must re-read the state once the subscription is live.
    const api = new FakeApi().onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.folders.value?.folders).toHaveLength(0);
    const foldersBefore = api.calls.filter((c) => c.kind === "folders").length;
    const threadsBefore = threadCalls(api);

    api.onFolders(folders);
    events.last()?.open();
    await flush();

    expect(api.calls.filter((c) => c.kind === "folders").length).toBe(foldersBefore + 1);
    expect(threadCalls(api)).toBe(threadsBefore + 1);
    expect(store.folders.value?.folders).toHaveLength(2);
    expect(store.connection.value).toBe("connected");
    store.dispose();
  });

  it("reconciles once if the stream opens while start is still loading", async () => {
    let releaseThreads: () => void = () => undefined;
    const threadGate = new Promise<ThreadsResponse>((resolve) => {
      releaseThreads = () => resolve(page(1, "x"));
    });
    const api = new FakeApi().onFolders(folders);
    let threadRequests = 0;
    api.threads = async () => {
      threadRequests++;
      return threadGate;
    };
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    const starting = store.start();
    for (let i = 0; i < 10 && threadRequests === 0; i++) {
      await Promise.resolve();
    }
    expect(threadRequests).toBe(1);
    events.last()?.open();
    const before = api.calls.filter((c) => c.kind === "folders").length;

    releaseThreads();
    await starting;
    await flush();

    // One load for start and one reconciliation after the open arrived.
    expect(api.calls.filter((c) => c.kind === "folders").length).toBe(before + 1);
    expect(threadRequests).toBe(2);
    store.dispose();
  });

  it("updates navigation counts and the title from a counts event", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(nav.titleText()).toBe("Inbox (2) – Vélo");

    events.last()?.push("counts", { folders: [{ id: 1, total: 40, unread: 9 }] });

    const inbox = store.folders.value?.folders.find((f) => f.id === 1);
    expect(inbox?.total).toBe(40);
    expect(inbox?.unread).toBe(9);
    expect(nav.titleText()).toBe("Inbox (9) – Vélo");
    store.dispose();
  });

  it("refetches the visible list only when its folder changed", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const before = threadCalls(api);

    // A change to an unrelated folder does not refetch the inbox.
    events.last()?.push("changed", { threads: [], folders: [2] });
    expect(threadCalls(api)).toBe(before);

    // A change to the inbox's own folder refetches.
    events.last()?.push("changed", { threads: [], folders: [1] });
    expect(threadCalls(api)).toBe(before + 1);
    store.dispose();
  });

  it("keeps the ready list mounted while the same page refreshes", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.listState.value.kind).toBe("ready");

    let release: () => void = () => undefined;
    const gate = new Promise<ThreadsResponse>((resolve) => {
      release = () => resolve(page(1, "updated"));
    });
    api.threads = async () => gate;

    const kinds: string[] = [];
    const stop = store.listState.subscribe((state) => kinds.push(state.kind));
    events.last()?.push("changed", { threads: [], folders: [1] });
    expect(store.listState.value.kind).toBe("ready");
    release();
    await flush();
    stop();

    expect(kinds.every((kind) => kind === "ready")).toBe(true);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.items[0]?.subject).toBe("updated");
    store.dispose();
  });

  it("refetches the Spam view on a change to the junk folder", async () => {
    // The route view vocabulary is not the folder role vocabulary: /spam is
    // served by the `junk` role, so a changed hint naming that folder must
    // refresh the open list (review B2, SPEC §8.3).
    const spamFolders = {
      folders: [
        { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 2 },
        { id: 3, name: "Junk", parentId: null, role: "junk", total: 0, unread: 0 },
      ],
      delim: "/",
    };
    const api = new FakeApi().onFolders(spamFolders).onThreads("spam", page(1, "x"));
    const nav = new FakeNavigation("/spam");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const before = threadCalls(api);

    // A change to the inbox does not affect Spam.
    events.last()?.push("changed", { threads: [], folders: [1] });
    expect(threadCalls(api)).toBe(before);

    // A junk-folder change does.
    events.last()?.push("changed", { threads: [], folders: [3] });
    expect(threadCalls(api)).toBe(before + 1);
    store.dispose();
  });

  it("refetches Starred and All Mail when a non-junk/trash folder changes", async () => {
    const mixedFolders = {
      folders: [
        { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 2 },
        { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
        { id: 3, name: "Junk", parentId: null, role: "junk", total: 0, unread: 0 },
      ],
      delim: "/",
    };

    for (const view of ["starred", "all"] as const) {
      const api = new FakeApi().onFolders(mixedFolders).onThreads(view, page(1, "x"));
      const nav = new FakeNavigation(`/${view}`);
      const events = new FakeEventSourceFactory();
      const store = newStore(api, nav, events);

      await store.start();
      const before = threadCalls(api);

      // Junk is outside both aggregate views.
      events.last()?.push("changed", { threads: [], folders: [3] });
      expect(threadCalls(api)).toBe(before);

      // A normal folder change is inside both.
      events.last()?.push("changed", { threads: [], folders: [2] });
      expect(threadCalls(api)).toBe(before + 1);
      store.dispose();
    }
  });

  it("refetches an open conversation only when its thread key changed", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const before = api.calls.filter((c) => c.kind === "thread").length;

    events.last()?.push("changed", { threads: ["other"], folders: [] });
    expect(api.calls.filter((c) => c.kind === "thread").length).toBe(before);

    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    expect(api.calls.filter((c) => c.kind === "thread").length).toBe(before + 1);
    store.dispose();
  });

  it("keeps the open conversation on screen while a changed hint revalidates it (velo-0l0)", async () => {
    // A read-state or sync hint refetches the open thread. Dropping to the
    // loading state in between unmounts the conversation and loses the reader's
    // scroll position, so the ready detail must stay put until the answer lands.
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.detailState.value.kind).toBe("ready");

    const kinds: string[] = [];
    const stop = store.detailState.subscribe((state) => kinds.push(state.kind));
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    expect(store.detailState.value.kind).toBe("ready");
    await flush();
    stop();

    expect(api.threadCalls()).toHaveLength(2);
    expect(kinds.every((kind) => kind === "ready")).toBe(true);
    store.dispose();
  });

  it("keeps the same detail object when the revalidated answer is unchanged (velo-0l0)", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const before = store.detailState.value;

    // A structurally equal answer arrives as a fresh object from the network.
    api.onThreadDetail("k1", JSON.parse(JSON.stringify(detail("k1"))) as ThreadDetail);
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    await flush();

    expect(api.threadCalls()).toHaveLength(2);
    expect(store.detailState.value).toBe(before);
    store.dispose();
  });

  it("replaces the detail in place when the revalidated answer differs (velo-0l0)", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();

    api.onThreadDetail("k1", { ...detail("k1"), subject: "renamed" });
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    expect(store.detailState.value.kind).toBe("ready");
    await flush();

    const state = store.detailState.value;
    expect(state.kind === "ready" && state.detail.subject).toBe("renamed");
    store.dispose();
  });

  it("keeps the ready detail through a failed background revalidation (velo-0l0)", async () => {
    // A 503 and a dropped connection are transient: the reader keeps the thread
    // (and their place in it) and gets a toast, not an error screen.
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const before = store.detailState.value;
    expect(before.kind).toBe("ready");

    api.onThreadDetailError({ status: 503, code: "unavailable", message: "try later" });
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    await flush();
    expect(store.detailState.value).toBe(before);
    expect(store.toasts.value).toHaveLength(1);

    api.onThreadDetailError(new TypeError("network down") as unknown as ApiError);
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    await flush();
    expect(store.detailState.value).toBe(before);
    expect(api.threadCalls()).toHaveLength(3);
    store.dispose();
  });

  it("keeps the ready detail through a background syncing 503 without a toast", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const before = store.detailState.value;

    api.onThreadDetailError({ status: 503, code: "syncing", message: "syncing" });
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    await flush();

    expect(store.detailState.value).toBe(before);
    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });

  it("replaces the ready detail with an error when a background refetch finds the thread gone", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();

    api.onThreadDetailError({ status: 404, code: "not_found", message: "gone" });
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    await flush();

    expect(store.detailState.value.kind).toBe("error");
    store.dispose();
  });

  it("signs out when a background refetch answers 401", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    let signedOut = 0;
    const store = newStore(api, nav, events, new FakeClock(), () => signedOut++);

    await store.start();
    const before = store.detailState.value;

    api.onThreadDetailError({ status: 401, code: "signed_out", message: "signed out" });
    events.last()?.push("changed", { threads: ["k1"], folders: [] });
    await flush();

    expect(signedOut).toBe(1);
    expect(store.detailState.value).toBe(before);
    store.dispose();
  });

  it("shows loading when a different conversation opens, not a stale detail", async () => {
    const api = new FakeApi().onFolders(folders).onThreadDetail("k1", detail("k1")).onThreadDetail("k2", detail("k2"));
    const nav = new FakeNavigation("/inbox/k1");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    const open = store.showRoute({ view: "inbox", page: 1, threadKey: "k2" });
    expect(store.detailState.value.kind).toBe("loading");
    await open;

    expect(store.detailState.value.kind).toBe("ready");
    store.dispose();
  });

  it("shows first-sync progress then clears it on done", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.syncProgress.value).toBeNull();

    events.last()?.push("sync", { phase: "syncing", folder: "Inbox", done: 1, total: 4 });
    expect(store.syncProgress.value).toEqual({ phase: "syncing", folder: "Inbox", done: 1, total: 4 });

    events.last()?.push("sync", { phase: "done", done: 4, total: 4 });
    expect(store.syncProgress.value).toBeNull();
    store.dispose();
  });

  it("accepts a sync frame without a folder and keeps the folder when present", async () => {
    // The worker can publish progress with or without a folder name (an early
    // pass or a generic frame), and the store must not fabricate one (velo-r7h).
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();

    events.last()?.push("sync", { phase: "syncing", done: 2, total: 5 });
    expect(store.syncProgress.value).toEqual({ phase: "syncing", done: 2, total: 5 });
    expect(store.syncProgress.value?.folder).toBeUndefined();

    events.last()?.push("sync", { phase: "syncing", folder: "INBOX", done: 2, total: 5 });
    expect(store.syncProgress.value?.folder).toBe("INBOX");
    store.dispose();
  });

  it("recovers the list when the first sync finishes after an empty first read", async () => {
    // The sign-in read can race the worker's first sync: folders and threads
    // answer empty, and a later `changed` hint cannot match an unknown folder.
    // The sync `done` frame must reload the tree and the visible page (037).
    const api = new FakeApi().onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.folders.value?.folders).toHaveLength(0);
    expect(store.listState.value.kind).toBe("ready");
    const before = threadCalls(api);

    // The sync completes and the cache is now populated.
    api.onFolders(folders);
    events.last()?.push("sync", { phase: "done", done: 4, total: 4 });
    await flush();

    expect(store.folders.value?.folders).toHaveLength(2);
    expect(threadCalls(api)).toBe(before + 1);
    expect(store.listState.value.kind).toBe("ready");
    store.dispose();
  });

  it("refreshes the visible list when the first sync finishes with folders already loaded", async () => {
    // The folder read can win while the initial thread read raced ingest and
    // answered empty. The first-sync `done` frame must still refresh the list,
    // or the empty state persists with no `role="grid"` ever rendered (037).
    const api = new FakeApi().onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.folders.value?.folders).toHaveLength(2);
    expect(store.listState.value.kind).toBe("ready");
    const before = threadCalls(api);

    api.onThreads("inbox", page(1, "arrived"));
    events.last()?.push("sync", { phase: "done", done: 4, total: 4 });
    await flush();

    expect(threadCalls(api)).toBe(before + 1);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.items[0]?.subject).toBe("arrived");
    store.dispose();
  });

  it("refetches the visible list when the first sync finishes while it is still syncing", async () => {
    const api = new FakeApi().onFolders(folders);
    let calls = 0;
    api.threads = async () => {
      calls++;
      if (calls === 1) {
        throw { status: 503, code: "syncing", message: "Getting mail ready" };
      }

      return page(1, "ready");
    };
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(store.listState.value.kind).toBe("syncing");

    events.last()?.push("sync", { phase: "done", done: 4, total: 4 });
    await flush();

    expect(calls).toBe(2);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.items[0]?.subject).toBe("ready");
    store.dispose();
  });

  it("collapses to sign-in on signed_out and closes the stream", async () => {
    let signedOut = 0;
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events, new FakeClock(), () => {
      signedOut++;
    });

    await store.start();
    events.last()?.push("signed_out", { reason: "credentials" });

    expect(signedOut).toBe(1);
    expect(events.sources[0]?.closed).toBe(true);
    store.dispose();
  });

  it("shows an error toast for action_failed and send failed, not for sent", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();

    events.last()?.push("action_failed", { action_id: "a1", message: "That message is gone." });
    expect(store.toasts.value).toHaveLength(1);
    expect(store.toasts.value[0]?.tone).toBe("error");
    expect(store.toasts.value[0]?.message).toBe("That message is gone.");

    events.last()?.push("send", { send_id: "s1", state: "sent" });
    expect(store.toasts.value).toHaveLength(1);

    events.last()?.push("send", { send_id: "s2", state: "failed", message: "Bounced." });
    expect(store.toasts.value).toHaveLength(2);
    store.dispose();
  });

  it("ignores a malformed frame without breaking the stream", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(1, "x"));
    const nav = new FakeNavigation("/inbox");
    const events = new FakeEventSourceFactory();
    const store = newStore(api, nav, events);

    await store.start();
    expect(() => events.last()?.push("counts", "{not json")).not.toThrow();
    expect(() => events.last()?.push("changed", "[]")).not.toThrow();
    store.dispose();
  });
});
