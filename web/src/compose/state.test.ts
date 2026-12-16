import { describe, expect, it } from "vitest";
import type { ApiClient, DraftSaveRequest } from "../app/api/types";
import { FakeApi } from "../testing/FakeApi";
import { FakeRandom } from "../testing/FakeRandom";
import { createComposeStore, isEmail, parseAddress } from "./state";

// The compose state (026, plan §4): chips parse/validate, the plain toggle, the
// send body, a failure keeping the window, the close full-save, discard, and
// reply seeding. A FakeApi records the wire requests so the test asserts the
// exact body, and a FakeRandom makes the draft key deterministic.

function addr(local: string): string {
  return `${local}@${"example.test"}`;
}

function newStore(api: ApiClient = new FakeApi()) {
  return createComposeStore({ mode: "new" }, { api, random: new FakeRandom(), signature: "-- \nAnn" });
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
      { api, random: new FakeRandom() },
    );

    expect(await store.send()).toBe(true);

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
      { api, random: new FakeRandom() },
    );

    expect(await store.send()).toBe(false);
    expect(store.open.value).toBe(true);
    expect(store.error.value).toBe("The mail server refused.");
    expect(store.subject.value).toBe("Hi");
    expect(store.html.value).toBe("<p>Hey</p>");
  });

  it("full-saves on close and closes", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new", subject: "Hi" }, { api, random: new FakeRandom() });

    await store.close();

    expect(store.open.value).toBe(false);
    const calls = api.saveDraftCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0]!.request.full).toBe(true);
    expect(calls[0]!.key).toBe(store.draftKey);
  });

  it("full-saves on minimize and keeps the window open, minimized", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, random: new FakeRandom() });

    await store.minimize();

    expect(store.open.value).toBe(true);
    expect(store.minimized.value).toBe(true);
    expect(api.saveDraftCalls()[0]!.request.full).toBe(true);
  });

  it("uploads an attachment and references it by upload id", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, random: new FakeRandom() });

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
      { api: new FakeApi(), random: new FakeRandom() },
    );

    expect(store.mode).toBe("reply_all");
    expect(store.to.value).toEqual([{ name: "Ann", addr: addr("ann") }]);
    expect(store.cc.value).toEqual([{ name: "Cy", addr: addr("cy") }]);
    expect(store.showCc.value).toBe(true);
    expect(store.subject.value).toBe("Re: Hello");
  });

  it("seeds a new message with the signature below the typed line", () => {
    const store = createComposeStore({ mode: "new" }, { api: new FakeApi(), random: new FakeRandom(), signature: "Ann\nEngineer" });

    expect(store.html.value).toContain("-- ");
    expect(store.html.value).toContain("Ann<br>Engineer");
  });

  it("places the signature above the reply quote", () => {
    const store = createComposeStore({ mode: "reply" }, { api: new FakeApi(), random: new FakeRandom(), signature: "Ann" });

    store.seedQuote('<div class="gmail_quote">quoted</div>');

    const html = store.html.value;
    expect(html.indexOf("-- ")).toBeLessThan(html.indexOf("gmail_quote"));
    expect(html).toContain("Ann");
  });

  it("deletes the server draft on discard after a save", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new", subject: "Hi" }, { api, random: new FakeRandom() });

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
    const store = createComposeStore({ mode: "new" }, { api, random: new FakeRandom() });

    expect(await store.discard()).toBe(true);
    expect(api.deleteDraftCalls()).toHaveLength(0);
    expect(store.open.value).toBe(false);
  });

  it("keeps the window open when a discard fails", async () => {
    const api = new FakeApi().onDeleteDraftError({ status: 502, code: "discard_failed", message: "Couldn't discard." });
    const store = createComposeStore({ mode: "new" }, { api, random: new FakeRandom() });

    await store.save(true);
    expect(await store.discard()).toBe(false);
    expect(store.open.value).toBe(true);
    expect(store.error.value).toBe("Couldn't discard.");
  });

  it("reuses the server Message-ID across saves", async () => {
    const api = new FakeApi();
    const store = createComposeStore({ mode: "new" }, { api, random: new FakeRandom() });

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
