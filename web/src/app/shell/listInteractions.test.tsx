import { fireEvent, screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeConfirm } from "../../testing/FakeConfirm";
import { FakeViewport } from "../../testing/FakeViewport";
import { strings } from "../strings";
import type { MessageSummary, ParsedDraft, SessionResponse, ThreadDetail, ThreadSummary, ThreadsResponse } from "../api/types";

// The list's four interactions (034, SPEC §15.2/§15.3/§15.9): row affordances,
// the select/action toolbar, drag and drop onto folders, and hover prefetch.
// Queries are by role and accessible name; timers come from FakeClock, and drag
// events are explicit (no sleeps, no globals; TESTING §12.2).

/** hover and unhover are a mouse or trackpad entering and leaving a row. */
function hover(row: HTMLElement, pointer: PointerEventInit = { pointerType: "mouse" }): void {
  fireEvent.pointerEnter(row, pointer);
}

function unhover(row: HTMLElement): void {
  fireEvent.pointerLeave(row, { pointerType: "mouse" });
}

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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 3 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
    { id: 3, name: "Trash", parentId: null, role: "trash", total: 0, unread: 0 },
    { id: 4, name: "Drafts", parentId: null, role: "drafts", total: 0, unread: 0 },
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

function page(items: ThreadSummary[], total = items.length): ThreadsResponse {
  return { total, items };
}

function detail(key: string): ThreadDetail {
  return {
    key,
    subject: key,
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: true,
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
        unread: true,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
  };
}

function app(
  api: FakeApi,
  options: { path?: string; viewport?: FakeViewport; confirm?: FakeConfirm } = {},
) {
  return renderApp({
    api,
    signedIn: true,
    path: options.path ?? "/inbox",
    viewport: options.viewport,
    confirm: options.confirm,
  });
}

/** rowFor finds a data row by subject regardless of the row's computed name. */
async function rowFor(subject: string): Promise<HTMLElement> {
  const cell = await screen.findByText(subject, { selector: ".row__subject-text" });
  return cell.closest("tr") as HTMLElement;
}

describe("row affordances (034)", () => {
  it("toggles one row from its checkbox without opening the conversation", async () => {
    const user = userEvent.setup({ delay: null });
    const { navigation } = app(
      new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")])),
    );

    const checkbox = await screen.findByRole("checkbox", {
      name: strings.shell.rowCheckbox.replace("{subject}", "Alpha"),
    });
    await user.click(checkbox);

    expect((checkbox as HTMLInputElement).checked).toBe(true);
    expect(navigation.path()).toBe("/inbox");
  });

  const rowCheckbox = (subject: string): Promise<HTMLInputElement> =>
    screen.findByRole("checkbox", {
      name: strings.shell.rowCheckbox.replace("{subject}", subject),
    }) as Promise<HTMLInputElement>;

  const fourRows = (): FakeApi =>
    new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads(
        "inbox",
        page([thread("a", "Alpha"), thread("b", "Beta"), thread("c", "Gamma"), thread("d", "Delta")]),
      );

  it("range-selects from the anchor with a shift-click on a checkbox, without opening", async () => {
    const user = userEvent.setup({ delay: null });
    const { navigation } = app(fourRows());

    await user.click(await rowCheckbox("Beta"));
    await user.keyboard("{Shift>}");
    await user.click(await rowCheckbox("Delta"));
    await user.keyboard("{/Shift}");

    expect((await rowCheckbox("Alpha")).checked).toBe(false);
    expect((await rowCheckbox("Beta")).checked).toBe(true);
    expect((await rowCheckbox("Gamma")).checked).toBe(true);
    expect((await rowCheckbox("Delta")).checked).toBe(true);
    expect(navigation.path()).toBe("/inbox");
  });

  it("keeps other selections and ranges upward from the moved anchor", async () => {
    const user = userEvent.setup({ delay: null });
    app(fourRows());

    await user.click(await rowCheckbox("Alpha"));
    await user.click(await rowCheckbox("Delta"));
    await user.keyboard("{Shift>}");
    await user.click(await rowCheckbox("Beta"));
    await user.keyboard("{/Shift}");

    expect((await rowCheckbox("Alpha")).checked).toBe(true);
    expect((await rowCheckbox("Beta")).checked).toBe(true);
    expect((await rowCheckbox("Gamma")).checked).toBe(true);
    expect((await rowCheckbox("Delta")).checked).toBe(true);
  });

  it("deselects the range when the anchor was unchecked", async () => {
    const user = userEvent.setup({ delay: null });
    app(fourRows());

    await user.click(await rowCheckbox("Alpha"));
    await user.keyboard("{Shift>}");
    await user.click(await rowCheckbox("Delta"));
    await user.keyboard("{/Shift}");
    await user.click(await rowCheckbox("Beta"));
    await user.keyboard("{Shift>}");
    await user.click(await rowCheckbox("Gamma"));
    await user.keyboard("{/Shift}");

    expect((await rowCheckbox("Alpha")).checked).toBe(true);
    expect((await rowCheckbox("Beta")).checked).toBe(false);
    expect((await rowCheckbox("Gamma")).checked).toBe(false);
    expect((await rowCheckbox("Delta")).checked).toBe(true);
  });

  it("range-selects on a shift-click anywhere on the row instead of opening it", async () => {
    const user = userEvent.setup({ delay: null });
    const { navigation } = app(fourRows());

    await user.click(await rowCheckbox("Alpha"));
    const gamma = await rowFor("Gamma");
    await user.keyboard("{Shift>}");
    await user.click(within(gamma).getByText("Gamma", { selector: ".row__subject-text" }));
    await user.keyboard("{/Shift}");

    expect((await rowCheckbox("Alpha")).checked).toBe(true);
    expect((await rowCheckbox("Beta")).checked).toBe(true);
    expect((await rowCheckbox("Gamma")).checked).toBe(true);
    expect((await rowCheckbox("Delta")).checked).toBe(false);
    expect(gamma.getAttribute("aria-selected")).toBe("true");
    expect(navigation.path()).toBe("/inbox");
  });

  it("still opens a row on a plain click", async () => {
    const user = userEvent.setup({ delay: null });
    const api = fourRows().onThreadDetail("b", detail("b"));
    const { navigation } = app(api);

    await user.click(within(await rowFor("Beta")).getByText("Beta", { selector: ".row__subject-text" }));

    await waitFor(() => expect(navigation.path()).toBe("/inbox/b"));
  });

  it("suppresses the browser's text selection on a shift-press, not on a plain press", async () => {
    app(fourRows());

    const row = await rowFor("Beta");
    expect(fireEvent.mouseDown(row, { shiftKey: true })).toBe(false);
    expect(fireEvent.mouseDown(row)).toBe(true);
  });

  it("moves focus to the clicked row on a shift-press, since the default is suppressed", async () => {
    app(fourRows());

    const row = await rowFor("Beta");
    expect(document.activeElement).not.toBe(row);
    fireEvent.mouseDown(row, { shiftKey: true });
    expect(document.activeElement).toBe(row);
  });

  it("range-selects message rows when conversation view is off", async () => {
    const user = userEvent.setup({ delay: null });
    const message = (id: number, subject: string): MessageSummary => ({
      id,
      threadKey: `k${id}`,
      from: { name: "Ann Lee", addr: address("ann.lee") },
      subject,
      snippet: "the snippet",
      date: "2024-03-04T14:14:00Z",
      folder: { id: 1, name: "INBOX", role: "inbox" },
      unread: false,
      starred: false,
      hasAttachment: false,
    });
    const api = new FakeApi()
      .onSession({ ...session, settings: { ...session.settings, conversationView: false } })
      .onFolders(folders)
      .onThreads("inbox", { total: 3, items: [message(1, "One"), message(2, "Two"), message(3, "Three")] });
    app(api);

    await user.click(await rowCheckbox("One"));
    await user.keyboard("{Shift>}");
    await user.click(await rowCheckbox("Three"));
    await user.keyboard("{/Shift}");

    expect((await rowCheckbox("One")).checked).toBe(true);
    expect((await rowCheckbox("Two")).checked).toBe(true);
    expect((await rowCheckbox("Three")).checked).toBe(true);
  });

  it("stars and unstars one row without opening", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha"), thread("b", "Beta", { starred: true })]));
    const { navigation } = app(api);

    const alpha = await rowFor("Alpha");
    await user.click(within(alpha).getByRole("button", { name: strings.shell.starRow }));
    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "star", threads: ["a"] }));

    const beta = await rowFor("Beta");
    await user.click(within(beta).getByRole("button", { name: strings.shell.unstarRow }));
    await waitFor(() => expect(api.actionCalls()[1]).toMatchObject({ op: "unstar", threads: ["b"] }));
    expect(navigation.path()).toBe("/inbox");
  });

  it.each([
    ["a finger", { pointerType: "touch", buttons: 1 }],
    ["a pen touching the glass", { pointerType: "pen", buttons: 1 }],
  ])("leaves the row alone when %s taps it, so one tap acts", async (_name, pointer) => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")]));
    app(api);

    const row = await rowFor("Alpha");
    const before = row.className;
    // iOS follows the pointer events with emulated mouse events; neither may
    // change what the row shows, or Safari never sends the click.
    hover(row, pointer);
    fireEvent.mouseOver(row);
    fireEvent.mouseEnter(row);
    expect(row.className).toBe(before);

    await user.click(within(row).getByRole("checkbox"));
    expect(row.getAttribute("aria-selected")).toBe("true");
  });

  it("hovers the row for a pen held above the glass", async () => {
    app(new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")])));

    const row = await rowFor("Alpha");
    hover(row, { pointerType: "pen", buttons: 0 });
    await waitFor(() => expect(row.className).toContain("row--hover"));
    unhover(row);
    await waitFor(() => expect(row.className).not.toContain("row--hover"));
  });

  it("shows hover actions on the row, sends its op, and restores the date on leave", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha", { unread: true })]));
    app(api);

    const row = await rowFor("Alpha");
    hover(row);

    const archive = within(row).getByRole("button", { name: strings.actions.archive });
    await user.click(archive);
    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["a"] }));

    unhover(row);
    const date = within(row).getByText("Mar 4");
    expect(date.className).toContain("row__date-text");
  });

  it("marks a single row read from its hover control", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha", { unread: true })]));
    app(api);

    const row = await rowFor("Alpha");
    hover(row);
    await user.click(within(row).getByRole("button", { name: strings.actions.markRead }));
    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "mark_read", threads: ["a"] }));
  });

  it("permanently deletes a row from its hover control in Trash", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(true);
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("trash", page([thread("t", "Alpha")]));
    app(api, { path: "/trash", confirm });

    const row = await rowFor("Alpha");
    hover(row);
    expect(within(row).queryByRole("button", { name: strings.actions.delete })).toBeNull();
    await user.click(within(row).getByRole("button", { name: strings.actions.deleteForever }));

    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "delete_forever", threads: ["t"] }));
    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
  });

  it("permanently deletes a row from its hover control in Spam", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(true);
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("spam", page([thread("s", "Alpha")]));
    app(api, { path: "/spam", confirm });

    const row = await rowFor("Alpha");
    hover(row);
    await user.click(within(row).getByRole("button", { name: strings.actions.deleteForever }));

    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "delete_forever", threads: ["s"] }));
    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
  });

  it("keeps the row when a Trash hover delete is not confirmed", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(false);
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("trash", page([thread("t", "Alpha")]));
    app(api, { path: "/trash", confirm });

    const row = await rowFor("Alpha");
    hover(row);
    await user.click(within(row).getByRole("button", { name: strings.actions.deleteForever }));

    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
    expect(api.actionCalls()).toEqual([]);
    expect(await rowFor("Alpha")).toBeTruthy();
  });

  it("moves the hover actions into the toolbar below 768 px", async () => {
    app(
      new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")])),
      { viewport: new FakeViewport(true) },
    );

    const row = await rowFor("Alpha");
    expect(within(row).queryByRole("button", { name: strings.actions.archive })).toBeNull();

    const toolbar = screen.getByRole("toolbar", { name: strings.shell.listLabel });
    expect(within(toolbar).getByRole("button", { name: strings.actions.archive })).toBeTruthy();
  });

  it("derives the narrow toolbar's mark toggle from the active row, both ways", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha", { unread: true }), thread("b", "Beta")]));
    app(api, { viewport: new FakeViewport(true) });

    await screen.findByRole("row", { name: /Alpha/ });
    // Roving focus starts on Alpha (unread), so Beta is read until we move.
    await user.keyboard("j");

    const toolbar = screen.getByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.actions.markUnread }));
    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "mark_unread", threads: ["b"] }));

    await user.keyboard("k");
    const markRead = within(toolbar).getByRole("button", { name: strings.actions.markRead });
    await user.click(markRead);
    await waitFor(() => expect(api.actionCalls()[1]).toMatchObject({ op: "mark_read", threads: ["a"] }));
  });
});

describe("list toolbar (034)", () => {
  it("selects exactly the page's matching rows from the menu", async () => {
    const user = userEvent.setup({ delay: null });
    app(
      new FakeApi().onSession(session).onFolders(folders).onThreads(
        "inbox",
        page([
          thread("a", "Alpha", { unread: true }),
          thread("b", "Beta", { starred: true }),
          thread("c", "Gamma"),
        ]),
      ),
    );

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.selectLabel }));
    await user.click(screen.getByRole("menuitem", { name: strings.shell.selectStarred }));

    expect(within(toolbar).getByText(strings.shell.selectionCount.replace("{count}", "1"))).toBeTruthy();
    expect((screen.getByRole("checkbox", { name: /Beta/ }) as HTMLInputElement).checked).toBe(true);
    expect((screen.getByRole("checkbox", { name: /Alpha/ }) as HTMLInputElement).checked).toBe(false);
  });

  it("agrees with the `*` shortcuts on the same selection", async () => {
    const user = userEvent.setup({ delay: null });
    app(new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")])));

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.keyboard("*a");
    await waitFor(() =>
      expect(within(toolbar).getByText(strings.shell.selectionCount.replace("{count}", "1"))).toBeTruthy(),
    );
  });

  it("acts on the selection and Clear empties it", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha"), thread("b", "Beta")]));
    app(api);

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.selectLabel }));
    await user.click(screen.getByRole("menuitem", { name: strings.shell.selectAll }));
    await waitFor(() =>
      expect(
        within(screen.getByRole("toolbar")).getByText(strings.shell.selectionCount.replace("{count}", "2")),
      ).toBeTruthy(),
    );

    await user.click(within(screen.getByRole("toolbar")).getByRole("button", { name: strings.actions.archive }));
    await waitFor(() =>
      expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["a", "b"], view: "inbox" }),
    );
  });

  it("does not offer Report spam for a selection", async () => {
    const user = userEvent.setup({ delay: null });
    app(new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")])));

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.selectLabel }));
    await user.click(screen.getByRole("menuitem", { name: strings.shell.selectAll }));
    await screen.findByText(strings.shell.selectionCount.replace("{count}", "1"));

    expect(within(toolbar).queryByRole("button", { name: "Report spam" })).toBeNull();
  });

  it("Clear empties the selection", async () => {
    const user = userEvent.setup({ delay: null });
    app(new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha"), thread("b", "Beta")])));

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.selectLabel }));
    await user.click(screen.getByRole("menuitem", { name: strings.shell.selectAll }));
    await screen.findByText(strings.shell.selectionCount.replace("{count}", "2"));

    await user.click(screen.getByRole("button", { name: strings.shell.clearSelection }));
    await waitFor(() =>
      expect(screen.queryByText(strings.shell.selectionCount.replace("{count}", "2"))).toBeNull(),
    );
  });

  it("refreshes the current page", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")]));
    app(api);

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    const before = api.calls.filter((c) => c.kind === "threads").length;
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.refresh }));
    await waitFor(() => expect(api.calls.filter((c) => c.kind === "threads").length).toBe(before + 1));
  });

  it("confirms a permanent delete in Trash", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(true);
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("trash", page([thread("a", "Alpha")]));
    app(api, { path: "/trash", confirm });

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.selectLabel }));
    await user.click(screen.getByRole("menuitem", { name: strings.shell.selectAll }));
    await user.click(within(toolbar).getByRole("button", { name: strings.actions.deleteForever }));

    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "delete_forever" }));
    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
  });

  it("opens Move to in the picker's move mode", async () => {
    const user = userEvent.setup({ delay: null });
    app(new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", page([thread("a", "Alpha")])));

    const toolbar = await screen.findByRole("toolbar", { name: strings.shell.listLabel });
    await user.click(within(toolbar).getByRole("button", { name: strings.shell.selectLabel }));
    await user.click(screen.getByRole("menuitem", { name: strings.shell.selectAll }));
    await user.click(within(toolbar).getByRole("button", { name: strings.actions.moveTo }));

    expect(await screen.findByRole("dialog", { name: strings.keyboard.folderPickerTitle })).toBeTruthy();
  });
});

describe("drag and drop onto folders (034)", () => {
  async function draggableRow(subject: string): Promise<HTMLElement> {
    return rowFor(subject);
  }

  function dragStart(row: HTMLElement): void {
    fireEvent.dragStart(row, { dataTransfer: new DataTransfer() });
  }

  function dragOver(target: HTMLElement): void {
    fireEvent.dragOver(target, { dataTransfer: new DataTransfer() });
  }

  function drop(target: HTMLElement): void {
    fireEvent.drop(target, { dataTransfer: new DataTransfer() });
  }

  function folderLink(name: string): HTMLElement {
    const nav = screen.getByRole("navigation", { name: strings.shell.navLabel });
    const link = nav.querySelector(`a[href="/folder/${name}"]`);
    if (link === null) {
      throw new Error(`no folder link for ${name}`);
    }

    return link.closest("li") as HTMLElement;
  }

  it("moves the selected rows in one view-scoped request", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha"), thread("b", "Beta")]));
    app(api);

    await user.click(await screen.findByRole("checkbox", { name: /Alpha/ }));
    await user.click(screen.getByRole("checkbox", { name: /Beta/ }));
    const row = await draggableRow("Alpha");
    dragStart(row);
    const target = folderLink("Archive");
    dragOver(target);
    drop(target);

    await waitFor(() =>
      expect(api.actionCalls()[0]).toMatchObject({
        op: "move",
        threads: ["a", "b"],
        view: "inbox",
        target: "Archive",
      }),
    );
  });

  it("drags only the unselected row it started on", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha"), thread("b", "Beta")]));
    app(api);

    await user.click(await screen.findByRole("checkbox", { name: /Alpha/ }));
    const row = await draggableRow("Beta");
    dragStart(row);
    const target = folderLink("Archive");
    dragOver(target);
    drop(target);

    await waitFor(() => expect(api.actionCalls()[0]).toMatchObject({ op: "move", threads: ["b"] }));
  });

  it("refuses Trash, Drafts and the current folder without a request", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("folder:2", page([thread("a", "Alpha", { folders: [{ id: 2, name: "Archive", role: null }] })]));
    app(api, { path: "/folder/Archive" });

    const row = await draggableRow("Alpha");
    dragStart(row);

    for (const name of ["Trash", "Drafts", "Archive"]) {
      const target = folderLink(name);
      dragOver(target);
      drop(target);
    }

    await waitFor(() => expect(api.actionCalls()).toHaveLength(0));
  });

  it("clears the drop state on Escape", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha")]));
    app(api);

    const row = await draggableRow("Alpha");
    dragStart(row);
    expect(row.className).toContain("row--dragging");
    fireEvent.keyDown(row, { key: "Escape" });
    await waitFor(() => expect(row.className).not.toContain("row--dragging"));
  });
});

describe("draft rows reopen compose (037, SPEC §12.1)", () => {
  const draft: MessageSummary = {
    id: 7,
    messageId: "draft-7@example.test",
    threadKey: "draft-7",
    from: { name: "Me", addr: address("me") },
    subject: "Draft to finish",
    snippet: "Draft body",
    date: "2024-03-04T14:14:00Z",
    folder: { id: 4, name: "Drafts", role: "drafts" },
    unread: false,
    starred: false,
    hasAttachment: false,
  };

  function parsedDraft(): ParsedDraft {
    return {
      uid: 11,
      uidValidity: 44,
      messageId: "<draft-11@example.test>",
      to: [{ name: "Bob", addr: address("bob") }],
      cc: [],
      bcc: [],
      subject: "Draft to finish",
      body: { html: "<p>Draft body</p>", plain: false },
      inReplyTo: "",
      references: [],
      forwardedFrom: "",
      attachments: [],
    };
  }

  function parsedDraftWith(over: Partial<ParsedDraft>): ParsedDraft {
    return { ...parsedDraft(), ...over };
  }

  function draftsApi(): FakeApi {
    return new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("drafts", page([draft]))
      .onParsedDraft(7, parsedDraft());
  }

  it("clicking a draft reopens it in compose instead of a read-only conversation", async () => {
    const user = userEvent.setup({ delay: null });
    const api = draftsApi();
    const { navigation } = app(api, { path: "/drafts" });

    await user.click(await screen.findByText("Draft to finish", { selector: ".row__subject-text" }));

    const compose = await screen.findByRole("region", { name: "Draft to finish" });
    expect((within(compose).getByLabelText(strings.compose.subject) as HTMLInputElement).value).toBe("Draft to finish");
    expect(api.readDraftCalls()).toEqual([7]);
    expect(api.calls).toContainEqual({ kind: "readDraft", id: 7, messageId: "draft-7@example.test" });
    expect(api.threadCalls()).toHaveLength(0);
    expect(navigation.path()).toBe("/drafts");
  });

  it("o on a focused draft row reopens compose too", async () => {
    const user = userEvent.setup({ delay: null });
    const api = draftsApi();
    app(api, { path: "/drafts" });

    const row = (await screen.findByText("Draft to finish", { selector: ".row__subject-text" })).closest("tr") as HTMLElement;
    row.focus();
    await user.keyboard("o");

    await screen.findByRole("region", { name: "Draft to finish" });
    expect(api.readDraftCalls()).toEqual([7]);
    expect(api.calls).toContainEqual({ kind: "readDraft", id: 7, messageId: "draft-7@example.test" });
    expect(api.threadCalls()).toHaveLength(0);
  });

  it("reopens a draft with its in-place attachments and pending badge", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("drafts", page([{ ...draft, hasAttachment: true }]))
      .onParsedDraft(7, parsedDraftWith({
        attachments: [{ part: "2", name: "notes.txt", type: "text/plain", size: 5, uploadId: "0a0b0c0d0e0f1011" }],
        pendingAttachments: [{ part: "", name: "large.bin", type: "application/octet-stream", size: 10, uploadId: "0a0b0c0d0e0f1012" }],
      }));
    app(api, { path: "/drafts" });

    await user.click(await screen.findByText("Draft to finish", { selector: ".row__subject-text" }));

    const compose = await screen.findByRole("region", { name: "Draft to finish" });
    const strip = within(compose).getByRole("list", { name: strings.compose.attachmentsHeading });
    expect(within(strip).getByText("notes.txt")).toBeTruthy();
    expect(within(strip).getByText("large.bin")).toBeTruthy();
    expect(within(compose).getByText(strings.compose.attachmentsPending)).toBeTruthy();

    // The next full save re-sends both upload refs, so closing the window no
    // longer destroys the server copy's attachments (037 B3/B4).
    await user.click(within(compose).getByRole("button", { name: strings.compose.close }));
    const save = api.saveDraftCalls().at(-1)!;
    expect(save.request.full).toBe(true);
    expect(save.request.attachments.map((a) => a.name)).toEqual(["notes.txt", "large.bin"]);
  });

  it("reopens a plain-text draft with its text in plain mode", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("drafts", page([draft]))
      .onParsedDraft(7, parsedDraftWith({ body: { html: "", text: "Hi <name> & co\nsecond line: a <b> c, x < y & z", plain: true } }));
    app(api, { path: "/drafts" });

    await user.click(await screen.findByText("Draft to finish", { selector: ".row__subject-text" }));

    const compose = await screen.findByRole("region", { name: "Draft to finish" });
    const body = within(compose).getByRole("textbox", { name: strings.compose.body }) as HTMLTextAreaElement;
    const text = "Hi <name> & co\nsecond line: a <b> c, x < y & z";
    expect(body.value).toBe(text);

    await user.click(within(compose).getByRole("button", { name: strings.compose.close }));
    const save = api.saveDraftCalls().at(-1)!;
    expect(save.request.body.plain).toBe(true);
    expect(save.request.body.html).toBe("<div>Hi &lt;name&gt; &amp; co</div><div>second line: a &lt;b&gt; c, x &lt; y &amp; z</div>");
  });
});

describe("hover prefetch (034)", () => {
  it("prefetches after 150 ms and a later open still marks read", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha", { unread: true })]))
      .onThreadDetail("a", detail("a"));
    const { clock } = app(api);

    const row = await draggableRow("Alpha");
    await user.hover(row);
    clock.advance(150);
    await waitFor(() => expect(api.threadCalls()).toHaveLength(1));
    expect(api.threadCalls()[0]).toMatchObject({ key: "a", query: { prefetch: true } });

    await user.click(row);
    await waitFor(() => {
      const calls = api.threadCalls();
      expect(calls).toHaveLength(2);
      expect(calls[1]?.query.prefetch ?? false).toBe(false);
    });
  });

  it("never prefetches from keyboard focus", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", page([thread("a", "Alpha"), thread("b", "Beta")]))
      .onThreadDetail("a", detail("a"));
    const { clock } = app(api);

    await screen.findByRole("row", { name: /Alpha/ });
    await user.keyboard("j");
    clock.advance(500);
    await Promise.resolve();
    expect(api.threadCalls()).toHaveLength(0);
  });

  async function draggableRow(subject: string): Promise<HTMLElement> {
    return rowFor(subject);
  }

  function dragStart(row: HTMLElement): void {
    fireEvent.dragStart(row, { dataTransfer: new DataTransfer() });
  }

  function dragOver(target: HTMLElement): void {
    fireEvent.dragOver(target, { dataTransfer: new DataTransfer() });
  }

  function drop(target: HTMLElement): void {
    fireEvent.drop(target, { dataTransfer: new DataTransfer() });
  }
});
