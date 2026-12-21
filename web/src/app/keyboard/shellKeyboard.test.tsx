import { screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeConfirm } from "../../testing/FakeConfirm";
import { strings } from "../strings";
import type { SessionResponse, ThreadDetail, ThreadSummary, ThreadsResponse } from "../api/types";

// Keyboard journeys through the real shell (032, SPEC §15.6/§15.8, plan §6).
// They drive real key events with @testing-library/user-event (TESTING §12.2),
// so the wiring from a native event through the pure dispatcher to the store is
// proven, not just the pure layer.

function address(local: string): string {
  return `${local}@example.test`;
}

const session: SessionResponse = {
  user: { id: 42, username: address("me") },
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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 1 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
    { id: 3, name: "Sent", parentId: null, role: "sent", total: 0, unread: 0 },
  ],
  delim: "/",
};

function thread(key: string, subject: string, over: Partial<ThreadSummary> = {}): ThreadSummary {
  return {
    key,
    subject,
    participants: [{ name: "Ann Lee", addr: address("ann.lee") }],
    messageCount: 1,
    snippet: "the snippet",
    date: "2024-03-04T14:14:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    ...over,
  };
}

function page(items: ThreadSummary[]): ThreadsResponse {
  return { total: items.length, items };
}

function detail(key: string): ThreadDetail {
  return {
    key,
    subject: key,
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    messages: [
      {
        id: 1,
        from: { name: "Ann", addr: address("ann.lee") },
        to: [{ name: "Me", addr: address("me") }],
        cc: [],
        replyTo: "",
        subject: key,
        snippet: "",
        date: "2024-03-04T14:14:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
  };
}

function setup(api: FakeApi, options: { confirm?: FakeConfirm; path?: string } = {}) {
  const user = userEvent.setup({ delay: null });
  const rendered = renderApp({ api, signedIn: true, path: options.path ?? "/inbox", confirm: options.confirm });
  return { user, ...rendered };
}

describe("keyboard: list movement and opening", () => {
  it("moves focus between rows with j/k and opens with o", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First"), thread("b", "Second")]))
      .onThreadDetail("b", detail("b"));
    const { user, navigation } = setup(api);

    const grid = await screen.findByRole("grid", { name: strings.shell.listLabel });
    const rows = within(grid).getAllByRole("row");
    // j moves the active row to the second row and focuses it.
    await user.keyboard("j");
    await waitFor(() => expect(document.activeElement).toBe(rows[1]));

    // o opens the focused row.
    await user.keyboard("o");
    await waitFor(() => expect(navigation.path()).toBe("/inbox/b"));
  });

  it("opens with Enter and returns with u, restoring focus to the row", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First"), thread("b", "Second")]))
      .onThreadDetail("a", detail("a"));
    const { user, navigation } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });

    await user.keyboard("{Enter}");
    await waitFor(() => expect(navigation.path()).toBe("/inbox/a"));

    // The conversation heading took focus on open (SPEC §15.8).
    const heading = await screen.findByRole("heading", { name: "a" });
    await waitFor(() => expect(document.activeElement).toBe(heading));

    await user.keyboard("u");
    await waitFor(() => expect(navigation.path()).toBe("/inbox"));
    // Focus returns to the row we left, re-queried after the list remounts.
    const back = await screen.findByRole("grid", { name: strings.shell.listLabel });
    const rows = within(back).getAllByRole("row");
    await waitFor(() => expect(document.activeElement).toBe(rows[0]));
  });

  it("exposes grid roles, aria-selected and one tabbable row", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First"), thread("b", "Second")]));
    const { user } = setup(api);

    const grid = await screen.findByRole("grid", { name: strings.shell.listLabel });
    expect(grid.getAttribute("aria-multiselectable")).toBe("true");
    const rows = within(grid).getAllByRole("row");
    expect(rows.filter((r) => r.getAttribute("tabindex") === "0")).toHaveLength(1);

    // x selects the active row and mirrors into aria-selected.
    await user.keyboard("x");
    await waitFor(() => expect(rows[0]?.getAttribute("aria-selected")).toBe("true"));
    expect(rows[1]?.getAttribute("aria-selected")).toBe("false");
  });
});

describe("keyboard: actions", () => {
  it("archives the open conversation with e and undoes it with z", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First")]))
      .onThreadDetail("a", detail("a"))
      .onActionReply({ action_id: "act-archive", undoable: true });
    const { user, navigation } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("{Enter}");
    await waitFor(() => expect(navigation.path()).toBe("/inbox/a"));

    await user.keyboard("e");
    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["a"] }));

    // The Undo toast is up; z runs it.
    await screen.findByRole("button", { name: strings.toast.undo });
    await user.keyboard("z");
    await waitFor(() => expect(api.undoCalls()).toEqual(["act-archive"]));
  });

  it("stars with s and marks read with Shift+i", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First", { unread: true })]));
    const { user } = setup(api);

    const grid = await screen.findByRole("grid", { name: strings.shell.listLabel });
    await within(grid).findByText("First");

    await user.keyboard("s");
    await waitFor(() => expect(api.actionCalls().some((c) => c.op === "star")).toBe(true));

    await user.keyboard("{Shift>}i{/Shift}");
    await waitFor(() => expect(api.actionCalls().some((c) => c.op === "mark_read")).toBe(true));
  });

  it("selects with x then applies * a and * n", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First"), thread("b", "Second")]));
    const { user } = setup(api);

    const grid = await screen.findByRole("grid", { name: strings.shell.listLabel });
    const rows = within(grid).getAllByRole("row");

    await user.keyboard("x");
    await waitFor(() => expect(rows[0]?.getAttribute("aria-selected")).toBe("true"));

    await user.keyboard("*a");
    await waitFor(() => expect(rows[1]?.getAttribute("aria-selected")).toBe("true"));

    await user.keyboard("*n");
    await waitFor(() => expect(rows[0]?.getAttribute("aria-selected")).toBe("false"));
  });

  it("deletes from Trash only after the injected confirmation", async () => {
    const confirm = new FakeConfirm(true);
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("trash", page([thread("t", "Gone")]));
    const { user } = setup(api, { confirm, path: "/trash" });

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("#");

    await waitFor(() => expect(confirm.count()).toBe(1));
    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "delete_forever", threads: ["t"] }));
  });
});

describe("keyboard: navigation and focus", () => {
  it("focuses the search box with /", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("/");
    const search = screen.getByRole("searchbox", { name: strings.search.label });
    await waitFor(() => expect(document.activeElement).toBe(search));
  });

  it("goes to the inbox with g i and opens the folder picker with g l", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First")]))
      .onThreads("starred", page([thread("s", "Starred")]));
    const { user, navigation } = setup(api, { path: "/starred" });

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("gi");
    await waitFor(() => expect(navigation.path()).toBe("/inbox"));

    await user.keyboard("gl");
    expect(await screen.findByRole("dialog", { name: strings.keyboard.folderPickerTitle })).toBeTruthy();
  });

  it("does not let a pending g swallow text typed into a field", async () => {
    // B1: a stray `g` used to eat the first character typed into any field.
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    const grid = await screen.findByRole("grid", { name: strings.shell.listLabel });
    within(grid).getAllByRole("row")[0]!.focus();
    await user.keyboard("g");
    // The pending cue is showing now; clicking into a field cancels it.
    expect(await screen.findByRole("status")).toBeTruthy();

    const search = screen.getByRole("searchbox", { name: strings.search.label });
    await user.click(search);
    // The pending cue clears on the click itself, before any key is pressed, so
    // it cannot outlive the sequence (B1).
    expect(screen.queryByText(strings.keyboard.pendingPrefix)).toBeNull();

    await user.type(search, "hello");

    expect((search as HTMLInputElement).value).toBe("hello");
    expect(screen.queryByText(strings.keyboard.pendingPrefix)).toBeNull();
  });

  it("lets Tab escape a pending g instead of trapping focus", async () => {
    // B1: `g` then a non-continuation key must pass through, so Tab still moves.
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First"), thread("b", "Second")]));
    const { user } = setup(api);

    const grid = await screen.findByRole("grid", { name: strings.shell.listLabel });
    const rows = within(grid).getAllByRole("row");
    rows[0]!.focus();
    await user.keyboard("g");
    const before = document.activeElement;
    await user.tab();

    expect(document.activeElement).not.toBe(before);
    expect(document.activeElement).not.toBe(rows[0]);
  });

  it("opens the folder picker with v and moves the open conversation", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First")]))
      .onThreadDetail("a", detail("a"));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("{Enter}");
    await screen.findByRole("heading", { name: "a" });

    await user.keyboard("v");
    const dialog = await screen.findByRole("dialog", { name: strings.keyboard.folderPickerTitle });
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));

    await waitFor(() => expect(api.actionCalls().some((c) => c.op === "move" && c.target === "Archive")).toBe(true));
  });

  it("opens help with ? listing every binding and closes it with Esc", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("?");
    const dialog = await screen.findByRole("dialog", { name: strings.keyboard.helpTitle });
    expect(within(dialog).getByText(strings.keyboard.labels.compose)).toBeTruthy();
    expect(within(dialog).getByText(strings.keyboard.labels.help)).toBeTruthy();

    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: strings.keyboard.helpTitle })).toBeNull());
  });

  it("steps messages within a conversation with n/p", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "First")]))
      .onThreadDetail("a", {
        ...detail("a"),
        messages: [
          { ...detail("a").messages[0]!, id: 1, unread: true },
          { ...detail("a").messages[0]!, id: 2, unread: true },
        ],
      });
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("{Enter}");
    await screen.findByRole("heading", { name: "a" });

    await user.keyboard("n");
    // Focus lands on the first conversation message section.
    const messages = document.querySelectorAll(".conversation-message");
    await waitFor(() => expect(document.activeElement).toBe(messages[0]));
    await user.keyboard("n");
    await waitFor(() => expect(document.activeElement).toBe(messages[1]));
  });

  it("opens compose with c", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("c");
    expect(await screen.findByRole("region", { name: strings.compose.newMessage })).toBeTruthy();
  });
});

describe("keyboard: ignore-while-typing and shortcuts-off", () => {
  it("does nothing when e is typed into the search box", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("/");
    const search = screen.getByRole("searchbox", { name: strings.search.label });
    await user.type(search, "e");

    expect(api.actionCalls()).toHaveLength(0);
    expect((search as HTMLInputElement).value).toBe("e");
  });

  it("ignores single-key shortcuts while typing in the compose window", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("c");
    await screen.findByRole("region", { name: strings.compose.newMessage });

    // Typing "e" and "s" in the compose subject must not archive or star.
    const subject = screen.getByRole("textbox", { name: strings.compose.subject });
    await user.type(subject, "es");
    expect((subject as HTMLInputElement).value).toBe("es");
    expect(api.actionCalls()).toHaveLength(0);
  });

  it("dispatches nothing when the shortcuts setting is off", async () => {
    const off: SessionResponse = { ...session, settings: { ...session.settings, shortcuts: false } };
    const api = new FakeApi().onSession(off).onFolders(folders).onThreads("inbox", page([thread("a", "First")]));
    const { user } = setup(api);

    await screen.findByRole("grid", { name: strings.shell.listLabel });
    await user.keyboard("s");

    // Give any (wrong) dispatch a turn to fire before asserting it did not.
    await waitFor(() => expect(api.calls.some((c) => c.kind === "threads")).toBe(true));
    expect(api.actionCalls()).toHaveLength(0);
  });
});
