import { waitFor } from "@testing-library/preact";
import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { FakeRandom } from "../../testing/FakeRandom";
import { createShellStore } from "./store";
import type { MessageSummary, ParsedDraft, SessionResponse, ThreadsResponse } from "../api/types";

// Discarding a draft updates the lists at once (velo-9fc): the window closes,
// the row leaves the Drafts list (visible page, cached pages, folder count)
// before the server answers, and a failed delete puts the row back and says so.

const session: SessionResponse = {
  user: { id: 42, username: "[REDACTED_EMAIL]" },
  settings: {
    signature: "",
    senderName: "",
    senderAddress: "",
    conversationView: false,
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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 },
    { id: 3, name: "Drafts", parentId: null, role: "drafts", total: 3, unread: 0 },
  ],
  delim: "/",
};

// draftMessageID is the Message-ID a draft row carries and parsed(id) returns:
// the one identity a discard names (velo-r6u).
function draftMessageID(id: number): string {
  return `draft-${id}@example.test`;
}

function draftRow(id: number, subject: string, messageId = draftMessageID(id)): MessageSummary {
  return {
    id,
    threadKey: `t-${id}`,
    messageId,
    from: { name: "Me", addr: "[REDACTED_EMAIL]" },
    subject,
    snippet: "s",
    date: "2024-03-04T14:14:00Z",
    folder: { id: 3, name: "Drafts", role: "drafts" },
    unread: false,
    starred: false,
    hasAttachment: false,
  };
}

function draftsPage(): ThreadsResponse {
  return { total: 3, items: [draftRow(10, "first"), draftRow(11, "second"), draftRow(12, "third")] };
}

function inboxPage(): ThreadsResponse {
  return { total: 0, items: [] };
}

function parsed(id: number): ParsedDraft {
  return {
    uid: id,
    uidValidity: 7,
    messageId: draftMessageID(id),
    to: [],
    cc: [],
    bcc: [],
    subject: `draft ${id}`,
    body: { html: "<p>hi</p>" },
    inReplyTo: "",
    references: [],
    forwardedFrom: "",
    attachments: [],
  };
}

function newStore(api: FakeApi, events?: FakeEventSourceFactory, clock = new FakeClock()) {
  const store = createShellStore({
    api,
    navigation: new FakeNavigation("/drafts"),
    clock,
    random: new FakeRandom(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
    eventSource: events?.open,
  });
  store.setSession(session);
  return store;
}

function subjects(store: ReturnType<typeof newStore>): string[] {
  const state = store.listState.value;
  if (state.kind !== "ready") {
    throw new Error("expected ready list");
  }

  return state.response.items.map((item) => item.subject);
}

function draftsTotal(store: ReturnType<typeof newStore>): number | undefined {
  return store.folders.value?.folders.find((f) => f.role === "drafts")?.total;
}

async function openDiscardable(api: FakeApi, rowID: number, events?: FakeEventSourceFactory, clock?: FakeClock) {
  api.onParsedDraft(rowID, parsed(rowID));
  const store = newStore(api, events, clock);
  await store.start();
  await store.openDraft(rowID);
  const win = store.compose.value;
  if (win === null) {
    throw new Error("expected an open compose window");
  }

  return { store, win };
}

describe("discarding a draft opened from the Drafts list", () => {
  it("hides the row and the count before the server answers, and keeps it hidden on success", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).holdDeleteDrafts();
    const { store, win } = await openDiscardable(api, 11);
    expect(subjects(store)).toEqual(["first", "second", "third"]);

    await win.discard();

    // The delete is still held, yet the row, the count and the window are gone.
    expect(api.deleteDraftCalls()).toHaveLength(1);
    expect(win.open.value).toBe(false);
    expect(subjects(store)).toEqual(["first", "third"]);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(2);
    expect(draftsTotal(store)).toBe(2);

    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();

    expect(subjects(store)).toEqual(["first", "third"]);
    expect(draftsTotal(store)).toBe(2);
    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });

  it("does not let a list reload bring the row back while the delete is in flight", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).holdDeleteDrafts();
    const { store, win } = await openDiscardable(api, 11);

    await win.discard();
    // A hint-driven reload: the server still lists the draft until it deletes it.
    await store.refresh();

    expect(subjects(store)).toEqual(["first", "third"]);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(2);

    api.releaseDeleteDrafts();
    store.dispose();
  });

  it("removes the row from cached pages too, so Back does not resurrect it", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).holdDeleteDrafts();
    const { store, win } = await openDiscardable(api, 11);

    await win.discard();
    // Leaving and returning renders the cached Drafts page without a request.
    await store.showRoute({ view: "inbox", page: 1 });
    const loads = api.calls.filter((c) => c.kind === "threads").length;
    await store.showRoute({ view: "drafts", page: 1 });

    expect(api.calls.filter((c) => c.kind === "threads")).toHaveLength(loads);
    expect(subjects(store)).toEqual(["first", "third"]);

    api.releaseDeleteDrafts();
    store.dispose();
  });

  it("restores the row in its position and the count, and toasts, when the delete fails", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("drafts", draftsPage())
      .onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." })
      .holdDeleteDrafts();
    const { store, win } = await openDiscardable(api, 11);

    await win.discard();
    expect(subjects(store)).toEqual(["first", "third"]);
    expect(draftsTotal(store)).toBe(2);

    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();

    expect(subjects(store)).toEqual(["first", "second", "third"]);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(3);
    expect(draftsTotal(store)).toBe(3);
    expect(store.toasts.value[0]).toMatchObject({ tone: "error", message: "Couldn't discard." });
    store.dispose();
  });

  it("restores the row only once if a reload already brought it back", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("drafts", draftsPage())
      .onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." })
      .holdDeleteDrafts();
    const { store, win } = await openDiscardable(api, 11);

    await win.discard();
    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();
    await store.refresh();

    expect(subjects(store)).toEqual(["first", "second", "third"]);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(3);
    store.dispose();
  });
});

describe("a discard the server queued (204) and the worker then failed", () => {
  const failure = { action_id: "", message: "Couldn't discard this draft." };

  it("brings the row, the count and a toast back without a double entry", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const events = new FakeEventSourceFactory();
    const { store, win } = await openDiscardable(api, 11, events);

    await win.discard();
    await Promise.resolve();
    await Promise.resolve();
    // The 204 landed: the row stays hidden, and a hint-driven reload keeps it so.
    expect(subjects(store)).toEqual(["first", "third"]);
    await store.refresh();
    expect(subjects(store)).toEqual(["first", "third"]);
    expect(draftsTotal(store)).toBe(2);

    events.last()?.push("action_failed", failure);

    await waitFor(() => expect(subjects(store)).toEqual(["first", "second", "third"]));
    await waitFor(() => expect(draftsTotal(store)).toBe(3));
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(3);
    expect(store.toasts.value).toHaveLength(1);
    expect(store.toasts.value[0]).toMatchObject({ tone: "error", message: failure.message });
    store.dispose();
  });

  it("is not hidden again by the late 204 when the failure event arrives first", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).holdDeleteDrafts();
    const events = new FakeEventSourceFactory();
    const { store, win } = await openDiscardable(api, 11, events);

    await win.discard();
    events.last()?.push("action_failed", failure);
    await waitFor(() => expect(subjects(store)).toEqual(["first", "second", "third"]));

    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();

    expect(subjects(store)).toEqual(["first", "second", "third"]);
    await waitFor(() => expect(draftsTotal(store)).toBe(3));
    expect(store.toasts.value).toHaveLength(1);
    store.dispose();
  });

  it("does not release a hidden row for a failure that names an action", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const events = new FakeEventSourceFactory();
    const { store, win } = await openDiscardable(api, 11, events);

    await win.discard();
    await Promise.resolve();
    await Promise.resolve();
    events.last()?.push("action_failed", { action_id: "a1", message: "Refused." });
    await store.refresh();

    expect(subjects(store)).toEqual(["first", "third"]);
    store.dispose();
  });
});

describe("a settled discard's grace window", () => {
  const grace = 30_000;

  function threadLoads(api: FakeApi): number {
    return api.calls.filter((c) => c.kind === "threads").length;
  }

  async function settled(api: FakeApi, clock: FakeClock, events?: FakeEventSourceFactory) {
    const opened = await openDiscardable(api, 11, events, clock);
    await opened.win.discard();
    await Promise.resolve();
    await Promise.resolve();
    return opened;
  }

  it("keeps the row hidden until the grace window ends", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const clock = new FakeClock();
    const { store } = await settled(api, clock);
    const loads = threadLoads(api);

    clock.advance(grace - 1);
    await store.refresh();

    expect(subjects(store)).toEqual(["first", "third"]);
    expect(threadLoads(api)).toBe(loads + 1);
    store.dispose();
  });

  it("brings back a row the server kept (a conflicted discard) at the end of the window", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const clock = new FakeClock();
    const { store } = await settled(api, clock);

    clock.advance(grace);
    // The reload is quiet: the list never drops to the loading state.
    expect(store.listState.value.kind).toBe("ready");

    await waitFor(() => expect(subjects(store)).toEqual(["first", "second", "third"]));
    await waitFor(() => expect(draftsTotal(store)).toBe(3));
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(3);
    store.dispose();
  });

  it("drops pages cached under new keys during the window, so Back shows the kept row", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).onThreads("inbox", inboxPage());
    const clock = new FakeClock();
    const { store } = await settled(api, clock);

    // A reload during the window stores a filtered page under a key the discard
    // never touched (page 2 of the same view).
    await store.showRoute({ view: "drafts", page: 2 });
    expect(subjects(store)).toEqual(["first", "third"]);
    await store.showRoute({ view: "inbox", page: 1 });

    clock.advance(grace);
    await Promise.resolve();
    await Promise.resolve();
    // The server kept the row (a conflicted discard): returning must show it,
    // not the page cached while it was hidden.
    await store.showRoute({ view: "drafts", page: 2 });

    expect(subjects(store)).toEqual(["first", "second", "third"]);
    store.dispose();
  });

  it("leaves a row the server really deleted gone, without a flicker", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const clock = new FakeClock();
    const { store } = await settled(api, clock);
    api.onThreads("drafts", { total: 2, items: [draftRow(10, "first"), draftRow(12, "third")] });
    api.onFolders({ ...folders, folders: folders.folders.map((f) => (f.role === "drafts" ? { ...f, total: 2 } : f)) });
    const loads = threadLoads(api);

    clock.advance(grace);
    expect(store.listState.value.kind).toBe("ready");
    await waitFor(() => expect(threadLoads(api)).toBe(loads + 1));
    await Promise.resolve();
    await Promise.resolve();

    expect(store.listState.value.kind).toBe("ready");
    expect(subjects(store)).toEqual(["first", "third"]);
    expect(draftsTotal(store)).toBe(2);
    store.dispose();
  });

  it("never expires an in-flight marker, however long the delete takes", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).holdDeleteDrafts();
    const clock = new FakeClock();
    const { store, win } = await openDiscardable(api, 11, undefined, clock);
    await win.discard();

    clock.advance(10 * 60_000);
    await store.refresh();
    expect(subjects(store)).toEqual(["first", "third"]);

    // Once the delete settles the grace window starts, and only then does it end.
    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();
    expect(subjects(store)).toEqual(["first", "third"]);
    clock.advance(grace);
    await waitFor(() => expect(subjects(store)).toEqual(["first", "second", "third"]));
    store.dispose();
  });

  it("cancels the expiry timer on teardown", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const clock = new FakeClock();
    const { store } = await openDiscardable(api, 11, undefined, clock);
    const baseline = clock.pending();
    await store.compose.value?.discard();
    await Promise.resolve();
    await Promise.resolve();
    expect(clock.pending()).toBe(baseline + 1);

    store.dispose();

    expect(clock.pending()).toBe(baseline);
  });

  it("cancels the expiry timer when a worker failure recovers the discard", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const { store } = await openDiscardable(api, 11, events, clock);
    const baseline = clock.pending();
    await store.compose.value?.discard();
    await Promise.resolve();
    await Promise.resolve();
    expect(clock.pending()).toBe(baseline + 1);

    events.last()?.push("action_failed", { action_id: "", message: "Couldn't discard this draft." });
    await waitFor(() => expect(subjects(store)).toEqual(["first", "second", "third"]));
    await Promise.resolve();
    await Promise.resolve();

    // The failure's own toast has a timer; the expiry timer must be gone, so
    // running out the window triggers no further reload.
    const reloads = api.calls.filter((c) => c.kind === "threads" || c.kind === "folders").length;
    clock.advance(30_000);
    await Promise.resolve();
    await Promise.resolve();

    expect(api.calls.filter((c) => c.kind === "threads" || c.kind === "folders")).toHaveLength(reloads);
    expect(clock.pending()).toBeLessThanOrEqual(baseline);
    store.dispose();
  });
});

describe("discarding a draft with no known list row", () => {
  it("makes no backend call for a never-saved draft and leaves the list alone", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage());
    const store = newStore(api);
    await store.start();
    store.openCompose();
    const win = store.compose.value;
    if (win === null) {
      throw new Error("expected an open compose window");
    }

    await win.discard();

    expect(win.open.value).toBe(false);
    expect(api.deleteDraftCalls()).toHaveLength(0);
    expect(subjects(store)).toEqual(["first", "second", "third"]);
    expect(draftsTotal(store)).toBe(3);
    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });

  it("reloads the Drafts list once the delete of a session-composed draft lands", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", draftsPage()).holdDeleteDrafts();
    const store = newStore(api);
    await store.start();
    store.openCompose();
    const win = store.compose.value;
    if (win === null) {
      throw new Error("expected an open compose window");
    }

    await win.save(true);
    await win.discard();
    const loadsBefore = api.calls.filter((c) => c.kind === "threads").length;
    // No row is known to hide, so nothing changes until the server answers.
    expect(subjects(store)).toEqual(["first", "second", "third"]);

    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();

    expect(api.calls.filter((c) => c.kind === "threads").length).toBeGreaterThan(loadsBefore);
    store.dispose();
  });
});

describe("discarding a draft composed this session (velo-r6u)", () => {
  // The first save of a fresh compose window returns this Message-ID; the Drafts
  // list carries it on the row the save appended, under a row id the client never
  // saw, so the row can only be found by Message-ID.
  const savedID = "draft-1@example.test";

  function sessionPage(): ThreadsResponse {
    return { total: 3, items: [draftRow(10, "first"), draftRow(20, "composed", savedID), draftRow(12, "third")] };
  }

  async function openSessionDraft(api: FakeApi, events?: FakeEventSourceFactory) {
    const store = newStore(api, events);
    await store.start();
    store.openCompose();
    const win = store.compose.value;
    if (win === null) {
      throw new Error("expected an open compose window");
    }

    await win.save(true);
    return { store, win };
  }

  it("hides the row and the count before the server answers, through a reload", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", sessionPage()).holdDeleteDrafts();
    const { store, win } = await openSessionDraft(api);
    expect(subjects(store)).toEqual(["first", "composed", "third"]);

    await win.discard();

    expect(api.deleteDraftCalls()).toHaveLength(1);
    expect(subjects(store)).toEqual(["first", "third"]);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(2);
    expect(draftsTotal(store)).toBe(2);

    // The server still lists the queued delete's draft: a reload must not revive it.
    await store.refresh();
    expect(subjects(store)).toEqual(["first", "third"]);

    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();

    expect(subjects(store)).toEqual(["first", "third"]);
    expect(draftsTotal(store)).toBe(2);
    expect(store.toasts.value).toHaveLength(0);
    store.dispose();
  });

  it("restores the row in its position and the count, and toasts, when the delete fails", async () => {
    const api = new FakeApi()
      .onFolders(folders)
      .onThreads("drafts", sessionPage())
      .onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." })
      .holdDeleteDrafts();
    const { store, win } = await openSessionDraft(api);

    await win.discard();
    expect(subjects(store)).toEqual(["first", "third"]);

    api.releaseDeleteDrafts();
    await Promise.resolve();
    await Promise.resolve();

    expect(subjects(store)).toEqual(["first", "composed", "third"]);
    const state = store.listState.value;
    expect(state.kind === "ready" && state.response.total).toBe(3);
    expect(draftsTotal(store)).toBe(3);
    expect(store.toasts.value[0]).toMatchObject({ tone: "error", message: "Couldn't discard." });
    store.dispose();
  });

  it("brings the row back when the worker fails a delete the server had queued", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", sessionPage());
    const events = new FakeEventSourceFactory();
    const { store, win } = await openSessionDraft(api, events);

    await win.discard();
    await Promise.resolve();
    await Promise.resolve();
    expect(subjects(store)).toEqual(["first", "third"]);

    events.last()?.push("action_failed", { action_id: "", message: "Couldn't discard this draft." });

    await waitFor(() => expect(subjects(store)).toEqual(["first", "composed", "third"]));
    await waitFor(() => expect(draftsTotal(store)).toBe(3));
    expect(store.toasts.value).toHaveLength(1);
    store.dispose();
  });

  it("still finds the row after a re-save gave it a new row id", async () => {
    const api = new FakeApi().onFolders(folders).onThreads("drafts", sessionPage()).holdDeleteDrafts();
    const { store, win } = await openSessionDraft(api);
    await win.save(true);
    // The second save appended a new copy: same Message-ID, a new row id.
    api.onThreads("drafts", {
      total: 3,
      items: [draftRow(10, "first"), draftRow(21, "composed", savedID), draftRow(12, "third")],
    });
    await store.refresh();
    expect(subjects(store)).toEqual(["first", "composed", "third"]);

    await win.discard();

    expect(subjects(store)).toEqual(["first", "third"]);
    api.releaseDeleteDrafts();
    store.dispose();
  });
});
