import { describe, expect, it } from "vitest";
import { alreadyIn, canDrop, movableFolder } from "./listInteractions";
import type { FoldersResponse, MessageSummary, ThreadSummary } from "../api/types";
import type { Route } from "../router/routes";

const folders: FoldersResponse = {
  folders: [
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 0, unread: 0 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
    { id: 3, name: "Trash", parentId: null, role: "trash", total: 0, unread: 0 },
    { id: 4, name: "Drafts", parentId: null, role: "drafts", total: 0, unread: 0 },
    { id: 5, name: "Projects", parentId: null, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

function thread(key: string, folderName = "INBOX"): ThreadSummary {
  return {
    key,
    subject: key,
    participants: [],
    messageCount: 1,
    snippet: "",
    date: "2024-03-04T14:14:00Z",
    folders: [{ id: 1, name: folderName, role: null }],
    unread: false,
    starred: false,
    hasAttachment: false,
  };
}

function message(id: number, folderName = "INBOX"): MessageSummary {
  return {
    id,
    threadKey: `t${id}`,
    from: { name: "Ann", addr: "ann@example.test" },
    subject: `s${id}`,
    snippet: "",
    date: "2024-03-04T14:14:00Z",
    folder: { id: 1, name: folderName, role: null },
    unread: false,
    starred: false,
    hasAttachment: false,
  };
}

const inboxRoute: Route = { view: "inbox", page: 1 };

describe("list drag and drop rules (034)", () => {
  it("never resolves Trash or Drafts as a move target", () => {
    expect(movableFolder(folders, "Archive")?.name).toBe("Archive");
    expect(movableFolder(folders, "Trash")).toBeUndefined();
    expect(movableFolder(folders, "Drafts")).toBeUndefined();
    expect(movableFolder(folders, "Missing")).toBeUndefined();
  });

  it("accepts a real folder that is not the current one", () => {
    expect(canDrop(inboxRoute, folders, [thread("a")], new Set(["a"]), "Archive")).toBe(true);
    expect(canDrop(inboxRoute, folders, [thread("a")], new Set(["a"]), "Trash")).toBe(false);
    expect(canDrop(inboxRoute, folders, [thread("a")], new Set(["a"]), "Drafts")).toBe(false);
    expect(canDrop(inboxRoute, folders, [thread("a")], new Set(["a"]), "Nope")).toBe(false);
  });

  it("refuses the folder already being viewed", () => {
    const route: Route = { view: "folder", folderName: "Archive", page: 1 };
    expect(canDrop(route, folders, [thread("a", "INBOX")], new Set(["a"]), "Archive")).toBe(false);
  });

  it("refuses when every dragged row is already in the target", () => {
    const items = [thread("a", "Archive"), message(7, "Archive")];
    expect(alreadyIn(items[0]!, "Archive")).toBe(true);
    expect(alreadyIn(items[1]!, "Archive")).toBe(true);
    expect(canDrop(inboxRoute, folders, items, new Set(["a", "7"]), "Archive")).toBe(false);
    // One row elsewhere is enough to make the drop meaningful.
    expect(canDrop(inboxRoute, folders, [...items, thread("b", "INBOX")], new Set(["b"]), "Archive")).toBe(
      true,
    );
  });

  it("refuses an empty payload", () => {
    expect(canDrop(inboxRoute, folders, [thread("a")], new Set(), "Archive")).toBe(false);
  });
});
