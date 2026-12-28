import type { ComposeStore } from "./state";
import { describe, expect, it } from "vitest";
import type { ApiClient, DraftSaveRequest } from "../app/api/types";
import { FakeApi } from "../testing/FakeApi";
import { FakeClock } from "../testing/FakeClock";
import { FakeRandom } from "../testing/FakeRandom";
import { autosaveDelay, createComposeStore, isEmail, parseAddress } from "./state";

// The compose state (026, plan §4): chips parse/validate, the plain toggle, the
// send body, a failure keeping the window, the close full-save, discard, and
// reply seeding. A FakeApi records the wire requests so the test asserts the
// exact body, and a FakeRandom makes the draft key deterministic.

function addr(local: string): string {
  return `${local}@${"example.test"}`;
}

function newStore(api: ApiClient = new FakeApi()) {
  return createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom(), signature: "-- \nAnn" });
}

describe("parseAddress", () => {
  it("parses bare and named forms", () => {
    expect(parseAddress(addr("bob"))).toEqual({ name: "", addr: addr("bob") });
    expect(parseAddress(`Bob <${addr("bob")}>`)).toEqual({ name: "Bob", addr: addr("bob") });
  });

  it("rejects malformed addresses", () => {
    for (const bad of ["", "bob", "bob@", "@example.test", "a b@example.test", "bob@nodot"]) {
      expect(parseAddress(bad)).toBeNull();
      expect(isEmail(bad)).toBe(false);
    }
  });
});

describe("createComposeStore", () => {
  it("mints a draft key from the injected random source", () => {
    const a = newStore().draftKey;
    const b = newStore().draftKey;

    expect(a).toMatch(/^[0-9a-f]{32}$/);
    expect(a).toBe(b); // same seeded source → same key
  });

  it("adds chips and refuses a duplicate/blank recipient", () => {
    const store = newStore();

    expect(store.addRecipient("cc", addr("cy"))).toBe(true);
    expect(store.addRecipient("cc", `Cy <${addr("cy")}>`)).toBe(true); // dup is a no-op success
    expect(store.addRecipient("cc", "")).toBe(false);

    expect(store.cc.value).toEqual([{ name: "", addr: addr("cy") }]);
  });

  it("keeps the title the subject or 'New Message'", () => {
    const store = newStore();

    expect(store.title.value).toBe("New Message");
    store.subject.value = "Hello";
    expect(store.title.value).toBe("Hello");
  });

  it("toggles plain-text mode", () => {
    const store = newStore();
    expect(store.plain.value).toBe(false);
    store.togglePlain();
    expect(store.plain.value).toBe(true);
  });

  it("sends the full compose body to the server", async () => {
    const api = new FakeApi();
    const store = createComposeStore(
      { mode: "new", to: [{ name: "Bob", addr: addr("bob") }], subject: "Hi", body: "<p>Hey</p>" },
      { api, clock: new FakeClock(), random: new FakeRandom() },
    );

    expect(await store.send()).not.toBeNull();

    const calls = api.sendDraftCalls();
    expect(calls).toHaveLength(1);

    const req: DraftSaveRequest = calls[0]!.request;
    expect(req.to).toEqual([{ name: "Bob", addr: addr("bob") }]);
    expect(req.subject).toBe("Hi");
    expect(req.body.html).toBe("<p>Hey</p>");
    expect(req.full).toBe(true);

    // A successful send closes the window.
    expect(store.open.value).toBe(false);
  });

  it("keeps the window and content when a send fails", async () => {
    const api = new FakeApi().onSendError({ status: 502, code: "smtp_refused", message: "The mail server refused." });
    const store = createComposeStore(
      { mode: "new", to: [{ name: "", addr: addr("bob") }], subject: "Hi", body: "<p>Hey</p>" },
      { api, clock: new FakeClock(), random: new FakeRandom() },
    );

    expect(await store.send()).toBeNull();
    expect(store.open.value).toBe(true);
    expect(store.error.value).toBe("The mail server refused.");
    expect(store.subject.value).toBe("Hi");
    expect(store.html.value).toBe("<p>Hey</p>");
  });

  it("full-saves on close and closes", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new", subject: "Hi" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    await store.close();

    expect(store.open.value).toBe(false);
    const calls = api.saveDraftCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0]!.request.full).toBe(true);
    expect(calls[0]!.key).toBe(store.draftKey);
  });

  it("full-saves on minimize and keeps the window open, minimized", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    await store.minimize();

    expect(store.open.value).toBe(true);
    expect(store.minimized.value).toBe(true);
    expect(api.saveDraftCalls()[0]!.request.full).toBe(true);
  });

  it("uploads an attachment and references it by upload id", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    const file = new File(["hello"], "notes.txt", { type: "text/plain" });
    await store.addAttachment(file);

    expect(api.uploadCalls()).toEqual(["notes.txt"]);
    expect(store.attachments.value).toHaveLength(1);
    expect(store.attachments.value[0]!.name).toBe("notes.txt");

    // An attachment change is a full save.
    const save = api.saveDraftCalls().at(-1)!;
    expect(save.request.attachments[0]!.name).toBe("notes.txt");
    expect(save.request.full).toBe(true);

    store.removeAttachment(store.attachments.value[0]!.uploadId);
    expect(store.attachments.value).toHaveLength(0);
  });

  it("seeds a reply with recipients, subject and threading headers", () => {
    const store = createComposeStore(
      {
        mode: "reply_all",
        to: [{ name: "Ann", addr: addr("ann") }],
        cc: [{ name: "Cy", addr: addr("cy") }],
        subject: "Re: Hello",
        body: '<div class="gmail_quote">…</div>',
        inReplyTo: "<m1@test>",
        references: ["<m0@test>"],
      },
      { api: new FakeApi(), clock: new FakeClock(), random: new FakeRandom() },
    );

    expect(store.mode).toBe("reply_all");
    expect(store.to.value).toEqual([{ name: "Ann", addr: addr("ann") }]);
    expect(store.cc.value).toEqual([{ name: "Cy", addr: addr("cy") }]);
    expect(store.showCc.value).toBe(true);
    expect(store.subject.value).toBe("Re: Hello");
  });

  it("seeds a new message with the signature below the typed line", () => {
    const store = createComposeStore({ mode: "new" }, { api: new FakeApi(), clock: new FakeClock(), random: new FakeRandom(), signature: "Ann\nEngineer" });

    expect(store.html.value).toContain("-- ");
    expect(store.html.value).toContain("Ann<br>Engineer");
  });

  it("places the signature above the reply quote", () => {
    const store = createComposeStore({ mode: "reply" }, { api: new FakeApi(), clock: new FakeClock(), random: new FakeRandom(), signature: "Ann" });

    store.seedQuote('<div class="gmail_quote">quoted</div>');

    const html = store.html.value;
    expect(html.indexOf("-- ")).toBeLessThan(html.indexOf("gmail_quote"));
    expect(html).toContain("Ann");
  });

  it("deletes the server draft on discard after a save", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new", subject: "Hi" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    await store.save(true);
    expect(await store.discard()).toBe(true);

    const deletes = api.deleteDraftCalls();
    expect(deletes).toHaveLength(1);
    expect(deletes[0]!.key).toBe(store.draftKey);
    expect(deletes[0]!.identity.messageId).toBeTruthy();
    expect(store.open.value).toBe(false);
  });

  it("does not call the server when discarding a never-saved draft", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    expect(await store.discard()).toBe(true);
    expect(api.deleteDraftCalls()).toHaveLength(0);
    expect(store.open.value).toBe(false);
  });

  it("closes immediately and reports a failed background discard", async () => {
    const api = new FakeApi().onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." });
    const failures: string[] = [];
    const store = createComposeStore(
      { mode: "new" },
      { api, clock: new FakeClock(), random: new FakeRandom(), onDiscardFailed: (message) => failures.push(message) },
    );

    await store.save(true);
    expect(await store.discard()).toBe(true);
    expect(store.open.value).toBe(false);

    await Promise.resolve();
    expect(failures).toEqual(["Couldn't discard."]);
  });

  it("reports the delete outcome to onDiscardStart only for a saved draft", async () => {
    const api = new FakeApi();
    const outcomes: boolean[] = [];
    const started: string[] = [];
    const deps = {
      api,
      clock: new FakeClock(),
      random: new FakeRandom(),
      onDiscardStart: (messageId: string) => {
        started.push(messageId);
        return (ok: boolean) => outcomes.push(ok);
      },
    };

    const unsaved = createComposeStore({ mode: "new" }, deps);
    await unsaved.discard();
    expect(started).toEqual([]);

    const saved = createComposeStore({ mode: "new" }, deps);
    await saved.save(true);
    await saved.discard();
    // The draft's Message-ID, as the save returned it, names the list row.
    expect(started).toEqual(["draft-1@example.test"]);
    await Promise.resolve();
    expect(outcomes).toEqual([true]);
  });

  it("settles onDiscardStart with false before reporting a failed discard", async () => {
    const api = new FakeApi().onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." });
    const order: string[] = [];
    const store = createComposeStore(
      { mode: "new" },
      {
        api,
        clock: new FakeClock(),
        random: new FakeRandom(),
        onDiscardStart: () => (ok) => order.push(`settle:${ok}`),
        onDiscardFailed: () => order.push("failed"),
      },
    );

    await store.save(true);
    await store.discard();
    await Promise.resolve();
    expect(order).toEqual(["settle:false", "failed"]);
  });

  it("reuses the server Message-ID across saves", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    await store.save(true);
    await store.save(true);

    const calls = api.saveDraftCalls();
    expect(calls).toHaveLength(2);
    // First save carries no messageId; the second reuses the first's identity.
    expect(calls[0]!.request.messageId).toBeUndefined();
    expect(calls[1]!.request.messageId).toBeTruthy();
    expect(calls[1]!.request.replace).toBeDefined();
  });
});

describe("discard with a save in flight (velo-zo7)", () => {
  /** settled drains the microtask queue, so every pending continuation has run. */
  const settled = async (): Promise<void> => {
    for (let i = 0; i < 20; i++) {
      await Promise.resolve();
    }
  };

  function held() {
    const api = new FakeApi();
    const clock = new FakeClock();
    const started: string[] = [];
    const outcomes: boolean[] = [];
    const failures: string[] = [];
    const store = createComposeStore(
      { mode: "new", subject: "Hi" },
      {
        api,
        clock,
        random: new FakeRandom(),
        onDiscardStart: (messageId: string) => {
          started.push(messageId);
          return (ok: boolean) => outcomes.push(ok);
        },
        onDiscardFailed: (message) => failures.push(message),
      },
    );

    return { api, clock, store, started, outcomes, failures };
  }

  it("deletes the draft a first in-flight save then creates, without blocking the close", async () => {
    const { api, store, started, outcomes } = held();

    api.holdSaveDrafts();
    const saving = store.save(true);
    expect(await store.discard()).toBe(true);

    // The window closes at once; nothing is deleted or hidden before an identity exists.
    expect(store.open.value).toBe(false);
    expect(api.deleteDraftCalls()).toHaveLength(0);
    expect(started).toEqual([]);

    api.releaseSaveDrafts();
    await saving;
    await settled();

    const deletes = api.deleteDraftCalls();
    expect(deletes).toHaveLength(1);
    expect(deletes[0]!.key).toBe(store.draftKey);
    expect(deletes[0]!.identity.messageId).toBe("draft-1@example.test");
    // The optimistic hide starts once the Message-ID is known and settles on the delete.
    expect(started).toEqual(["draft-1@example.test"]);
    expect(outcomes).toEqual([true]);
  });

  it("deletes the newest identity when a second save is in flight after a first landed", async () => {
    const { api, store, started } = held();

    await store.save(true);
    api.holdSaveDrafts();
    const second = store.save(true);
    await store.discard();
    expect(api.deleteDraftCalls()).toHaveLength(0);

    api.releaseSaveDrafts();
    await second;
    await settled();

    expect(api.saveDraftCalls()).toHaveLength(2);

    // The first save's identity (uid 1) was superseded by the second (uid 2).
    const deletes = api.deleteDraftCalls();
    expect(deletes).toHaveLength(1);
    expect(deletes[0]!.identity.uid).toBe(2);
    expect(started).toEqual(["draft-1@example.test"]);
  });

  it("deletes the older identity when the in-flight save fails", async () => {
    const { api, store, started } = held();

    await store.save(true);
    api.holdSaveDrafts();
    const second = store.save(true);
    await store.discard();

    api.onDraftSaveError({ status: 502, code: "mail_server_error", message: "Mail server said no." });
    api.releaseSaveDrafts();
    await second;
    await settled();

    const deletes = api.deleteDraftCalls();
    expect(deletes).toHaveLength(1);
    expect(deletes[0]!.identity.uid).toBe(1);
    expect(started).toEqual(["draft-1@example.test"]);
  });

  it("needs no delete when the first save fails with no identity", async () => {
    const { api, store, started, failures } = held();

    api.holdSaveDrafts();
    const saving = store.save(true);
    await store.discard();

    api.onDraftSaveError({ status: 502, code: "mail_server_error", message: "Mail server said no." });
    api.releaseSaveDrafts();
    await saving;
    await settled();

    expect(api.deleteDraftCalls()).toHaveLength(0);
    expect(started).toEqual([]);
    expect(failures).toEqual([]);
    // A save that lost to the discard raises no inline error and clears "Saving…".
    expect(store.error.value).toBeNull();
    expect(store.saving.value).toBe(false);
  });

  it("restores the row and reports the failure when the deferred delete fails", async () => {
    const { api, store, started, outcomes, failures } = held();
    api.onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." });

    api.holdSaveDrafts();
    const saving = store.save(true);
    await store.discard();
    api.releaseSaveDrafts();
    await saving;
    await settled();

    expect(started).toEqual(["draft-1@example.test"]);
    expect(outcomes).toEqual([false]);
    expect(failures).toEqual(["Couldn't discard."]);
  });

  it("does not let a landing save touch the discarded window's state", async () => {
    const { api, store } = held();
    api.onDraftSaveReply({ omittedAttachments: true, duplicate: true });

    api.holdSaveDrafts();
    const saving = store.save(false);
    await store.discard();
    api.releaseSaveDrafts();
    await saving;
    await settled();

    expect(store.omittedAttachments.value).toBe(false);
    expect(store.attachmentNotice.value).toBe(false);
    expect(store.conflictNotice.value).toBe(false);
    expect(store.saving.value).toBe(false);
  });

  it("issues exactly one delete when discard is called twice", async () => {
    const { api, store } = held();

    await store.save(true);
    await store.discard();
    await store.discard();
    await settled();

    expect(api.deleteDraftCalls()).toHaveLength(1);
  });

  it("starts no save after discard: autosave, save, minimize, close, attachment and send", async () => {
    const { api, clock, store } = held();

    await store.save(true);
    store.setBody("<p>pending autosave</p>");
    await store.discard();
    await settled();
    const saves = api.saveDraftCalls().length;

    store.setBody("<p>typed after</p>");
    store.subject.value = "Changed";
    clock.advance(10_000);
    expect(await store.save(false)).toBe(false);
    expect(await store.save(true)).toBe(false);
    await store.minimize();
    await store.close();
    await store.addAttachment(new File(["x"], "x.txt"));
    store.removeAttachment("none");
    expect(await store.send()).toBeNull();

    expect(api.saveDraftCalls()).toHaveLength(saves);
    expect(api.calls.filter((c) => c.kind === "sendDraft" || c.kind === "upload")).toHaveLength(0);
    expect(store.minimized.value).toBe(false);
    expect(api.deleteDraftCalls()).toHaveLength(1);
  });
});

describe("autosave debounce and server flags (027)", () => {
  function timed(api: FakeApi = new FakeApi()) {
    const clock = new FakeClock();
    const store = createComposeStore({ mode: "new" }, { api, clock, random: new FakeRandom() });
    return { api, clock, store };
  }

  it("autosaves 2 s after the last edit, not before", () => {
    const { api, clock, store } = timed();

    store.setBody("<p>hello</p>");
    clock.advance(1_999);
    expect(api.saveDraftCalls()).toHaveLength(0);

    clock.advance(1);
    expect(api.saveDraftCalls()).toHaveLength(1);
    expect(api.saveDraftCalls()[0]!.request.full).toBe(false);
  });

  it("reschedules on a further edit so only the last one autosaves", () => {
    const { api, clock, store } = timed();

    store.setBody("<p>a</p>");
    clock.advance(1_000);
    store.setBody("<p>ab</p>");
    clock.advance(1_999);
    expect(api.saveDraftCalls()).toHaveLength(0);

    clock.advance(1);
    const calls = api.saveDraftCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0]!.request.body.html).toBe("<p>ab</p>");
  });

  it("schedules an autosave on a subject edit", () => {
    const { api, clock, store } = timed();

    store.subject.value = "Hello";
    clock.advance(2_000);
    expect(api.saveDraftCalls()).toHaveLength(1);
  });

  it("cancels the pending autosave when a full save runs (close)", async () => {
    const { api, clock, store } = timed();

    store.setBody("<p>a</p>");
    await store.close();

    // The close's full save happened; the pending autosave must not fire later.
    clock.advance(5_000);
    const calls = api.saveDraftCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0]!.request.full).toBe(true);
    expect(clock.pending()).toBe(0);
  });

  it("cancels the pending autosave when tearing the window down", () => {
    const { clock, store } = timed();

    store.setBody("<p>a</p>");
    store.dispose();
    expect(clock.pending()).toBe(0);
  });

  it("sets the badge and warns once, then a full save clears it", async () => {
    const api = new FakeApi().onDraftSaveReply({ omittedAttachments: true }).onDraftSaveReply({ omittedAttachments: false });
    const clock = new FakeClock();
    const store = createComposeStore({ mode: "new" }, { api, clock, random: new FakeRandom() });

    await store.save(false);
    expect(store.omittedAttachments.value).toBe(true);
    expect(store.attachmentNotice.value).toBe(true);

    // A second autosave warns only once; a full save clears the badge.
    await store.save(true);
    expect(store.omittedAttachments.value).toBe(false);
    expect(store.attachmentNotice.value).toBe(true);
  });

  it("shows the two-clients conflict notice on a duplicate", async () => {
    const api = new FakeApi().onDraftSaveReply({ duplicate: true });
    const clock = new FakeClock();
    const store = createComposeStore({ mode: "new" }, { api, clock, random: new FakeRandom() });

    await store.save(true);
    expect(store.conflictNotice.value).toBe(true);
  });

  it("returns the send response on success and keeps the window on a synchronous refusal", async () => {
    const api = new FakeApi();
    const clock = new FakeClock();
    const store = createComposeStore({ mode: "new", subject: "Hi" }, { api, clock, random: new FakeRandom() });

    const res = await store.send();
    expect(res).not.toBeNull();
    expect(res?.send_id).toBe("send-1");

    const failing = new FakeApi().onSendError({ status: 502, code: "mail_server_error", message: "No." });
    const blocked = createComposeStore({ mode: "new" }, { api: failing, clock: new FakeClock(), random: new FakeRandom() });
    expect(await blocked.send()).toBeNull();
    expect(blocked.open.value).toBe(true);
  });

  it("calls onSendAccepted with the armed response", async () => {
    const api = new FakeApi();
    const clock = new FakeClock();
    const seen: string[] = [];
    const store = createComposeStore(
      { mode: "new", subject: "Hi" },
      { api, clock, random: new FakeRandom(), onSendAccepted: (res) => seen.push(res.send_id) },
    );

    await store.send();
    expect(seen).toEqual(["send-1"]);
  });
});

describe("adoptIdentity and overlapping saves (027 B3, review note 1)", () => {
  it("adopts a live copy so the next save supersedes it", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    await store.save(true);
    store.adoptIdentity({ messageId: "<undo-copy@example.test>", uid: 77, uidValidity: 44 });

    await store.save(true);
    const last = api.saveDraftCalls()[api.saveDraftCalls().length - 1]!;
    expect(last.request.messageId).toBe("<undo-copy@example.test>");
    expect(last.request.replace).toEqual({ messageId: "<undo-copy@example.test>", uid: 77, uidValidity: 44 });
  });

  it("adopting clears a stale conflict notice from before the send", async () => {
    const api = new FakeApi().onDraftSaveReply({ duplicate: true });
    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    await store.save(true);
    expect(store.conflictNotice.value).toBe(true);

    store.adoptIdentity({ messageId: "<undo-copy@example.test>", uid: 77, uidValidity: 44 });
    expect(store.conflictNotice.value).toBe(false);
  });

  it("adopting clears a stuck Saving state left by a stale in-flight save", async () => {
    let release: (() => void) | undefined;
    const gate = new Promise<void>((resolve) => (release = resolve));
    const api = new FakeApi();
    api.saveDraft = async (key, request) => {
      api.calls.push({ kind: "saveDraft", key, request });
      await gate;
      return { draft: { uid: 11, uidValidity: 44, messageId: "<[REDACTED_EMAIL]>", omittedAttachments: false, duplicate: false } };
    };

    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });
    const pending = store.save(false);
    expect(store.saving.value).toBe(true);

    store.adoptIdentity({ messageId: "<[REDACTED_EMAIL]>", uid: 77, uidValidity: 44 });
    expect(store.saving.value).toBe(false);

    release?.();
    await pending;
    // The stale reply never flips it back on.
    expect(store.saving.value).toBe(false);
  });

  it("a slow autosave reply does not clobber a newer full save's identity", async () => {
    let releaseAutosave: (() => void) | undefined;
    const autosaveGate = new Promise<void>((resolve) => (releaseAutosave = resolve));
    const api = new FakeApi();
    api.saveDraft = async (key, request) => {
      api.calls.push({ kind: "saveDraft", key, request });
      if (request.full === false) {
        // The autosave hangs; a full save runs and its reply lands first.
        await autosaveGate;
        return { draft: { uid: 11, uidValidity: 44, messageId: "<autosave@example.test>", omittedAttachments: false, duplicate: false } };
      }

      return { draft: { uid: 77, uidValidity: 44, messageId: "<full@example.test>", omittedAttachments: false, duplicate: false } };
    };

    const store = createComposeStore({ mode: "new" }, { api, clock: new FakeClock(), random: new FakeRandom() });

    const auto = store.save(false);
    await store.save(true);
    releaseAutosave?.();
    await auto;

    // The next save claims the full save's identity, not the stale autosave's.
    await store.save(true);
    const last = api.saveDraftCalls()[api.saveDraftCalls().length - 1]!;
    expect(last.request.messageId).toBe("<full@example.test>");
    expect(last.request.replace!.uid).toBe(77);
  });
});

describe("a quote arriving late (velo-uvd)", () => {
  const quote = '<div class="gmail_quote">quoted</div>';

  function reply() {
    const api = new FakeApi();
    const clock = new FakeClock();
    const store = createComposeStore({ mode: "reply" }, { api, clock, random: new FakeRandom(), signature: "Sig" });

    return { api, clock, store };
  }

  it("appends below the typed text and signature", () => {
    const { store } = reply();
    store.setBody("<p>typed</p><p>-- <br>Sig</p>");

    store.seedQuote(quote);

    expect(store.html.value).toBe(`<p>typed</p><p>-- <br>Sig</p>${quote}`);
  });

  it("autosaves the quote over a copy saved without it", async () => {
    const { api, clock, store } = reply();
    await store.save(true);

    store.seedQuote(quote);
    clock.advance(autosaveDelay);

    expect(api.saveDraftCalls()).toHaveLength(2);
    expect(api.saveDraftCalls()[1]!.request.body.html).toContain(quote);
  });

  it("saves nothing for an untouched reply", () => {
    const { api, clock, store } = reply();

    store.seedQuote(quote);
    clock.advance(autosaveDelay);

    expect(api.saveDraftCalls()).toHaveLength(0);
  });

  it("does not autosave after a send that beat the quote", async () => {
    const { api, clock, store } = reply();
    await store.send();

    store.seedQuote(quote);
    clock.advance(autosaveDelay);

    expect(api.sendDraftCalls()[0]!.request.body.html).not.toContain(quote);
    expect(api.saveDraftCalls()).toHaveLength(0);
  });

  it("waits for a save in flight, then replaces its copy", async () => {
    const { api, clock, store } = reply();
    api.holdSaveDrafts();
    const first = store.save(true);

    store.seedQuote(quote);
    clock.advance(autosaveDelay);
    expect(api.saveDraftCalls()).toHaveLength(1);

    api.releaseSaveDrafts();
    await first;
    await Promise.resolve();
    clock.advance(autosaveDelay);

    expect(api.saveDraftCalls()).toHaveLength(2);
    expect(api.saveDraftCalls()[1]!.request.replace).toBeDefined();
  });

  it("saves no draft when a send starts while the earlier save is still in flight", async () => {
    const { api, clock, store } = reply();
    api.holdSaveDrafts();
    const first = store.save(true);
    store.seedQuote(quote);
    let refuse = (): void => undefined;
    api.sendDraft = () =>
      new Promise((_, reject) => {
        refuse = () => reject(new Error("refused"));
      });
    const sent = store.send();

    api.releaseSaveDrafts();
    await first;
    await Promise.resolve();
    clock.advance(autosaveDelay);
    expect(api.saveDraftCalls()).toHaveLength(1);

    // A refusal must still get the quote into the draft.
    refuse();
    await sent;
    clock.advance(autosaveDelay);
    expect(api.saveDraftCalls()).toHaveLength(2);
    expect(api.saveDraftCalls()[1]!.request.body.html).toContain(quote);
  });

  for (const [name, leave] of [
    ["superseded", async (store: ComposeStore) => {
      void store.save(true);
      store.dispose();
    }],
    ["closed", async (store: ComposeStore) => void (await store.close())],
  ] as const) {
    it(`files the quote of a reply ${name} before it arrived (velo-2e5)`, async () => {
      const { api, store } = reply();
      await leave(store);

      store.seedQuote(quote);
      for (let i = 0; i < 20; i++) {
        await Promise.resolve();
      }

      const calls = api.saveDraftCalls();
      expect(calls).toHaveLength(2);
      expect(calls[1]!.request.body.html).toContain(quote);
      expect(calls[1]!.request.replace).toBeDefined();
      expect(calls[1]!.request.full).toBe(true);
    });
  }

  it("saves nothing when the quote of a discarded or sent reply arrives", async () => {
    for (const leave of [(s: ComposeStore) => s.discard(), (s: ComposeStore) => s.send()]) {
      const { api, clock, store } = reply();
      await store.save(true);
      await leave(store);

      store.seedQuote(quote);
      clock.advance(autosaveDelay);

      expect(api.saveDraftCalls()).toHaveLength(1);
    }
  });

  it("saves no draft while a send is in flight", async () => {
    const { api, clock, store } = reply();
    await store.save(true);
    const sent = store.send();

    store.seedQuote(quote);
    clock.advance(autosaveDelay);
    await sent;

    expect(api.saveDraftCalls()).toHaveLength(1);
  });

  it("saves the quote when the send that was in flight is refused", async () => {
    const { api, clock, store } = reply();
    await store.save(true);
    api.sendDraft = () => Promise.reject(new Error("refused"));
    const sent = store.send();

    store.seedQuote(quote);
    await sent;
    clock.advance(autosaveDelay);

    expect(api.saveDraftCalls()).toHaveLength(2);
    expect(api.saveDraftCalls()[1]!.request.body.html).toContain(quote);
  });
});
