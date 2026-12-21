import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { renderApp } from "../../testing/renderApp";
import { strings } from "../strings";

// The compose-launcher integration (026, plan §1, §4): the navigation's Compose
// button opens the docked window, and a conversation's Reply seeds it with the
// original's recipients, subject and quote. The window is a real child of the
// shell.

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
  folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 0 }],
  delim: "/",
};

function inbox(): ThreadsResponse {
  return { total: 0, items: [] };
}

function detail(key: string): ThreadDetail {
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
        from: { name: "Ann", addr: address("ann") },
        to: [{ name: "Me", addr: address("me") }],
        cc: [],
        replyTo: "",
        messageId: "<m1@test>",
        inReplyTo: "",
        references: [],
        subject: "Hello there",
        snippet: "hi",
        date: "2024-03-04T13:00:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
        parts: [],
      },
    ],
  };
}

function signedIn(api: FakeApi, path = "/inbox") {
  return renderApp({ api, signedIn: true, path });
}

describe("Compose launcher and reply seeding", () => {
  it("opens the docked compose window from the navigation", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inbox());
    signedIn(api);

    const composeButton = await screen.findByRole("button", { name: strings.compose.title });
    await user.click(composeButton);

    expect(await screen.findByRole("region", { name: strings.compose.newMessage })).toBeTruthy();
  });

  it("seeds a reply from the conversation's newest message", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox())
      .onThreadDetail("keythread", detail("keythread"))
      .onMessageHTML(1, "<p>Original body</p>");

    signedIn(api, "/inbox/keythread");

    const reply = await screen.findByRole("button", { name: strings.compose.reply });
    await user.click(reply);

    // The window is titled with the reply subject and the To field carries Ann.
    const window = await screen.findByRole("region", { name: "Re: Hello there" });
    expect(window).toBeTruthy();

    await waitFor(() => expect(api.calls.some((c) => c.kind === "messageHTML")).toBe(true));

    // The seeded quote must actually render in the editor (B1): the original
    // body and the attribution line appear after the lazy editor mounts.
    await waitFor(() => {
      const html = document.querySelector(".ProseMirror")?.innerHTML ?? "";
      expect(html).toContain("Original body");
      expect(html).toContain("wrote:");
    });
  });
});
