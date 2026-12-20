import { describe, expect, it } from "vitest";
import { FakeApi, fakeMessages } from "./FakeApi";

// FakeApi is production-grade test infrastructure (TESTING.md §5.2): its own
// behavior — scenarios, recording, the hold hook, per-domain discovery — is
// covered so a test relying on it can trust it.

describe("FakeApi sign-in", () => {
  it("records each call and returns a user echoing the username", async () => {
    const api = new FakeApi();
    const res = await api.signIn({ username: "ann", password: "pw", remember: false });

    expect(res.user.username).toBe("ann");
    expect(api.signInCalls()).toHaveLength(1);
  });

  it("throws the scenario's envelope with the fake's own message copy", async () => {
    const api = new FakeApi().onSignInScenario("wrong_credentials");

    await expect(api.signIn({ username: "ann", password: "pw", remember: false })).rejects.toEqual({
      status: 401,
      code: "invalid_credentials",
      message: fakeMessages.wrongCredentials,
    });
  });

  it("only fails custom_servers_disabled when a servers block is present", async () => {
    const api = new FakeApi().onSignInScenario("custom_servers_disabled");

    await expect(
      api.signIn({
        username: "ann",
        password: "pw",
        remember: false,
        servers: { imap: { host: "h", port: 993, security: "tls" } },
      }),
    ).rejects.toMatchObject({ code: "custom_servers_disabled" });

    await expect(api.signIn({ username: "ann", password: "pw", remember: false })).resolves.toBeTruthy();
  });

  it("holds a request open until released", async () => {
    const api = new FakeApi().hold();
    let settled = false;
    const pending = api.signIn({ username: "ann", password: "pw", remember: false }).then(() => {
      settled = true;
    });

    await Promise.resolve();
    expect(settled).toBe(false);
    expect(api.isHeld).toBe(true);

    api.release();
    await pending;
    expect(settled).toBe(true);
  });
});

describe("FakeApi discover", () => {
  it("returns the scripted answer for a known domain and nulls otherwise", async () => {
    const api = new FakeApi().onDiscover("example.com", {
      imap: { host: "imaps.example.com", port: 993, security: "tls" },
      smtp: null,
    });

    const known = await api.discover("ann" + "@" + "example.com");
    expect(known.imap?.host).toBe("imaps.example.com");

    const unknown = await api.discover("ann" + "@" + "other.example");
    expect(unknown).toEqual({ imap: null, smtp: null });
    expect(api.discoverCalls()).toHaveLength(2);
  });
});

describe("FakeApi folders and threads", () => {
  it("records a folders call and returns the scripted answer", async () => {
    const api = new FakeApi().onFolders({
      folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 1 }],
      delim: "/",
    });

    const res = await api.folders();

    expect(res.folders).toHaveLength(1);
    expect(api.calls.some((c) => c.kind === "folders")).toBe(true);
  });

  it("records the threads query and returns the scripted page", async () => {
    const api = new FakeApi().onThreads("inbox", { total: 1, items: [] });

    const res = await api.threads({ view: "inbox", page: 1, size: 25 });

    expect(res.total).toBe(1);

    const call = api.calls.find((c) => c.kind === "threads");
    expect(call).toBeDefined();
    if (call !== undefined && call.kind === "threads") {
      expect(call.query.view).toBe("inbox");
      expect(call.query.page).toBe(1);
    }
  });

  it("returns an empty page for an unscripted view", async () => {
    const res = await new FakeApi().threads({ view: "sent" });

    expect(res).toEqual({ total: 0, items: [] });
  });

  it("records folder mutations and echoes the name", async () => {
    const api = new FakeApi();

    await api.createFolder({ name: "Projects" });
    const renamed = await api.renameFolder(1, { name: "Work" });
    await api.deleteFolder(1, false);

    expect(renamed.folder.name).toBe("Work");
    expect(api.folderCalls()).toHaveLength(3);
  });

  it("throws the scripted folder error", async () => {
    const api = new FakeApi().onFolderError({
      status: 409,
      code: "folder_not_empty",
      message: "still has messages",
    });

    await expect(api.deleteFolder(5, false)).rejects.toMatchObject({ code: "folder_not_empty" });
  });
});

describe("FakeApi session", () => {
  it("returns the golden default shape when not scripted", async () => {
    const api = new FakeApi();

    const session = await api.session();

    expect(session.user.id).toBe(42);
    expect(session.settings.pageSize).toBe(50);
    expect(session.settings.conversationView).toBe(true);
    expect(api.sessionCalls()).toBe(1);
  });

  it("throws the scripted session error", async () => {
    const api = new FakeApi().onSessionError({ status: 503, code: "syncing", message: "ready soon" });

    await expect(api.session()).rejects.toMatchObject({ code: "syncing" });
  });
});

describe("FakeApi thread detail hold", () => {
  it("holds a detail read open until released", async () => {
    const detail = { key: "k1", subject: "s", folders: [], messages: [], unread: false, starred: false, hasAttachment: false };
    const api = new FakeApi().onThreadDetail("k1", detail).holdThreadDetail();
    let settled = false;
    const pending = api.thread("k1", { view: "inbox" }).then(() => {
      settled = true;
    });

    await Promise.resolve();
    expect(settled).toBe(false);
    expect(api.threadCalls()).toHaveLength(1);

    api.releaseThreadDetail();
    await pending;
    expect(settled).toBe(true);
  });
});
