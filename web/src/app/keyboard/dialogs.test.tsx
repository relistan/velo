import { screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { strings } from "../strings";
import type { SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";

// The shortcut dialog and the folder picker rendered as ils (032, SPEC §15.6,
// plan §6): the help table is the key map, and the picker drives both go and
// move modes keyboard-first.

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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

const emptyInbox: ThreadsResponse = { total: 0, items: [] };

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
        from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
        to: [],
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

describe("help dialog (032)", () => {
  it("opens from the top-bar help button and lists the bindings", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", emptyInbox);
    renderApp({ api, signedIn: true, path: "/inbox" });

    // The help button advertises its shortcut in its tooltip (SPEC §15.8).
    const help = await screen.findByRole("button", { name: `${strings.keyboard.helpButton} (?)` });
    expect(help.getAttribute("aria-keyshortcuts")).toBe("?");

    await user.click(help);
    const dialog = await screen.findByRole("dialog", { name: strings.keyboard.helpTitle });
    expect(within(dialog).getByText(strings.keyboard.labels.compose)).toBeTruthy();
    expect(within(dialog).getByText("c")).toBeTruthy();
    expect(within(dialog).getByText(strings.keyboard.labels.goInbox)).toBeTruthy();

    // The close button restores focus to itself (the dialog's own control).
    await user.click(within(dialog).getByRole("button", { name: strings.keyboard.helpClose }));
    await waitFor(() => expect(screen.queryByRole("dialog", { name: strings.keyboard.helpTitle })).toBeNull());
  });
});

describe("folder picker (032)", () => {
  it("navigates to a folder in go mode (g l)", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreads("archive", emptyInbox);
    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox" });

    await screen.findByText(strings.shell.empty);
    await user.keyboard("gl");
    const dialog = await screen.findByRole("dialog", { name: strings.keyboard.folderPickerTitle });
    await user.click(within(dialog).getByRole("button", { name: "Archive" }));

    await waitFor(() => expect(navigation.path()).toBe("/folder/Archive"));
  });
});

describe("dialog focus trap (033, SPEC §15.8)", () => {
  it("keeps Tab and Shift+Tab inside the help dialog", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", emptyInbox);
    renderApp({ api, signedIn: true, path: "/inbox" });

    await screen.findByText(strings.shell.empty);
    await user.keyboard("?");
    const dialog = await screen.findByRole("dialog", { name: strings.keyboard.helpTitle });

    // Tab many times: focus never leaves the dialog (032 restored, but 033 traps).
    for (let i = 0; i < 6; i++) {
      await user.tab();
      expect(dialog.contains(document.activeElement)).toBe(true);
    }

    // Shift+Tab wraps backwards, still inside.
    await user.tab({ shift: true });
    expect(dialog.contains(document.activeElement)).toBe(true);
  });

  it("restores the previous focus when the picker closes", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreads("archive", emptyInbox);
    renderApp({ api, signedIn: true, path: "/inbox" });

    await screen.findByText(strings.shell.empty);
    // Focus a control we can prove focus returns to: the menu button.
    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    menu.focus();

    await user.keyboard("gl");
    const dialog = await screen.findByRole("dialog", { name: strings.keyboard.folderPickerTitle });
    expect(dialog.contains(document.activeElement)).toBe(true);

    // Esc closes the dialog through the dispatcher; the trap restores focus.
    await user.keyboard("{Escape}");
    await waitFor(() => expect(screen.queryByRole("dialog", { name: strings.keyboard.folderPickerTitle })).toBeNull());
    expect(document.activeElement).toBe(menu);
  });
});

describe("action toolbar aria-keyshortcuts (032)", () => {
  it("labels the action buttons with their shortcuts", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreadDetail("k1", detail("k1"));
    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    const archive = await screen.findByRole("button", { name: strings.actions.archive });
    expect(archive.getAttribute("aria-keyshortcuts")).toBe("e y");
    expect(archive.getAttribute("title")).toBe(`${strings.actions.archive} (e, y)`);

    const star = screen.getByRole("button", { name: strings.actions.star });
    expect(star.getAttribute("aria-keyshortcuts")).toBe("s");
  });
});
