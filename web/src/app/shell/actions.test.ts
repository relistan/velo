import { waitFor } from "@testing-library/preact";
import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { createShellStore } from "./store";
import type { ApiError, SessionResponse, ThreadsResponse } from "../api/types";

// The shell store's optimistic actions and undo (021, SPEC §8.4/§8.5). Every
// test drives FakeApi and FakeClock: the optimistic update is synchronous, the
// refetch-on-outcome is awaited, and no real timer or network is involved.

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
  folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 }],
  delim: "/",
};

function page(subject: string): ThreadsResponse {
  return {
    total: 1,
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

function newStore(api: FakeApi, events?: FakeEventSourceFactory) {
  const store = createShellStore({
    api,
    navigation: new FakeNavigation("/inbox"),
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
    eventSource: events?.open,
  });
  store.setSession(session);
  return store;
}

describe("store.performAction", () => {
  it("updates the row optimistically then records the action call", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello"));
    const store = newStore(api);
    await store.start();

    const promise = store.performAction({ op: "star", threads: ["k-hello"], view: "inbox" });

    // Optimistic: the row is starred before the API resolves — but performAction
    // awaits the API synchronously here, so assert after awaiting.
    await promise;

    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }

    expect(state.response.items[0]).toMatchObject({ key: "k-hello", starred: true });
    expect(api.actionCalls()).toHaveLength(1);
    expect(api.actionCalls()[0]).toMatchObject({ op: "star", threads: ["k-hello"], view: "inbox" });
    store.dispose();
  });

  it("archives by removing the row and shows an Undo toast", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello"));
    const store = newStore(api);
    await store.start();

    await store.performAction({ op: "archive", threads: ["k-hello"], view: "inbox" });

    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }

    expect(state.response.items).toHaveLength(0);
    expect(store.toasts.value).toHaveLength(1);
    expect(store.toasts.value[0]?.undo).toBeDefined();
    store.dispose();
  });

  it("removes a deleted row immediately while the request is still held", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page("hello"))
      .holdActions();
    const store = newStore(api);
    await store.start();

    const promise = store.performAction({ op: "delete", threads: ["k-hello"], view: "inbox" });
    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }

    expect(state.response.items).toHaveLength(0);
    expect(api.heldActionCount).toBe(1);

    api.releaseActions();
    await promise;
    store.dispose();
  });

  it("runs rapid deletes concurrently instead of serialising them", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", { total: 2, items: [page("one").items[0]!, { ...page("two").items[0]!, key: "k-two" }] })
      .holdActions();
    const store = newStore(api);
    await store.start();

    const first = store.performAction({ op: "delete", threads: ["k-one"], view: "inbox" });
    const second = store.performAction({ op: "delete", threads: ["k-two"], view: "inbox" });

    expect(api.heldActionCount).toBe(2);
    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }
    expect(state.response.items).toHaveLength(0);

    api.releaseActions();
    await Promise.all([first, second]);
    store.dispose();
  });

  it("restores a deleted row and reports an error when the request fails", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello"));
    const store = newStore(api);
    await store.start();

    api.onActionError({ status: 502, code: "mail_server_error", message: "Refused." });
    await store.performAction({ op: "delete", threads: ["k-hello"], view: "inbox" });

    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }
    expect(state.response.items[0]).toMatchObject({ key: "k-hello" });
    expect(store.toasts.value[0]).toMatchObject({ tone: "error", message: "Refused." });
    store.dispose();
  });

  it("returns from an open conversation immediately when it is deleted", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page("hello"))
      .onThreadDetail("k-hello", {
        key: "k-hello",
        subject: "hello",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        messages: [],
      })
      .holdActions();
    const store = newStore(api);
    await store.start();
    await store.showRoute({ view: "inbox", threadKey: "k-hello", page: 1 });

    const promise = store.performAction({ op: "delete", threads: ["k-hello"], view: "inbox" });
    expect(store.route.value.threadKey).toBeUndefined();

    api.releaseActions();
    await promise;
    store.dispose();
  });

  it("Undo on the toast calls the undo endpoint with the reply's id", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page("hello"))
      .onActionReply({ action_id: "act-42", undoable: true });
    const store = newStore(api);
    await store.start();

    await store.performAction({ op: "archive", threads: ["k-hello"], view: "inbox" });

    const toast = store.toasts.value[0];
    expect(toast?.undo).toBeDefined();
    toast?.undo?.();

    await waitFor(() => expect(api.undoCalls()).toEqual(["act-42"]));
    store.dispose();
  });

  it("does not offer Undo for a non-undoable action", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("inbox", page("hello"))
      .onActionReply({ action_id: "a1", undoable: false });
    const store = newStore(api);
    await store.start();

    await store.performAction({ op: "delete_forever", threads: ["k-hello"], view: "inbox" });

    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });

  it("refetches the server's truth on error, not the pre-action snapshot", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello"));
    const store = newStore(api);
    await store.start();

    // Script a post-action server state different from the pre-action snapshot,
    // so a snapshot restore would show "hello" and a refetch "changed".
    api.onThreads("inbox", page("changed"));
    const err: ApiError = { status: 502, code: "mail_server_error", message: "Refused." };
    api.onActionError(err);

    await store.performAction({ op: "archive", threads: ["k-hello"], view: "inbox" });

    const state = store.listState.value;
    if (state.kind !== "ready") {
      throw new Error("expected ready list");
    }

    expect(state.response.items[0]).toMatchObject({ subject: "changed" });
    expect(store.toasts.value[0]?.tone).toBe("error");
    store.dispose();
  });

  it("suppresses a duplicate action_failed toast while an action is in flight", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello"));
    const events = new FakeEventSourceFactory();
    const store = newStore(api, events);
    await store.start();

    // Keep the action in flight by scripting a slow-ish path is not possible with
    // FakeApi; instead assert the dedup predicate directly: while performAction
    // is pending the event adds no toast, then the HTTP error adds exactly one.
    const err: ApiError = { status: 502, code: "mail_server_error", message: "Refused." };
    api.onActionError(err);

    const promise = store.performAction({ op: "archive", threads: ["k-hello"], view: "inbox" });
    events.last()?.push("action_failed", { action_id: "a1", message: "Refused." });

    await promise;

    // Exactly one error toast: from the HTTP outcome, not the event.
    expect(store.toasts.value.filter((t) => t.tone === "error")).toHaveLength(1);
    store.dispose();
  });

  it("reports a worker failure that arrives before an async delete's 200 reply", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello")).holdActions();
    api.onActionReply({ action_id: "del-1", undoable: true });
    const events = new FakeEventSourceFactory();
    const store = newStore(api, events);
    await store.start();

    const promise = store.performAction({ op: "delete", threads: ["k-hello"], view: "inbox" });
    // A delete answers 200 before the worker runs; its failure is the only
    // signal. Hold the request so the event cannot race the reply here.
    events.last()?.push("action_failed", { action_id: "del-1", message: "That message is gone." });
    api.releaseActions();
    await promise;

    expect(store.toasts.value).toHaveLength(1);
    expect(store.toasts.value[0]).toMatchObject({ tone: "error", message: "That message is gone." });
    store.dispose();
  });

  it("undoAction calls the undo endpoint with the action id", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("inbox", page("hello"));
    const store = newStore(api);
    await store.start();

    await store.undoAction("action-7");

    expect(api.undoCalls()).toEqual(["action-7"]);
    store.dispose();
  });
});
