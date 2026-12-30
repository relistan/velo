import { act, screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import type { SessionResponse, ThreadDetail, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { renderApp } from "../../testing/renderApp";
import { strings } from "../strings";
// The editor is loaded lazily in the app. Loading it with the file keeps that
// cost out of whichever test happens to run first, and out of its 1 s limit.
import "../../compose/tiptap";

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

  it("keeps the reply and says why when the original cannot be fetched (velo-uvd)", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox())
      .onThreadDetail("keythread", detail("keythread"))
      .onMessageHTMLError({ status: 502, code: "unavailable", message: "The mail server is not answering." });
    const user = userEvent.setup({ delay: null });

    signedIn(api, "/inbox/keythread");
    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));

    expect(await screen.findByText("The mail server is not answering.")).toBeTruthy();
    expect(screen.getByRole("region", { name: "Re: Hello there" })).toBeTruthy();
  });
});

describe("Reply-all and the user's own addresses", () => {
  async function replyAll(senderAddress: string): Promise<string> {
    const user = userEvent.setup({ delay: null });
    const base = detail("keythread");
    const api = new FakeApi()
      .onSession({ ...session, settings: { ...session.settings, senderAddress } })
      .onFolders(folders)
      .onThreads("inbox", inbox())
      .onThreadDetail("keythread", {
        ...base,
        messages: [
          {
            ...base.messages[0]!,
            cc: [
              { name: "Alias", addr: address("alias") },
              { name: "Cy", addr: address("cy") },
            ],
          },
        ],
      })
      .onMessageHTML(1, "<p>Original body</p>");

    signedIn(api, "/inbox/keythread");
    await user.click(await screen.findByRole("button", { name: strings.compose.replyAll }));

    const window = await screen.findByRole("region", { name: "Re: Hello there" });
    await waitFor(() => expect(window.textContent).toContain("Cy"));

    return window.textContent ?? "";
  }

  it("leaves out the sending address", async () => {
    expect(await replyAll(address("alias"))).not.toContain("Alias");
  });

  it("keeps another address when no sending address is set", async () => {
    expect(await replyAll("")).toContain("Alias");
  });
});

describe("Focus on starting a reply (SPEC §15.4)", () => {
  function conversationApi(): FakeApi {
    return new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox())
      .onThreadDetail("keythread", detail("keythread"))
      .onMessageHTML(1, "<p>Original body</p>");
  }

  // Opening focuses the heading; act only once that has happened.
  async function openConversation(api: FakeApi = conversationApi()): Promise<ReturnType<typeof signedIn>> {
    const app = signedIn(api, "/inbox/keythread");
    const heading = await screen.findByRole("heading", { level: 1, name: "Hello there" });
    await waitFor(() => expect(document.activeElement).toBe(heading));

    return app;
  }

  const body = (): Element | null => document.querySelector(".ProseMirror");

  // The caret sits in the empty typed line at the top, above the quote.
  async function expectCaretAtStartOfBody(): Promise<void> {
    await waitFor(() => {
      expect(body()).not.toBeNull();
      expect(document.activeElement).toBe(body());
      expect(document.getSelection()?.anchorNode).toBe(body()?.firstElementChild);
    });
  }

  it.each([strings.compose.reply, strings.compose.replyAll])("puts the caret in the body after %s", async (name) => {
    const user = userEvent.setup({ delay: null });
    await openConversation();

    await user.click(await screen.findByRole("button", { name }));

    await expectCaretAtStartOfBody();
    expect(body()?.innerHTML).toContain("Original body");
  });

  it.each(["r", "a"])("puts the caret in the body after the %s shortcut", async (key) => {
    const user = userEvent.setup({ delay: null });
    await openConversation();

    await user.keyboard(key);

    await expectCaretAtStartOfBody();
  });

  it.each(["button", "shortcut"])("puts focus in To after Forward by %s", async (how) => {
    const user = userEvent.setup({ delay: null });
    await openConversation();
    const button = await screen.findByRole("button", { name: strings.compose.forward });

    if (how === "button") {
      await user.click(button);
    } else {
      await user.keyboard("f");
    }

    await waitFor(() => expect(body()?.innerHTML).toContain("Original body"));
    const to = screen.getByRole("combobox", { name: strings.compose.to });
    expect(document.activeElement).toBe(to);
    expect((to as HTMLInputElement).value).toBe("");
  });

  it("waits on the window for the quote, then moves to the body", async () => {
    const user = userEvent.setup({ delay: null });
    const api = conversationApi().holdMessageHTML();
    await openConversation(api);

    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));

    const window = await screen.findByRole("region", { name: "Re: Hello there" });
    await waitFor(() => expect(body()).not.toBeNull());
    expect(document.activeElement).toBe(window);

    api.releaseMessageHTML();

    await expectCaretAtStartOfBody();
  });

  it("leaves focus where the user moved it while the quote was loading", async () => {
    const user = userEvent.setup({ delay: null });
    const api = conversationApi().holdMessageHTML();
    await openConversation(api);

    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));
    const subject = await screen.findByRole("textbox", { name: strings.compose.subject });
    await user.click(subject);
    api.releaseMessageHTML();

    await waitFor(() => expect(body()?.innerHTML).toContain("Original body"));
    expect(document.activeElement).toBe(subject);
  });

  it("still reaches the body when the quote cannot be fetched", async () => {
    const user = userEvent.setup({ delay: null });
    await openConversation(conversationApi().onMessageHTMLError({ status: 500, code: "internal", message: "no" }));

    await user.click(await screen.findByRole("button", { name: strings.compose.reply }));

    await expectCaretAtStartOfBody();
  });

  it("still reaches the body when the quote cannot be built", async () => {
    const user = userEvent.setup({ delay: null });
    vi.doMock("../../compose/quote", () => ({
      replyQuote: () => {
        throw new Error("unbuildable");
      },
    }));
    try {
      await openConversation(conversationApi());

      await user.click(await screen.findByRole("button", { name: strings.compose.reply }));

      await expectCaretAtStartOfBody();
    } finally {
      vi.doUnmock("../../compose/quote");
    }
  });

  it("keeps the reply focused when a cached open's fetch lands afterwards", async () => {
    const user = userEvent.setup({ delay: null });
    const api = conversationApi().onThreads("inbox", {
      total: 1,
      items: [{
        key: "keythread",
        subject: "Hello there",
        participants: [{ name: "Ann", addr: address("ann") }],
        messageCount: 1,
        snippet: "hi",
        date: "2024-03-04T13:00:00Z",
        folders: [{ id: 1, name: "INBOX", role: "inbox" }],
        unread: false,
        starred: false,
        hasAttachment: false,
      }],
    });
    const { clock } = signedIn(api);

    const row = (await screen.findByText("Hello there", { selector: ".row__subject-text" })).closest("tr")!;
    await user.hover(row);
    clock.advance(150);
    await waitFor(() => expect(api.threadCalls()).toHaveLength(1));

    api.holdThreadDetail();
    await user.click(row);
    const heading = await screen.findByRole("heading", { level: 1, name: "Hello there" });
    await waitFor(() => expect(document.activeElement).toBe(heading));
    await user.click(screen.getByRole("button", { name: strings.compose.reply }));
    await expectCaretAtStartOfBody();

    // A changed subject shows that the held answer has been handled.
    api.onThreadDetail("keythread", { ...detail("keythread"), subject: "Hello again" });
    // act flushes the effects the answer schedules, after the frame it lands in.
    await act(async () => {
      api.releaseThreadDetail();
      await new Promise((frame) => window.requestAnimationFrame(frame));
    });
    expect(screen.getByRole("heading", { level: 1, name: "Hello again" })).toBeTruthy();

    expect(document.activeElement).toBe(body());
  });

  it("does not take focus when an open draft is shown again", async () => {
    const user = userEvent.setup({ delay: null });
    const { navigation } = await openConversation();

    // The shortcut and a navigation reach the same states as the buttons without
    // two role queries over the whole app, which this test is not about.
    await user.keyboard("r");
    await expectCaretAtStartOfBody();

    act(() => navigation.backTo("/inbox"));
    await waitFor(() => expect(body()).toBeNull());
    act(() => navigation.backTo("/inbox/keythread"));

    const heading = await screen.findByRole("heading", { level: 1, name: "Hello there" });
    await waitFor(() => {
      expect(body()?.innerHTML).toContain("Original body");
      expect(document.activeElement).toBe(heading);
    });
    expect(screen.getByRole("region", { name: "Re: Hello there" }).contains(document.activeElement)).toBe(false);
  });
});
