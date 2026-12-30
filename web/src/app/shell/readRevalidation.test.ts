import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { createShellStore, type ShellStore } from "./store";
import type { DetailMessage, ThreadDetail } from "../api/types";

// Re-reading the open conversation (a `changed` hint, an Undo) must not mark it
// read, or a Mark unread made here or in another tab would not survive it.

const folders = {
  folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 0 }],
  delim: "/",
};

function detail(unread: readonly boolean[]): ThreadDetail {
  return {
    key: "a",
    subject: "a",
    folders: [],
    unread: unread.some(Boolean),
    starred: false,
    hasAttachment: false,
    messages: unread.map((u, i) => ({ id: i + 1, messageId: `m${i + 1}@test`, unread: u, starred: false, folders: [] }) as unknown as DetailMessage),
  };
}

async function openConversation(): Promise<{ api: FakeApi; store: ShellStore; events: FakeEventSourceFactory }> {
  const api = new FakeApi()
    .onFolders(folders)
    .onThreads("inbox", { total: 0, items: [] })
    .onThreadDetail("a", detail([false]));
  const events = new FakeEventSourceFactory();
  const store = createShellStore({
    api,
    navigation: new FakeNavigation("/inbox"),
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
    eventSource: events.open,
  });
  await store.start();
  await store.showRoute({ view: "inbox", threadKey: "a", page: 1 });
  return { api, store, events };
}

const marking = (api: FakeApi) => api.threadCalls().filter((c) => c.query.prefetch !== true).length;

function openUnread(store: ShellStore): boolean[] {
  const state = store.detailState.value;
  if (state.kind !== "ready") {
    throw new Error("expected ready detail");
  }

  return state.detail.messages.map((m) => m.unread);
}

/** flush drains the resolved-promise chain an event handler starts. */
async function flush(): Promise<void> {
  for (let i = 0; i < 8; i++) {
    await Promise.resolve();
  }
}

describe("revalidating the open conversation", () => {
  it("shows another tab's Mark unread without marking it read again", async () => {
    const { api, store, events } = await openConversation();
    const before = marking(api);

    api.onThreadDetail("a", detail([true]));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await flush();

    expect(openUnread(store)).toEqual([true]);
    expect(marking(api)).toBe(before);
    expect(api.actionCalls()).toHaveLength(0);
    store.dispose();
  });

  it("does not take a moved message's new row id for new mail", async () => {
    const { api, store, events } = await openConversation();
    const before = marking(api);
    const moved = detail([true]);

    api.onThreadDetail("a", { ...moved, messages: moved.messages.map((m) => ({ ...m, id: 9 })) });
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await flush();

    expect(openUnread(store)).toEqual([true]);
    expect(marking(api)).toBe(before);
    store.dispose();
  });

  it("keeps an undone mark-read unread", async () => {
    const { api, store } = await openConversation();
    const before = marking(api);

    api.onActionReply({ action_id: "action-1", undoable: true });
    await store.performAction({ op: "mark_read", threads: ["a"], view: "inbox" });
    api.onThreadDetail("a", detail([true]));
    store.toasts.value.at(-1)?.undo?.();
    await flush();

    expect(api.undoCalls()).toEqual(["action-1"]);
    expect(openUnread(store)).toEqual([true]);
    expect(marking(api)).toBe(before);
    store.dispose();
  });

  it("marks mail that arrives while the conversation is open", async () => {
    const { api, store, events } = await openConversation();
    const before = marking(api);

    api.onThreadDetail("a", detail([false, true]));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await flush();

    expect(openUnread(store)).toEqual([false, true]);
    expect(marking(api)).toBe(before + 1);
    store.dispose();
  });

  it("leaves a Mark unread in place when new mail then arrives", async () => {
    const { api, store, events } = await openConversation();
    api.onThreadDetail("a", detail([true]));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await flush();
    const before = marking(api);

    api.onThreadDetail("a", detail([true, true]));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await flush();

    expect(openUnread(store)).toEqual([true, true]);
    expect(marking(api)).toBe(before);
    store.dispose();
  });

  it("marks it read when reopened after being left unread", async () => {
    const { api, store, events } = await openConversation();

    api.onThreadDetail("a", detail([true]));
    events.last()?.push("changed", { threads: ["a"], folders: [1] });
    await flush();
    await store.showRoute({ view: "inbox", page: 1 });
    const before = marking(api);
    await store.showRoute({ view: "inbox", threadKey: "a", page: 1 });

    expect(marking(api)).toBe(before + 1);
    store.dispose();
  });
});
