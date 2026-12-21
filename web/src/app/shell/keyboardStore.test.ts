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

// GatedDetailApi lets a test hold the non-prefetch (marking) GET open, so it
// can assert that a prefetched open already paints from cache (review B5).
class GatedDetailApi extends FakeApi {
  private holdGenuine = false;
  private gate: (() => void) | null = null;

  holdNextGenuineOpen(): void {
    this.holdGenuine = true;
  }

  isHolding(): boolean {
    return this.gate !== null;
  }

  releaseNextGenuineOpen(): void {
    this.holdGenuine = false;
    const release = this.gate;
    this.gate = null;
    release?.();
  }

  override async thread(key: string, query: Parameters<FakeApi["thread"]>[1]): Promise<ThreadDetail> {
    const detail = await super.thread(key, query);
    if (this.holdGenuine && !(query.prefetch ?? false)) {
      await new Promise<void>((resolve) => {
        this.gate = resolve;
      });
    }
    return detail;
  }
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

describe("store shift-click range selection (SPEC §15.3)", () => {
  const rows = () => page([thread("a"), thread("b"), thread("c"), thread("d")]);

  it("anchors on a plain click and ranges on a shift-click, keeping other selections", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", rows());
    const store = newStore(api);
    await store.start();

    store.selectRow("d", false);
    store.selectRow("a", false);
    store.selectRow("a", false);
    store.selectRow("b", false);
    store.selectRow("d", true);
    expect([...store.selection.value].sort()).toEqual(["b", "c", "d"]);
    store.dispose();
  });

  it("moves the anchor to the shift-clicked row", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", rows());
    const store = newStore(api);
    await store.start();

    store.selectRow("a", false);
    store.selectRow("b", true);
    store.selectRow("d", true);
    expect([...store.selection.value].sort()).toEqual(["a", "b", "c", "d"]);
    store.dispose();
  });

  it("deselects the range when the anchor was just unselected", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", rows());
    const store = newStore(api);
    await store.start();

    store.selectFilter("all");
    store.selectRow("b", false);
    store.selectRow("d", true);
    expect([...store.selection.value]).toEqual(["a"]);
    store.dispose();
  });

  it("anchors on the row `x` toggled", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", rows());
    const store = newStore(api);
    await store.start();

    store.selectActive();
    store.selectRow("c", true);
    expect([...store.selection.value].sort()).toEqual(["a", "b", "c"]);
    store.dispose();
  });

  it("treats a shift-click with no anchor as a plain click", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", rows());
    const store = newStore(api);
    await store.start();

    store.selectRow("c", true);
    expect([...store.selection.value]).toEqual(["c"]);
    store.dispose();
  });

  it("forgets the anchor when the selection is cleared or re-filtered", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", rows());
    const store = newStore(api);
    await store.start();

    store.selectRow("a", false);
    store.clearSelection();
    store.selectRow("c", true);
    expect([...store.selection.value]).toEqual(["c"]);

    store.selectRow("a", false);
    store.selectFilter("none");
    store.selectRow("d", true);
    expect([...store.selection.value]).toEqual(["d"]);
    store.dispose();
  });

  it("treats the anchor as absent after a route change", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", rows())
      .onThreads("starred", page([thread("s1"), thread("s2")]));
    const store = newStore(api);
    await store.start();

    store.selectRow("a", false);
    await store.showRoute({ view: "starred", page: 1 });
    store.selectRow("s2", true);
    expect([...store.selection.value]).toEqual(["s2"]);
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

describe("store hover prefetch (034, SPEC §15.1 P6)", () => {
  function prefetchStore(api: FakeApi, path = "/inbox") {
    const clock = new FakeClock();
    const nav = new FakeNavigation(path);
    const store = createShellStore({
      api,
      navigation: nav,
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
    });
    store.setSession(session);
    return { store, clock, nav };
  }

  it("sends nothing before 150 ms, then one prefetch request", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", detail("a"));
    const { store, clock } = prefetchStore(api);
    await store.start();

    store.prefetch("a");
    clock.advance(149);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(0);

    clock.advance(1);
    await Promise.resolve();
    await Promise.resolve();
    const calls = api.threadCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0]).toMatchObject({ key: "a", query: { prefetch: true } });
    store.dispose();
  });

  it("cancels on leave and never sends", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", detail("a"));
    const { store, clock } = prefetchStore(api);
    await store.start();

    store.prefetch("a");
    store.cancelPrefetch();
    clock.advance(500);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(0);
    store.dispose();
  });

  it("does not refetch a cached detail", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", detail("a"));
    const { store, clock } = prefetchStore(api);
    await store.start();

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(1);

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(1);
    store.dispose();
  });

  it("a genuine open of a prefetched entry still issues the non-prefetch GET", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", detail("a"));
    const { store, clock } = prefetchStore(api);
    await store.start();

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();

    await store.showRoute({ view: "inbox", page: 1, threadKey: "a" });
    const calls = api.threadCalls();
    expect(calls.map((c) => c.query.prefetch ?? false)).toEqual([true, false]);
    store.dispose();
  });

  it("a genuine open of a prefetched entry paints it from cache while the marking GET is in flight", async () => {
    // The whole point of prefetch is an instant open. Hold the non-prefetch GET
    // so we can inspect the state before it settles: the cached conversation
    // must already be ready, not a loading flash (review B5, plan §4.5).
    const cached = detail("a");
    const api = new GatedDetailApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", cached);
    const { store, clock } = prefetchStore(api);
    await store.start();

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(1);

    api.holdNextGenuineOpen();
    const open = store.showRoute({ view: "inbox", page: 1, threadKey: "a" });
    // Pump microtasks until the genuine GET has been recorded and is parked on
    // its gate; no timers or real waits (TESTING §11.5).
    for (let i = 0; i < 10 && !api.isHolding(); i++) {
      await Promise.resolve();
    }
    expect(api.isHolding()).toBe(true);

    // The marking GET is outstanding, yet the prefetched body is already shown.
    expect(api.threadCalls().map((c) => c.query.prefetch ?? false)).toEqual([true, false]);
    expect(store.detailState.value).toEqual({ kind: "ready", detail: cached });

    api.releaseNextGenuineOpen();
    await open;
    expect(store.detailState.value).toEqual({ kind: "ready", detail: cached });
    store.dispose();
  });

  it("swallows a 404 silently", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetailError({ status: 404, code: "not_found", message: "gone" });
    const { store, clock } = prefetchStore(api);
    await store.start();

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(1);
    expect(store.toasts.value).toHaveLength(0);
    expect(store.listState.value.kind).toBe("ready");
    store.dispose();
  });

  it("swallows a 503 silently", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetailError({ status: 503, code: "syncing", message: "Still syncing." });
    const clock = new FakeClock();
    let signedOut = 0;
    const store = createShellStore({
      api,
      navigation: new FakeNavigation("/inbox"),
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => {
        signedOut += 1;
      },
    });
    store.setSession(session);
    await store.start();

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(1);
    expect(store.toasts.value).toHaveLength(0);
    expect(signedOut).toBe(0);
    expect(store.listState.value.kind).toBe("ready");
    store.dispose();
  });

  it("signs out once when a prefetch answers 401", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetailError({ status: 401, code: "signed_out", message: "Signed out." });
    let signedOut = 0;
    const clock = new FakeClock();
    const store = createShellStore({
      api,
      navigation: new FakeNavigation("/inbox"),
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => {
        signedOut += 1;
      },
    });
    store.setSession(session);
    await store.start();

    store.prefetch("a");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();
    expect(signedOut).toBe(1);

    // A later hover after sign-out sends nothing and cannot sign out again.
    store.prefetch("b");
    clock.advance(150);
    await Promise.resolve();
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(1);
    expect(signedOut).toBe(1);
    store.dispose();
  });

  it("sends nothing when the prefetch was requested after sign-out", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", detail("a"));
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
    await store.start();

    await store.signOut(false);
    store.prefetch("a");
    clock.advance(500);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(0);
    store.dispose();
  });
});

describe("store act-on-row (034)", () => {
  it("acts on exactly the named row, never the selection", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b")]));
    const store = newStore(api);
    await store.start();

    store.selectFilter("all");
    await store.actOnRow(thread("b"), "star");
    expect(api.actionCalls()[0]).toMatchObject({ op: "star", threads: ["b"], view: "inbox" });
    store.dispose();
  });

  it("acts on a message row by id", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    const store = newStore(api);
    await store.start();

    const message = {
      id: 7,
      threadKey: "t7",
      from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
      subject: "s",
      snippet: "",
      date: "2024-03-04T14:14:00Z",
      folder: { id: 1, name: "INBOX", role: "inbox" },
      unread: false,
      starred: false,
      hasAttachment: false,
    };
    await store.actOnRow(message, "archive");
    expect(api.actionCalls()[0]).toMatchObject({ op: "archive", messages: [7] });
    store.dispose();
  });

  it("drops removed keys from the selection after an optimistic delete", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b")]));
    const store = newStore(api);
    await store.start();

    store.selectActive();
    expect([...store.selection.value]).toEqual(["a"]);
    await store.actOnCurrentOrSelection("delete");
    expect(store.selection.value.size).toBe(0);
    store.dispose();
  });

  it("drags a selected set and drops one view-scoped move", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page([thread("a"), thread("b")]));
    const store = newStore(api);
    await store.start();

    store.beginDrag(new Set(["a", "b"]));
    expect(store.canDropOnFolder("Archive")).toBe(true);
    await store.dropOnFolder("Archive");

    expect(api.actionCalls()[0]).toMatchObject({
      op: "move",
      threads: ["a", "b"],
      view: "inbox",
      target: "Archive",
    });
    expect(store.dragKeys.value).toBeNull();
    store.dispose();
  });

  it("refuses a drop when every row is already in the folder", async () => {
    const api = new FakeApi()
      .onFolders({
        folders: [
          { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 0, unread: 0 },
          { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
        ],
        delim: "/",
      })
      .onThreads("inbox", page([thread("a", { folders: [{ id: 2, name: "Archive", role: null }] })]));
    const store = newStore(api);
    await store.start();

    store.beginDrag(new Set(["a"]));
    expect(store.canDropOnFolder("Archive")).toBe(false);
    await store.dropOnFolder("Archive");
    expect(api.actionCalls()).toHaveLength(0);
    store.dispose();
  });
});

describe("store prefetch guards (034)", () => {
  it("cancels a pending prefetch on a route change", async () => {
    const clock = new FakeClock();
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreads("starred", page([thread("s")]))
      .onThreadDetail("a", detail("a"));
    const nav = new FakeNavigation("/inbox");
    const store = createShellStore({
      api,
      navigation: nav,
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
    });
    store.setSession(session);
    await store.start();

    store.prefetch("a");
    await store.showRoute({ view: "starred", page: 1 });
    clock.advance(500);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(0);
    store.dispose();
  });

  it("never prefetches while a drag is in progress", async () => {
    const clock = new FakeClock();
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page([thread("a")]))
      .onThreadDetail("a", detail("a"));
    const nav = new FakeNavigation("/inbox");
    const store = createShellStore({
      api,
      navigation: nav,
      clock,
      locale: "en-US",
      timeZone: "UTC",
      onSignedOut: () => undefined,
    });
    store.setSession(session);
    await store.start();

    store.beginDrag(new Set(["a"]));
    store.prefetch("a");
    clock.advance(500);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(0);
    store.dispose();
  });
});
