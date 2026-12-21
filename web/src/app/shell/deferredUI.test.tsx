import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { FakeRandom } from "../../testing/FakeRandom";
import { renderApp } from "../../testing/renderApp";
import { strings } from "../strings";
import { createShellStore, type ShellStore } from "./store";

// The deferred-UI compose behaviours (038, SPEC §15.4/§15.5): more than one
// docked window at once, right-to-left docking, per-window save/close, and an
// inline reply that pops out into the collection with its content intact.

function addr(local: string): string {
  return `${local}@example.test`;
}

const session: SessionResponse = {
  user: { id: 42, username: addr("me") },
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

function newStore(api = new FakeApi(), path = "/inbox"): ShellStore {
  const store = createShellStore({
    api,
    navigation: new FakeNavigation(path),
    clock: new FakeClock(),
    eventSource: new FakeEventSourceFactory().open,
    random: new FakeRandom(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
  });
  store.setSession(session);

  return store;
}

const folders = {
  folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 }],
  delim: "/",
};

function threadDetail(key: string): ThreadDetail {
  return {
    key,
    subject: "Hello there",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    messages: [
      {
        id: 1,
        from: { name: "Ann", addr: addr("ann") },
        to: [{ name: "Me", addr: addr("me") }],
        cc: [],
        replyTo: "",
        messageId: "<m1@test>",
        inReplyTo: "",
        references: [],
        subject: "Hello there",
        snippet: "hi",
        date: "2024-03-04T13:00:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
  };
}

function readyApi(): FakeApi {
  return new FakeApi()
    .onSession(session)
    .onFolders(folders)
    .onThreads("inbox", { total: 0, items: [] } as ThreadsResponse)
    .onThreadDetail("keythread", threadDetail("keythread"))
    .onThreadDetail("otherthread", threadDetail("otherthread"))
    .onMessageHTML(1, "<p>Original body</p>");
}

describe("multiple compose windows (038, SPEC §15.5)", () => {
  it("keeps both windows and docks the newest leftmost", async () => {
    const store = newStore();
    await store.start();

    store.openCompose({ mode: "new", subject: "First" });
    const first = store.compose.value!;
    store.openCompose({ mode: "new", subject: "Second" });

    expect(store.composeWindows.value).toHaveLength(2);
    expect(store.composeWindows.value[0]).toBe(first);
    expect(store.composeWindows.value[1]).toBe(store.compose.value);
    expect(store.compose.value?.subject.value).toBe("Second");
  });

  it("remembers a resized window's size as the default for new windows (velo-ql7)", async () => {
    const store = newStore();
    await store.start();

    store.openCompose({ mode: "new", subject: "First" });
    store.compose.value!.setSize({ width: 600, height: 450 });

    store.openCompose({ mode: "new", subject: "Second" });
    expect(store.compose.value?.size.value).toEqual({ width: 600, height: 450 });
  });

  it("closes one window without touching the other, saving each to its own draft", async () => {
    const api = new FakeApi();
    const store = newStore(api);
    await store.start();

    store.openCompose({ mode: "new", subject: "A", to: [{ name: "", addr: addr("ann") }] });
    const a = store.compose.value!;
    store.openCompose({ mode: "new", subject: "B", to: [{ name: "", addr: addr("bob") }] });
    const b = store.compose.value!;

    await b.close();
    store.closeCompose(b.draftKey);

    expect(store.composeWindows.value).toEqual([a]);
    expect(b.open.value).toBe(false);
    expect(api.saveDraftCalls().some((c) => c.key === b.draftKey && c.request.subject === "B")).toBe(true);

    a.setBody("<p>still here</p>");
    await a.save(true);
    expect(api.saveDraftCalls().some((c) => c.key === a.draftKey && c.request.body.html === "<p>still here</p>")).toBe(true);
  });

  it("reopens the right window on Undo Send with several open", async () => {
    const api = new FakeApi();
    const store = newStore(api);
    await store.start();

    store.openCompose({ mode: "new", subject: "Keep", to: [{ name: "", addr: addr("ann") }] });
    const keep = store.compose.value!;
    const res = await keep.send();

    // A second window stays open while the sent one is undone.
    store.openCompose({ mode: "new", subject: "Other" });
    const other = store.compose.value!;

    store.toasts.value.find((t) => t.message === strings.toast.sent)?.undo?.();
    await waitFor(() => expect(store.composeWindows.value).toContain(keep));

    expect(store.compose.value).toBe(keep);
    expect(keep.open.value).toBe(true);
    expect(store.composeWindows.value).toContain(other);
    expect(api.undoSendCalls()).toEqual([res!.send_id]);
  });

  it("reflows the remaining window to the right when the rightmost closes (038 B2)", async () => {
    const api = readyApi();
    renderApp({ api, signedIn: true, path: "/inbox" });
    const user = userEvent.setup({ delay: null });

    const composeButton = await screen.findByRole("button", { name: strings.compose.title });
    await user.click(composeButton);
    await user.click(screen.getByRole("button", { name: strings.compose.title }));

    await waitFor(() => expect(document.querySelectorAll("section.compose")).toHaveLength(2));
    const windows = Array.from(document.querySelectorAll("section.compose")) as HTMLElement[];
    // Index 0 docks rightmost, so it carries the base inset and no slot offset.
    expect(windows[0]?.style.getPropertyValue("--compose-offset")).toBe("0px");
    expect(windows[1]?.style.getPropertyValue("--compose-offset")).toBe("548px");

    // Close the rightmost window; the remaining one must move into its slot
    // instead of keeping a 548 px hole on the right.
    const close = windows[0]!.querySelector<HTMLButtonElement>(`button[aria-label="${strings.compose.close}"]`);
    await user.click(close!);

    await waitFor(() => expect(document.querySelectorAll("section.compose")).toHaveLength(1));
    const remaining = document.querySelector("section.compose") as HTMLElement;
    expect(remaining.style.getPropertyValue("--compose-offset")).toBe("0px");
  });
});

describe("popout replies (038, SPEC §15.4)", () => {
  it("starts a reply inline under the last message", async () => {
    renderApp({ api: readyApi(), signedIn: true, path: "/inbox/keythread" });
    const user = userEvent.setup({ delay: null });

    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));

    expect(document.querySelector(".conversation__inline-compose")).toBeTruthy();
    // The inline editor carries compose--inline; no separate docked window opened.
    const inline = document.querySelector(".conversation__inline-compose section.compose");
    expect(inline?.classList.contains("compose--inline")).toBe(true);
    expect(document.querySelectorAll(".shell > section.compose")).toHaveLength(0);
  });

  it("pops the inline draft out as the same store, key and content", async () => {
    const store = newStore(readyApi(), "/inbox/keythread");
    await store.start();
    await waitFor(() => expect(store.detailState.value.kind).toBe("ready"));

    store.replyTo((store.detailState.value as { detail: ThreadDetail }).detail.messages[0]!, "reply");
    const inline = store.inlineReply.value!;
    const key = inline.draftKey;
    inline.subject.value = "Popped out";

    store.popOutInline();

    expect(store.inlineReply.value).toBeNull();
    expect(store.composeWindows.value).toEqual([inline]);
    expect(store.compose.value).toBe(inline);
    expect(store.compose.value?.draftKey).toBe(key);
    expect(store.compose.value?.subject.value).toBe("Popped out");
  });

  it("sends from the popped-out window under its original draft key", async () => {
    const api = readyApi();
    const store = newStore(api, "/inbox/keythread");
    await store.start();
    await waitFor(() => expect(store.detailState.value.kind).toBe("ready"));

    store.replyTo((store.detailState.value as { detail: ThreadDetail }).detail.messages[0]!, "reply");
    const inline = store.inlineReply.value!;
    const key = inline.draftKey;
    store.popOutInline();

    const res = await store.compose.value!.send();

    expect(res).not.toBeNull();
    // The send went out through the same key the inline editor minted, so the
    // reply is filed once, not under a second draft identity (038 plan §6).
    const sends = api.sendDraftCalls().filter((c) => c.key === key);
    expect(sends).toHaveLength(1);
    expect(store.composeWindows.value.some((w) => w.draftKey === key && w.open.value)).toBe(false);
  });

  it("does not duplicate the draft when the popped-out window saves again", async () => {
    const api = readyApi();
    const store = newStore(api, "/inbox/keythread");
    await store.start();
    await waitFor(() => expect(store.detailState.value.kind).toBe("ready"));

    store.replyTo((store.detailState.value as { detail: ThreadDetail }).detail.messages[0]!, "reply");
    const inline = store.inlineReply.value!;
    const key = inline.draftKey;
    store.popOutInline();

    // A full save after the popout targets the same key; there is no second
    // identity created by the move, so the server supersedes one draft copy.
    await store.compose.value!.save(true);
    const saves = api.saveDraftCalls().filter((c) => c.key === key);
    expect(saves.length).toBeGreaterThan(0);
    const keys = new Set(api.saveDraftCalls().map((c) => c.key));
    expect(keys.has(key)).toBe(true);
    expect(keys.size).toBe(1);
  });

  it("moves the editor from inline to docked on Pop out", async () => {
    const api = readyApi();
    renderApp({ api, signedIn: true, path: "/inbox/keythread" });
    const user = userEvent.setup({ delay: null });

    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));
    await waitFor(() => expect(api.calls.some((c) => c.kind === "messageHTML")).toBe(true));

    const subject = (await screen.findByRole("textbox", { name: strings.compose.subject })) as HTMLInputElement;
    await user.clear(subject);
    await user.type(subject, "Popped out");

    await user.click(screen.getByRole("button", { name: strings.compose.popOut }));

    expect(await screen.findByRole("region", { name: "Popped out" })).toBeTruthy();
    expect(document.querySelector(".conversation__inline-compose")).toBeNull();
  });

  it("does not paint an inline reply under another conversation (038 B3)", async () => {
    const api = readyApi();
    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox/keythread" });
    const user = userEvent.setup({ delay: null });

    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));
    expect(document.querySelector(".conversation__inline-compose")).toBeTruthy();

    navigation.backTo("/inbox/otherthread");
    await waitFor(() => expect(api.threadCalls().some((c) => c.key === "otherthread")).toBe(true));
    expect(document.querySelector(".conversation__inline-compose")).toBeNull();
  });
});
