import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { FakeConfirm } from "../../testing/FakeConfirm";
import { renderApp } from "../../testing/renderApp";
import { strings } from "../strings";

// The conversation action toolbar dispatches the expected §8.4 op/view/target
// (021, plan §5). Buttons are found by their accessible label.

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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 1 },
    { id: 2, name: "Archive", parentId: null, role: "archive", total: 0, unread: 0 },
    { id: 3, name: "Trash", parentId: null, role: "trash", total: 0, unread: 0 },
  ],
  delim: "/",
};

function detail(key: string, overrides: Partial<ThreadDetail> = {}): ThreadDetail {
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
        from: { name: "Ann", addr: "[REDACTED_EMAIL]" },
        to: [{ name: "Me", addr: "[REDACTED_EMAIL]" }],
        cc: [],
        replyTo: "",
        subject: "Hello there",
        snippet: "new",
        date: "2024-03-04T14:14:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
    ...overrides,
  };
}

const emptyInbox: ThreadsResponse = { total: 0, items: [] };

describe("ActionToolbar", () => {
  it("offers Mark unread and dispatches mark_unread", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreadDetail("k1", detail("k1"));

    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    const markUnread = await screen.findByRole("button", { name: strings.conversation.markUnread });
    await userEvent.click(markUnread);

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    expect(api.actionCalls()[0]).toMatchObject({ op: "mark_unread", threads: ["k1"], view: "inbox" });
  });

  it("returns to the list with the conversation marked unread", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", {
        total: 1,
        items: [
          {
            key: "k1",
            subject: "Hello there",
            participants: [{ name: "Ann", addr: "[REDACTED_EMAIL]" }],
            messageCount: 1,
            snippet: "new",
            date: "2024-03-04T14:14:00Z",
            folders: [{ id: 1, name: "INBOX", role: "inbox" }],
            unread: false,
            starred: false,
            hasAttachment: false,
          },
        ],
      })
      .onThreadDetail("k1", detail("k1"));

    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox" });

    const subject = await screen.findByText("Hello there", { selector: ".row__subject-text" });
    await userEvent.click(subject);
    await waitFor(() => expect(navigation.path()).toBe("/inbox/k1"));

    const markUnread = await screen.findByRole("button", { name: strings.conversation.markUnread });
    await userEvent.click(markUnread);

    await waitFor(() => expect(navigation.path()).toBe("/inbox"));
    const row = await screen.findByRole("row", { name: /Hello there/ });
    expect(row.getAttribute("data-unread")).toBe("true");
    expect(api.actionCalls()[0]).toMatchObject({ op: "mark_unread", threads: ["k1"], view: "inbox" });
  });

  it("does not offer Report spam in Inbox", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreadDetail("k1", detail("k1"));

    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    await screen.findByRole("button", { name: strings.actions.archive });
    expect(screen.queryByRole("button", { name: "Report spam" })).toBeNull();
  });

  it("keeps Not spam in the Spam view and dispatches not_spam", async () => {
    const spamFolders = {
      folders: [
        { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 0, unread: 0 },
        { id: 5, name: "Spam", parentId: null, role: "junk", total: 1, unread: 1 },
      ],
      delim: "/",
    };
    const api = new FakeApi()
      .onSession(session)
      .onFolders(spamFolders)
      .onThreads("spam", emptyInbox)
      .onThreadDetail("s1", detail("s1", { folders: [{ id: 5, name: "Spam", role: "junk" }] }));

    renderApp({ api, signedIn: true, path: "/spam/s1" });

    const notSpam = await screen.findByRole("button", { name: strings.actions.notSpamLabel });
    await userEvent.click(notSpam);

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    expect(api.actionCalls()[0]).toMatchObject({ op: "not_spam", threads: ["s1"], view: "spam" });
  });

  it("dispatches archive with the thread key and current view", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreadDetail("k1", detail("k1"));

    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    const archive = await screen.findByRole("button", { name: strings.actions.archive });
    await userEvent.click(archive);

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    expect(api.actionCalls()[0]).toMatchObject({ op: "archive", threads: ["k1"], view: "inbox" });
  });

  it("dispatches star for an unstarred conversation", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreadDetail("k1", detail("k1"));

    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    const star = await screen.findByRole("button", { name: strings.actions.star });
    await userEvent.click(star);

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    expect(api.actionCalls()[0]).toMatchObject({ op: "star", threads: ["k1"] });
  });

  it("offers delete-forever (with confirmation) in Trash, not the plain delete", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("trash", emptyInbox)
      .onThreadDetail("t1", detail("t1", { folders: [{ id: 3, name: "Trash", role: "trash" }] }));

    renderApp({ api, signedIn: true, path: "/trash/t1" });

    expect(await screen.findByRole("button", { name: strings.actions.deleteForever })).toBeTruthy();
    expect(screen.queryByRole("button", { name: strings.actions.delete })).toBeNull();
  });

  it("dispatches delete-forever once the injected confirmation is accepted", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("trash", emptyInbox)
      .onThreadDetail("t1", detail("t1", { folders: [{ id: 3, name: "Trash", role: "trash" }] }));
    const confirm = new FakeConfirm(true);

    renderApp({ api, signedIn: true, path: "/trash/t1", confirm });

    await userEvent.click(await screen.findByRole("button", { name: strings.actions.deleteForever }));

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    expect(api.actionCalls()[0]).toMatchObject({ op: "delete_forever", threads: ["t1"] });
    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
  });

  it("does not delete forever when the confirmation is dismissed", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("trash", emptyInbox)
      .onThreadDetail("t1", detail("t1", { folders: [{ id: 3, name: "Trash", role: "trash" }] }));
    const confirm = new FakeConfirm(false);

    renderApp({ api, signedIn: true, path: "/trash/t1", confirm });

    await userEvent.click(await screen.findByRole("button", { name: strings.actions.deleteForever }));

    expect(confirm.messages()).toEqual([strings.actions.confirmDelete]);
    expect(api.actionCalls()).toHaveLength(0);
  });
});

describe("ActionToolbar move-to and empty controls", () => {
  it("dispatches move with the chosen destination folder name", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", emptyInbox)
      .onThreadDetail("k1", detail("k1"));

    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    const select = await screen.findByRole("combobox", { name: strings.actions.moveTo });
    await userEvent.selectOptions(select, "Archive");

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    expect(api.actionCalls()[0]).toMatchObject({ op: "move", threads: ["k1"], view: "inbox", target: "Archive" });
  });

  it("offers Empty Trash in the Trash view and dispatches it for the whole view", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("trash", emptyInbox)
      .onThreadDetail("t1", detail("t1", { folders: [{ id: 3, name: "Trash", role: "trash" }] }));

    renderApp({ api, signedIn: true, path: "/trash/t1" });

    const empty = await screen.findByRole("button", { name: strings.actions.emptyTrash });
    await userEvent.click(empty);

    await waitFor(() => expect(api.actionCalls()).toHaveLength(1));
    // The empty action targets the whole view, not the open conversation.
    expect(api.actionCalls()[0]).toMatchObject({ op: "empty_trash", view: "trash" });
    expect(api.actionCalls()[0]?.threads).toBeUndefined();
  });
});
