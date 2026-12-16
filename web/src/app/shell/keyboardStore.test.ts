import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { createShellStore } from "./store";
import type { SessionResponse, ThreadDetail, ThreadSummary, ThreadsResponse } from "../api/types";

// The shell store's keyboard-facing additions (032, plan §6): selection, the
// roving active row, act-on-current-or-selection, conversation stepping and the
// newest-undoable `z`. These drive FakeApi/FakeClock directly, no rendering.

const session: SessionResponse = {
  user: { id: 42, username: "[REDACTED_EMAIL]" },
  settings: {
    signature: "",
    senderName: "",
    conversationView: true,
    density: "default",
    pageSize: 50,
    undoSendSeconds: 5,
    images: "ask",
    theme: "system",
    shortcuts: true,
  },
  smtpCredentialsSet: false,
};

const folders = {
  folders: [
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 1 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

function thread(key: string, over: Partial<ThreadSummary> = {}): ThreadSummary {
  return {
    key,
    subject: key,
    participants: [{ name: "Ann", addr: "[REDACTED_EMAIL]" }],
    messageCount: 1,
    snippet: "s",
    date: "2024-03-04T14:14:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    ...over,
  };
}

function page(items: ThreadSummary[]): ThreadsResponse {
  return { total: items.length, items };
}

function detail(key: string): ThreadDetail {
  return {
    key,
    subject: key,
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    messages: [
      {
        id: 1,
        from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
        to: [],
        cc: [],
        replyTo: "",
        subject: key,
        snippet: "",
        date: "2024-03-04T14:14:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
  };
}

function newStore(api: FakeApi, nav = new FakeNavigation("/inbox")) {
  const store = createShellStore({
    api,
    navigation: nav,
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
  });
  store.setSession(session);
  return store;
}

describe("store selection and roving focus (032)", () => {
  it("starts with the first row active and toggles it with selectActive", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b")]));
    const store = newStore(api);
    await store.start();

    expect(store.activeIndex.value).toBe(0);
    expect(store.activeItem()).toMatchObject({ key: "a" });

    store.selectActive();
    expect([...store.selection.value]).toEqual(["a"]);
    store.selectActive();
    expect(store.selection.value.size).toBe(0);
    store.dispose();
  });

  it("moves the active row with j/k and requests focus on it", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b"), thread("c")]));
    const store = newStore(api);
    await store.start();

    store.moveActive(1);
    expect(store.activeItem()).toMatchObject({ key: "b" });
    expect(store.focusRequest.value?.target).toEqual({ kind: "row", key: "b" });

    store.moveActive(1);
    store.moveActive(1); // clamped at the end
    expect(store.activeItem()).toMatchObject({ key: "c" });
    store.dispose();
  });

  it("selects the page by each `*` filter", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", { unread: true }), thread("b", { starred: true })]));
    const store = newStore(api);
    await store.start();

    store.selectFilter("all");
    expect(store.selection.value.size).toBe(2);
    store.selectFilter("unread");
    expect([...store.selection.value]).toEqual(["a"]);
    store.selectFilter("starred");
    expect([...store.selection.value]).toEqual(["b"]);
    store.selectFilter("none");
    expect(store.selection.value.size).toBe(0);
    store.dispose();
  });

  it("clears the selection on a navigation to another page", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreads("starred", page([thread("s")]));
    const store = newStore(api);
    await store.start();

    store.selectActive();
    expect(store.selection.value.size).toBe(1);
    await store.showRoute({ view: "starred", page: 1 });
    expect(store.selection.value.size).toBe(0);
    store.dispose();
  });
});

describe("store act-on-current-or-selection (032)", () => {
  it("acts on the selection when there is one", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b")]));
    const store = newStore(api);
    await store.start();

    store.selectFilter("all");
    await store.actOnCurrentOrSelection("archive");

    expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["a", "b"], view: "inbox" });
    store.dispose();
  });

  it("acts on the active row when nothing is open or selected", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b")]));
    const store = newStore(api);
    await store.start();

    store.moveActive(1);
    await store.actOnCurrentOrSelection("star");
    expect(api.actionCalls()[0]).toMatchObject({ op: "star", threads: ["b"] });
    store.dispose();
  });

  it("acts on the open conversation", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a")])).onThreadDetail("a", detail("a"));
    const store = newStore(api);
    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "a" });

    await store.actOnCurrentOrSelection("archive");
    expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["a"] });
    store.dispose();
  });

  it("is a no-op where the target is absent", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([]));
    const store = newStore(api);
    await store.start();

    await store.actOnCurrentOrSelection("archive");
    expect(api.actionCalls()).toHaveLength(0);
    store.dispose();
  });
});

describe("store conversation stepping (032)", () => {
  const threeThreads = () =>
    new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("newest"), thread("middle"), thread("oldest")]))
      .onThreadDetail("newest", detail("newest"))
      .onThreadDetail("middle", detail("middle"))
      .onThreadDetail("oldest", detail("oldest"));

  it("steps to the older conversation within the cached page", async () => {
    const store = newStore(threeThreads());
    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "newest" });

    store.stepConversation(-1);
    await Promise.resolve();
    expect(store.route.value.threadKey).toBe("middle");
    store.dispose();
  });

  it("no-ops at the ends of the page", async () => {
    const store = newStore(threeThreads());
    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "newest" });

    store.stepConversation(1); // already the newest
    await Promise.resolve();
    expect(store.route.value.threadKey).toBe("newest");
    store.dispose();
  });

  it("archives the open conversation then opens its neighbour", async () => {
    const api = threeThreads();
    const store = newStore(api);
    await store.start();
    await store.showRoute({ view: "inbox", page: 1, threadKey: "middle" });

    await store.archiveAndStep(-1);
    expect(store.route.value.threadKey).toBe("oldest");
    expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["middle"] });
    store.dispose();
  });
});

describe("store undoNewest (032, `z`)", () => {
  it("runs the newest undoable toast's Undo and dismisses it", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onActionReply({ action_id: "act-1", undoable: true });
    const store = newStore(api);
    await store.start();

    await store.performAction({ op: "archive", threads: ["a"], view: "inbox" });
    expect(store.toasts.value).toHaveLength(1);

    store.undoNewest();
    expect(api.undoCalls()).toEqual(["act-1"]);
    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });

  it("is a no-op with no undoable toast", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([]));
    const store = newStore(api);
    await store.start();

    store.undoNewest();
    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });
});
