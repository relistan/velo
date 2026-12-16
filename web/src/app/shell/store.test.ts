import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { createShellStore } from "./store";
import type { SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";

// The shell store owns the session, folders and the bounded page cache (014,
// plan §2.4). These are direct unit tests: navigation, caching, out-of-order
// responses and the signed-out/503 paths, all without rendering.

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

function newStore(api: FakeApi, nav: FakeNavigation, onSignedOut: () => void = () => undefined) {
  const store = createShellStore({
    api,
    navigation: nav,
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut,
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
    expect(nav.titleText()).toBe("Inbox (2) – Velo");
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
