import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { createShellStore, type ShellStore } from "./store";
import type { DetailMessage, ThreadDetail, ThreadSummary } from "../api/types";

// Starring reaches every view the tab holds, not only the visible one, and the
// server's `changed` event drops what other tabs have cached (SPEC §14.3).

const folders = {
  folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 0 }],
  delim: "/",
};

function thread(key: string, starred = false): ThreadSummary {
  return {
    key,
    subject: key,
    participants: [],
    messageCount: 1,
    snippet: "s",
    date: "2024-03-04T14:14:00Z",
    folders: [],
    unread: false,
    starred,
    hasAttachment: false,
  };
}

const message = (id: number, starred: boolean) => ({ id, starred, unread: false }) as unknown as DetailMessage;

function detail(starred: readonly boolean[]): ThreadDetail {
  return {
    key: "a",
    subject: "a",
    folders: [],
    unread: false,
    starred: starred.some(Boolean),
    hasAttachment: false,
    messages: starred.map((s, i) => message(i + 1, s)),
  };
}

const page = (...items: ThreadSummary[]) => ({ total: items.length, items });

async function newStore(api: FakeApi, path = "/inbox", events?: FakeEventSourceFactory): Promise<ShellStore> {
  const store = createShellStore({
    api,
    navigation: new FakeNavigation(path),
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
    eventSource: events?.open,
  });
  await store.start();
  return store;
}

function rows(store: ShellStore): [string, boolean][] {
  const state = store.listState.value;
  if (state.kind !== "ready") {
    throw new Error("expected ready list");
  }

  return state.response.items.map((item) => ["key" in item ? item.key : item.threadKey, item.starred]);
}

function openDetail(store: ShellStore): ThreadDetail {
  const state = store.detailState.value;
  if (state.kind !== "ready") {
    throw new Error("expected ready detail");
  }

  return state.detail;
}

const reads = (api: FakeApi) => api.calls.filter((c) => c.kind === "threads").length;

describe("starring across views", () => {
  it("reads a cached Starred page again after a star", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(thread("a"))).onThreads("starred", page());
    const store = await newStore(api);
    await store.showRoute({ view: "starred", page: 1 });
    await store.showRoute({ view: "inbox", page: 1 });

    await store.performAction({ op: "star", threads: ["a"], view: "inbox" });
    api.onThreads("starred", page(thread("a", true)));
    await store.showRoute({ view: "starred", page: 1 });

    expect(rows(store)).toEqual([["a", true]]);
    store.dispose();
  });

  it("removes an unstarred conversation from Starred at once", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("starred", page(thread("a", true), thread("b", true)))
      .holdActions();
    const store = await newStore(api, "/starred");

    const pending = store.performAction({ op: "unstar", threads: ["a"], view: "starred" });

    expect(rows(store)).toEqual([["b", true]]);
    api.releaseActions();
    await pending;
    store.dispose();
  });

  it("unstars the cached rows of other views", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page(thread("a", true)))
      .onThreads("starred", page(thread("a", true)));
    const store = await newStore(api);
    await store.showRoute({ view: "starred", page: 1 });
    const before = reads(api);

    await store.performAction({ op: "unstar", threads: ["a"], view: "starred" });
    await store.showRoute({ view: "inbox", page: 1 });

    expect(rows(store)).toEqual([["a", false]]);
    expect(reads(api)).toBe(before);
    store.dispose();
  });

  it("stars the newest message and the conversation, and unstars them all", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page(thread("a")))
      .onThreadDetail("a", detail([false, false]));
    const store = await newStore(api);
    await store.showRoute({ view: "inbox", threadKey: "a", page: 1 });

    await store.performAction({ op: "star", threads: ["a"], view: "inbox" });
    expect(openDetail(store).starred).toBe(true);
    expect(openDetail(store).messages.map((m) => m.starred)).toEqual([false, true]);

    await store.performAction({ op: "unstar", threads: ["a"], view: "inbox" });
    expect(openDetail(store).starred).toBe(false);
    expect(openDetail(store).messages.map((m) => m.starred)).toEqual([false, false]);
    store.dispose();
  });

  it("keeps the conversation starred while another of its messages is", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page(thread("a", true)))
      .onThreadDetail("a", detail([true, true]));
    const store = await newStore(api);
    await store.showRoute({ view: "inbox", threadKey: "a", page: 1 });

    await store.performAction({ op: "unstar", messages: [1], view: "inbox" });
    expect(openDetail(store).starred).toBe(true);
    await store.showRoute({ view: "inbox", page: 1 });

    expect(rows(store)).toEqual([["a", true]]);
    store.dispose();
  });

  it("puts every view back when a star fails", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page(thread("a", true)))
      .onThreads("starred", page(thread("a", true)));
    const store = await newStore(api);
    await store.showRoute({ view: "starred", page: 1 });
    const before = reads(api);

    api.onActionError({ status: 502, code: "mail_server_error", message: "Refused." });
    api.holdActions();
    const pending = store.performAction({ op: "unstar", threads: ["a"], view: "starred" });
    expect(rows(store)).toEqual([]);
    api.releaseActions();
    await pending;

    expect(rows(store)).toEqual([["a", true]]);
    await store.showRoute({ view: "inbox", page: 1 });
    expect(rows(store)).toEqual([["a", true]]);
    // Only the failure's refresh of Starred; the inbox came back from cache.
    expect(reads(api)).toBe(before + 1);
    store.dispose();
  });

  it("takes a star back when action_failed arrives before the reply", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(thread("a"))).holdActions();
    const events = new FakeEventSourceFactory();
    const store = await newStore(api, "/inbox", events);

    const pending = store.performAction({ op: "star", threads: ["a"], view: "inbox" });
    expect(rows(store)).toEqual([["a", true]]);
    events.last()?.push("action_failed", { action_id: "action-1", message: "Refused." });
    api.releaseActions();
    await pending;

    expect(rows(store)).toEqual([["a", false]]);
    store.dispose();
  });

  it("drops another view's cached page on a changed event", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page(thread("a"))).onThreads("starred", page());
    const events = new FakeEventSourceFactory();
    const store = await newStore(api, "/inbox", events);
    await store.showRoute({ view: "starred", page: 1 });
    await store.showRoute({ view: "inbox", page: 1 });

    api.onThreads("starred", page(thread("a", true)));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await store.showRoute({ view: "starred", page: 1 });

    expect(rows(store)).toEqual([["a", true]]);
    store.dispose();
  });

  it("drops a cached conversation a changed event names", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page(thread("a")))
      .onThreadDetail("a", detail([false]));
    const events = new FakeEventSourceFactory();
    const store = await newStore(api, "/inbox", events);
    await store.showRoute({ view: "inbox", threadKey: "a", page: 1 });
    await store.showRoute({ view: "inbox", page: 1 });

    api.onThreadDetail("a", detail([true]));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await store.showRoute({ view: "inbox", threadKey: "a", page: 1 });

    expect(openDetail(store).starred).toBe(true);
    store.dispose();
  });
});
