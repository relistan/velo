import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { SessionResponse, ThreadDetail, ThreadSummary, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { renderApp } from "../../testing/renderApp";
import { strings } from "../strings";

// The conversation view render tests (018, plan §5): oldest-first rendering,
// only expanded bodies, folder chips, and view-aware opening/navigation.

function address(local: string): string {
  return `${local}@example.test`;
}

const session: SessionResponse = {
  user: { id: 42, username: address("me") },
  settings: {
    signature: "",
    senderName: "",
    conversationView: true,
    density: "default",
    pageSize: 50,
    undoSendSeconds: 5,
    images: "ask",
    theme: "system",
    shortcuts: true,
  },
  smtpCredentialsSet: false,
};

const folders = {
  folders: [
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 1 },
    { id: 6, name: "Spam", parentId: null, role: "junk", total: 1, unread: 1 },
  ],
  delim: "/",
};

function threadRow(key: string, subject: string, overrides: Partial<ThreadSummary> = {}): ThreadSummary {
  return {
    key,
    subject,
    participants: [{ name: "Ann", addr: address("ann") }],
    messageCount: 1,
    snippet: "s",
    date: "2024-03-04T14:14:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: true,
    starred: false,
    hasAttachment: false,
    ...overrides,
  };
}

function inbox(items: ThreadSummary[]): ThreadsResponse {
  return { total: items.length, items };
}

function detail(key: string, overrides: Partial<ThreadDetail> = {}): ThreadDetail {
  return {
    key,
    subject: "Hello there",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: true,
    starred: false,
    hasAttachment: false,
    messages: [
      {
        id: 1,
        from: { name: "Ann", addr: address("ann") },
        to: [{ name: "Me", addr: address("me") }],
        cc: [],
        replyTo: "",
        subject: "Hello there",
        snippet: "old",
        date: "2024-03-04T13:00:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
      {
        id: 2,
        from: { name: "Me", addr: address("me") },
        to: [{ name: "Ann", addr: address("ann") }],
        cc: [],
        replyTo: "",
        subject: "Re: Hello there",
        snippet: "new",
        date: "2024-03-04T14:14:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: true,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
    ...overrides,
  };
}

describe("ConversationView", () => {
  it("opens from a row click, keeps the view in the route, and Back returns to the list", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"));

    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox" });

    const row = await screen.findByText("Hello there");
    await userEvent.click(row);

    await waitFor(() => expect(navigation.path()).toBe("/inbox/k1"));
    expect((await screen.findAllByText("Hello there")).length).toBeGreaterThan(0);

    // Only the newest and unread message bodies load; the older read one folds.
    await waitFor(() => expect(screen.getByRole("separator").textContent).toContain("1 older message"));

    const back = screen.getByRole("button", { name: strings.conversation.back });
    await userEvent.click(back);
    await waitFor(() => expect(navigation.path()).toBe("/inbox"));
  });

  it("requests the detail with the current spam view and renders its messages", async () => {
    const spamDetail = detail("s1", { folders: [{ id: 6, name: "Spam", role: "junk" }] });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("spam", inbox([]))
      .onThreadDetail("s1", spamDetail);

    renderApp({ api, signedIn: true, path: "/spam/s1" });

    await waitFor(() =>
      expect(api.threadCalls()).toEqual([{ key: "s1", query: { view: "spam" } }]),
    );
    const article = await screen.findByLabelText("Hello there");
    expect(article.textContent).toContain("Spam");
  });

  it("shows a detail 404 as an error state", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreadDetailError({ status: 404, code: "not_found", message: "That conversation does not exist." });

    renderApp({ api, signedIn: true, path: "/inbox/missing" });

    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("does not exist"));
  });
});
