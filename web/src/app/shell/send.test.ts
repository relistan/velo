import { describe, expect, it } from "vitest";
import type { SessionResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeEventSourceFactory } from "../../testing/FakeEventSource";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { FakeRandom } from "../../testing/FakeRandom";
import { strings } from "../strings";
import { createShellStore, type ShellStore } from "./store";

// The send toasts, Undo Send and failure recovery (027, SPEC §12.3, §18). The
// store drives a successful send through the compose window and the event
// stream, with the injected clock and event source; no real timer or network.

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

function newStore(api: FakeApi, nav: FakeNavigation, events: FakeEventSourceFactory, clock = new FakeClock()) {
  const store = createShellStore({
    api,
    navigation: nav,
    clock,
    eventSource: events.open,
    random: new FakeRandom(),
    locale: "en-US",
    timeZone: "UTC",
    onSignedOut: () => undefined,
  });
  store.setSession(session);

  return store;
}

async function sentStore(api = new FakeApi()): Promise<{ store: ShellStore; api: FakeApi; events: FakeEventSourceFactory }> {
  const events = new FakeEventSourceFactory();
  const store = newStore(api, new FakeNavigation("/inbox"), events);
  await store.start();

  return { store, api, events };
}

function sentToast(store: ShellStore) {
  return store.toasts.value.find((t) => t.message === strings.toast.sent);
}

describe("send toasts and Undo Send (027)", () => {
  it("shows 'Message sent' with Undo and View message after a successful send", async () => {
    const { store } = await sentStore();

    store.openCompose({ mode: "new", subject: "Hi", to: [{ name: "", addr: "bob@example.test" }] });
    const compose = store.compose.value!;
    const res = await compose.send();

    expect(res).not.toBeNull();
    expect(store.compose.value?.open.value).toBe(false);

    const toast = sentToast(store);
    expect(toast).toBeTruthy();
    expect(toast?.undo).toBeDefined();
    expect(toast?.action?.label).toBe(strings.toast.viewMessage);
  });

  it("View message navigates to Sent", async () => {
    const { store } = await sentStore();
    store.openCompose({ mode: "new", subject: "Hi", to: [{ name: "", addr: "bob@example.test" }] });
    await store.compose.value!.send();

    sentToast(store)?.action?.run();
    await Promise.resolve();

    expect(store.route.value.view).toBe("sent");
  });

  it("Undo calls undoSend and reopens the window with its content", async () => {
    const { store, api } = await sentStore();
    store.openCompose({ mode: "new", subject: "Keep me", to: [{ name: "", addr: "bob@example.test" }] });
    const res = await store.compose.value!.send();
    expect(res).not.toBeNull();

    sentToast(store)?.undo?.();
    await Promise.resolve();
    await Promise.resolve();

    expect(api.undoSendCalls()).toEqual([res!.send_id]);
    expect(store.compose.value).not.toBeNull();
    expect(store.compose.value?.open.value).toBe(true);
    expect(store.compose.value?.subject.value).toBe("Keep me");
  });

  it("reports an undo past its deadline as already sent and refreshes", async () => {
    const api = new FakeApi().onUndoSendError({ status: 404, code: "not_found", message: "gone" });
    const { store, events } = await sentStore(api);
    store.openCompose({ mode: "new", subject: "Late", to: [{ name: "", addr: "bob@example.test" }] });
    const before = api.calls.filter((c) => c.kind === "threads").length;
    const res = await store.compose.value!.send();

    sentToast(store)?.undo?.();
    await until(() => store.toasts.value.some((t) => t.message === strings.toast.undoSendFailed));

    expect(store.toasts.value.some((t) => t.message === strings.toast.undoSendFailed)).toBe(true);
    // The visible list refreshed; the window never reopened.
    expect(store.compose.value?.open.value).toBe(false);
    expect(api.calls.filter((c) => c.kind === "threads").length).toBeGreaterThan(before);

    // The retained store was dropped (the message is delivered), so a later
    // send{failed} for the same id cannot reopen a stale window (note 2).
    events.last()?.push("send", { send_id: res!.send_id, state: "failed", message: "The mail server refused." });
    const failedToast = store.toasts.value.find((t) => t.message === "The mail server refused.");
    expect(failedToast).toBeTruthy();
    expect(failedToast?.action).toBeUndefined();
  });

  it("a send{failed} event shows the reason with Open draft that reopens the retained draft", async () => {
    const { store, events } = await sentStore();
    store.openCompose({ mode: "new", subject: "Retry me", to: [{ name: "", addr: "bob@example.test" }] });
    const res = await store.compose.value!.send();

    events.last()?.push("send", { send_id: res!.send_id, state: "failed", message: "The mail server refused." });

    const toast = store.toasts.value.find((t) => t.message === "The mail server refused.");
    expect(toast).toBeTruthy();
    expect(toast?.tone).toBe("error");
    expect(toast?.action?.label).toBe(strings.toast.openDraft);

    toast?.action?.run();
    expect(store.compose.value?.open.value).toBe(true);
    expect(store.compose.value?.subject.value).toBe("Retry me");
  });

  // Every closed failure code has its own short, specific wording (velo-5dw): the
  // user learns whether to check the server, the login, the recipients or the
  // size, and Open draft still reopens the retained draft. The server's text in
  // `message` never wins over a known code, so no raw reply can reach the screen.
  it.each([
    ["too_large", "This message is too large for the mail server. It's still in Drafts."],
    ["smtp_unreachable", "Couldn't reach the sending server. Check your connection and the server settings. It's still in Drafts."],
    ["smtp_tls", "Couldn't make a secure connection to the sending server. Check its port and security settings. It's still in Drafts."],
    ["smtp_timeout", "The sending server took too long to respond. Try again in a moment. It's still in Drafts."],
    ["recipient_rejected", "The mail server rejected a recipient. Check the addresses and try again. It's still in Drafts."],
    ["sender_rejected", "The mail server won't send from this address. It's still in Drafts."],
    ["message_rejected", "The mail server rejected this message. It's still in Drafts."],
    [
      "identity_rejected",
      "Sending is blocked: the mail server refused your sending identity. Check your sending address in Settings. It's still in Drafts.",
    ],
    ["mail_server_error", "The mail server couldn't send this message. It's still in Drafts."],
  ])("a %s failure shows its own wording with Open draft", async (code, text) => {
    const { store, events } = await sentStore();
    store.openCompose({ mode: "new", subject: "Retry me", to: [{ name: "", addr: "bob@example.test" }] });
    const res = await store.compose.value!.send();

    events.last()?.push("send", {
      send_id: res!.send_id,
      state: "failed",
      code,
      message: "550 5.1.1 <bob@example.test> internal-host.corp rejected",
    });

    const toast = store.toasts.value.find((t) => t.message === text);
    expect(toast).toBeTruthy();
    expect(toast?.tone).toBe("error");
    expect(toast?.action?.label).toBe(strings.toast.openDraft);
    expect(store.toasts.value.some((t) => t.message.includes("internal-host"))).toBe(false);

    toast?.action?.run();
    expect(store.compose.value?.open.value).toBe(true);
    expect(store.compose.value?.subject.value).toBe("Retry me");
  });

  it("an unknown failure code falls back to the event's safe message", async () => {
    const { store, events } = await sentStore();
    store.openCompose({ mode: "new", subject: "Hi", to: [{ name: "", addr: "bob@example.test" }] });
    const res = await store.compose.value!.send();

    events.last()?.push("send", { send_id: res!.send_id, state: "failed", code: "from_the_future", message: "Safe text." });

    expect(store.toasts.value.some((t) => t.message === "Safe text.")).toBe(true);
  });

  it("an event with neither a known code nor a message shows the generic failure", async () => {
    const { store, events } = await sentStore();
    store.openCompose({ mode: "new", subject: "Hi", to: [{ name: "", addr: "bob@example.test" }] });
    const res = await store.compose.value!.send();

    events.last()?.push("send", { send_id: res!.send_id, state: "failed" });

    expect(store.toasts.value.some((t) => t.message === strings.actions.failed)).toBe(true);
  });

  it("an auth failure code shows the blocked-sending recovery", async () => {
    const { store, events } = await sentStore();
    store.openCompose({ mode: "new", subject: "Auth", to: [{ name: "", addr: "bob@example.test" }] });
    const res = await store.compose.value!.send();

    events.last()?.push("send", { send_id: res!.send_id, state: "failed", code: "smtp_auth", message: "raw" });

    const toast = store.toasts.value.find((t) => t.message === strings.toast.sendBlocked);
    expect(toast).toBeTruthy();
    // An SMTP-auth refusal has two recovery paths: reopen the retained draft
    // and go straight to the separate sending password (037, SPEC §5.6).
    expect(toast?.action?.label).toBe(strings.toast.updateCredentials);

    toast?.action?.run();
    await Promise.resolve();
    expect(store.route.value.view).toBe("settings");
    expect(store.route.value.tab).toBe("accounts");
  });

  it("a send{sent} event adds no duplicate toast and refreshes Sent/Drafts", async () => {
    const { store, events, api } = await sentStore();
    store.openCompose({ mode: "new", subject: "Delivered", to: [{ name: "", addr: "bob@example.test" }] });
    await store.compose.value!.send();
    const toastCount = store.toasts.value.length;

    const before = api.calls.filter((c) => c.kind === "threads").length;
    events.last()?.push("send", { send_id: "send-1", state: "sent" });

    expect(store.toasts.value).toHaveLength(toastCount);
    // Not on Sent, so no refetch of the visible Inbox is triggered here.
    expect(api.calls.filter((c) => c.kind === "threads").length).toBe(before);
  });
});

describe("reopened draft keeps autosaving after a supersede (027 B1)", () => {
  it("undoes after a newer compose was opened, then autosaves new edits", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    store.openCompose({ mode: "new", subject: "Keep me", to: [{ name: "", addr: "[REDACTED_EMAIL]" }] });
    const sent = store.compose.value!;
    const res = await sent.send();
    expect(res).not.toBeNull();
    const sentKey = sent.draftKey;

    // The ordinary next step: start writing another message, which supersedes
    // the just-sent store. That must not permanently kill its autosave.
    store.openCompose({ mode: "new", subject: "Next" });

    sentToast(store)?.undo?.();
    await until(() => store.compose.value === sent);

    expect(store.compose.value).toBe(sent);
    const before = api.saveDraftCalls().filter((c) => c.key === sentKey).length;

    store.compose.value!.setBody("<p>edited after reopen</p>");
    clock.advance(2_000);
    await until(() => api.saveDraftCalls().filter((c) => c.key === sentKey).length > before);

    const after = api.saveDraftCalls().filter((c) => c.key === sentKey);
    expect(after.length).toBe(before + 1);
    expect(after[after.length - 1]!.request.full).toBe(false);
    expect(after[after.length - 1]!.request.body.html).toBe("<p>edited after reopen</p>");
  });
});

describe("shell teardown cancels a retained draft's timer (027 B1)", () => {
  it("disposes the current and retained stores so no timer outlives the shell", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    store.openCompose({ mode: "new", subject: "A", to: [{ name: "", addr: "[REDACTED_EMAIL]" }] });
    const sent = store.compose.value!;
    await sent.send();
    store.openCompose({ mode: "new", subject: "B" });
    store.compose.value!.setBody("<p>typing</p>");
    expect(clock.pending()).toBeGreaterThan(0);

    store.dispose();
    expect(clock.pending()).toBe(0);

    // A disposed retained store never schedules again (permanent teardown).
    sent.setBody("<p>late</p>");
    expect(clock.pending()).toBe(0);
  });
});

// flush lets pending promise continuations run without any real timer
// (TESTING §3.1, §12.4); mirrors store.test.ts's helpers.
async function flush(): Promise<void> {
  await Promise.resolve();
  await Promise.resolve();
}

// until spins on microtasks until the predicate holds, with no sleeping.
async function until(predicate: () => boolean): Promise<void> {
  for (let i = 0; i < 100; i++) {
    if (predicate()) {
      return;
    }

    await Promise.resolve();
  }

  throw new Error("until: predicate never became true");
}

describe("opening a second compose window (038, SPEC §15.5)", () => {
  it("keeps the first window and its typed text instead of superseding it", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    // Type into A, inside the 2 s quiet window, then press Compose again.
    store.openCompose({ mode: "new", subject: "A", to: [{ name: "", addr: "[REDACTED_EMAIL]" }] });
    const a = store.compose.value!;
    const aKey = a.draftKey;
    a.setBody("<p>typed text</p>");
    expect(clock.pending()).toBeGreaterThan(0);

    store.openCompose({ mode: "new", subject: "B" });

    // Both windows stay open, ordered with the newest last (leftmost on screen).
    expect(store.composeWindows.value).toEqual([a, store.compose.value]);
    expect(a.open.value).toBe(true);

    // A's own autosave still fires, so text typed inside the debounce is filed
    // rather than lost; opening B did not cancel it.
    clock.advance(2_100);
    await flush();

    const aSaves = api.saveDraftCalls().filter((c) => c.key === aKey);
    expect(aSaves.length).toBeGreaterThan(0);
    expect(aSaves[aSaves.length - 1]!.request.body.html).toBe("<p>typed text</p>");
  });

  it("does not re-save an already-sent store when it is superseded", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    store.openCompose({ mode: "new", subject: "Sent", to: [{ name: "", addr: "b@example.test" }] });
    const sent = store.compose.value!;
    const sentKey = sent.draftKey;
    await sent.send();
    const before = api.saveDraftCalls().filter((c) => c.key === sentKey).length;

    // The next Compose must not append a draft copy for a message already gone.
    store.openCompose({ mode: "new", subject: "Next" });
    await flush();

    expect(api.saveDraftCalls().filter((c) => c.key === sentKey)).toHaveLength(before);
  });
});

describe("Undo Send adopts the server's draft identity (027 B3)", () => {
  it("reopened store's next save claims the undo response's UID, not the pre-send one", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    store.openCompose({ mode: "new", subject: "Keep me", to: [{ name: "", addr: "c@example.test" }] });
    const sent = store.compose.value!;
    const sentKey = sent.draftKey;
    const res = await sent.send();
    expect(res).not.toBeNull();

    // The send appended its own copy with a fresh identity: the undo reply.
    const copy = api.sendDraftCopy(res!.send_id)!;
    expect(copy).toBeDefined();

    sentToast(store)?.undo?.();
    await flush();
    await flush();

    expect(store.compose.value).toBe(sent);

    // The reopened store's next save claims the undo copy's identity, so the
    // server supersedes that copy instead of orphaning it and appending a
    // duplicate (duplicate=false, one copy in Drafts).
    sent.setBody("<p>edited after undo</p>");
    clock.advance(2_000);
    await flush();
    await flush();

    const saves = api.saveDraftCalls().filter((c) => c.key === sentKey);
    const last = saves[saves.length - 1]!;
    expect(last.request.messageId).toBe(copy.message_id);
    expect(last.request.replace).toBeDefined();
    expect(last.request.replace!.uid).toBe(copy.uid);
  });

  it("failed-send Open draft adopts the identity carried on the event", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    store.openCompose({ mode: "new", subject: "Retry me", to: [{ name: "", addr: "d@example.test" }] });
    const sent = store.compose.value!;
    const sentKey = sent.draftKey;
    const res = await sent.send();
    const copy = api.sendDraftCopy(res!.send_id)!;

    // The refusal leaves a draft copy behind, whose identity rides the event.
    events.last()?.push("send", {
      send_id: res!.send_id,
      state: "failed",
      message: "The mail server refused.",
      draft: { message_id: copy.message_id, uid: copy.uid, uidValidity: copy.uidValidity },
    });

    const toast = store.toasts.value.find((t) => t.message === "The mail server refused.");
    toast?.action?.run();
    await flush();

    expect(store.compose.value).toBe(sent);

    sent.setBody("<p>retry text</p>");
    clock.advance(2_000);
    await flush();
    await flush();

    const saves = api.saveDraftCalls().filter((c) => c.key === sentKey);
    const last = saves[saves.length - 1]!;
    expect(last.request.messageId).toBe(copy.message_id);
    expect(last.request.replace!.uid).toBe(copy.uid);
  });
});

describe("retained sends are bounded (027 review notes 3–4)", () => {
  it("keeps only the recent five, dropping the oldest first", async () => {
    const clock = new FakeClock();
    const events = new FakeEventSourceFactory();
    const api = new FakeApi();
    const store = newStore(api, new FakeNavigation("/inbox"), events, clock);
    await store.start();

    const sendIDs: string[] = [];
    for (let i = 0; i < 6; i++) {
      store.openCompose({ mode: "new", subject: `S${i}`, to: [{ name: "", addr: "[REDACTED_EMAIL]" }] });
      const res = await store.compose.value!.send();
      sendIDs.push(res!.send_id);
    }

    // The oldest send was evicted: undoing it succeeds at the API but no window
    // reopens, so the store reports why instead of doing nothing (note 3).
    store.undoSend(sendIDs[0]!);
    await until(() => store.toasts.value.some((t) => t.message === strings.toast.openDraftFailed));
    expect(store.compose.value?.open.value ?? false).toBe(false);

    // The newest is still retained: undoing it reopens its window.
    store.undoSend(sendIDs[5]!);
    await until(() => store.compose.value?.subject.value === "S5");
    expect(store.compose.value?.subject.value).toBe("S5");
    expect(store.compose.value?.open.value).toBe(true);
  });
});
