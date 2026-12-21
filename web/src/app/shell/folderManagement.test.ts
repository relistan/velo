import { describe, expect, it } from "vitest";
import type { SessionResponse, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeConfirm } from "../../testing/FakeConfirm";
import { FakeNavigation } from "../../testing/FakeNavigation";
import { strings } from "../strings";
import { createShellStore } from "./store";

// The folder-management store calls (037, SPEC §8.2): create, rename, and a
// delete that confirms with the server's non-empty refusal and retries with
// force only after the user agrees. No request is made before confirmation.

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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 0, unread: 0 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
    { id: 3, name: "Archive/2024", parentId: 2, role: null, total: 2, unread: 0 },
  ],
  delim: "/",
};

const empty: ThreadsResponse = { total: 0, items: [] };

function newStore(api: FakeApi, confirm = new FakeConfirm(true), path = "/inbox") {
  const store = createShellStore({
    api,
    navigation: new FakeNavigation(path),
    clock: new FakeClock(),
    locale: "en-US",
    timeZone: "UTC",
    confirm: confirm.fn,
    onSignedOut: () => undefined,
  });
  store.setSession(session);
  return { store, confirm };
}

function apiWithFolder(): FakeApi {
  return new FakeApi()
    .onFolders(folders)
    .onThreads("inbox", empty)
    .onThreads("folder:2", empty)
    .onThreads("folder:3", empty);
}

describe("folder management (037)", () => {
  it("creates a top-level folder and reloads the tree", async () => {
    const api = apiWithFolder();
    const { store } = newStore(api);
    await store.start();

    const before = api.calls.filter((c) => c.kind === "folders").length;
    expect(await store.createFolder(" Projects ")).toBe(true);

    expect(api.folderCalls()[0]).toMatchObject({ kind: "createFolder", request: { name: "Projects" } });
    expect(api.folderCalls()[0]).not.toMatchObject({ request: { parent: expect.anything() } });
    expect(api.calls.filter((c) => c.kind === "folders")).toHaveLength(before + 1);
    expect(store.toasts.value.some((t) => t.message === strings.shell.folderCreated)).toBe(true);
    store.dispose();
  });

  it("creates a child under the current folder by sending its id as parent", async () => {
    const api = apiWithFolder();
    const { store } = newStore(api, new FakeConfirm(true), "/folder/Archive");
    await store.start();

    expect(await store.createFolder("New child")).toBe(true);
    expect(api.folderCalls()[0]).toMatchObject({
      kind: "createFolder",
      request: { name: "New child", parent: "2" },
    });
    store.dispose();
  });

  it("refuses a blank folder name without a request", async () => {
    const api = apiWithFolder();
    const { store } = newStore(api);
    await store.start();

    expect(await store.createFolder("   ")).toBe(false);
    expect(api.folderCalls()).toHaveLength(0);
    expect(store.toasts.value.some((t) => t.message === strings.shell.folderNameRequired)).toBe(true);
    store.dispose();
  });

  it("renames in place without moving the folder to the top level", async () => {
    const api = apiWithFolder();
    const { store } = newStore(api, new FakeConfirm(true), "/folder/Archive/2024");
    await store.start();

    expect(await store.renameFolder(3, "Archive 2024")).toBe(true);
    expect(api.folderCalls()[0]).toMatchObject({
      kind: "renameFolder",
      id: 3,
      request: { name: "Archive 2024", parent: "2" },
    });
    store.dispose();
  });

  it("deletes an empty folder without confirmation", async () => {
    const api = apiWithFolder();
    const confirm = new FakeConfirm(true);
    const { store } = newStore(api, confirm);
    await store.start();

    expect(await store.deleteFolder(2, "Archive")).toBe(true);
    expect(api.folderCalls()).toEqual([{ kind: "deleteFolder", id: 2, force: false }]);
    expect(confirm.count()).toBe(0);
    store.dispose();
  });

  it("confirms a non-empty delete with the count, then retries with force", async () => {
    const api = apiWithFolder().onFolderError({
      status: 409,
      code: "folder_not_empty",
      message: "That folder still has messages.",
    });
    const confirm = new FakeConfirm(true);
    const { store } = newStore(api, confirm);
    await store.start();

    expect(await store.deleteFolder(3, "Archive/2024")).toBe(true);
    expect(confirm.messages()).toEqual([
      strings.shell.deleteFolderNonEmptyConfirm.replace("{count}", "2"),
    ]);
    expect(api.folderCalls()).toEqual([
      { kind: "deleteFolder", id: 3, force: false },
      { kind: "deleteFolder", id: 3, force: true },
    ]);
    store.dispose();
  });

  it("sends nothing destructive when the non-empty confirmation is declined", async () => {
    const api = apiWithFolder().onFolderError({
      status: 409,
      code: "folder_not_empty",
      message: "That folder still has messages.",
    });
    const confirm = new FakeConfirm(false);
    const { store } = newStore(api, confirm);
    await store.start();

    expect(await store.deleteFolder(3, "Archive/2024")).toBe(false);
    expect(api.folderCalls()).toEqual([{ kind: "deleteFolder", id: 3, force: false }]);
    expect(confirm.count()).toBe(1);
    store.dispose();
  });

  it("returns to the inbox after deleting the open folder", async () => {
    const api = apiWithFolder();
    const { store } = newStore(api, new FakeConfirm(true), "/folder/Archive");
    await store.start();

    expect(await store.deleteFolder(2, "Archive")).toBe(true);
    expect(store.route.value.view).toBe("inbox");
    store.dispose();
  });
});
