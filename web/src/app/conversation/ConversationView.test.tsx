import { act, screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { SessionResponse, ThreadDetail, ThreadSummary, ThreadsResponse } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { spinnerDelayMs } from "../loading/useDelayedFlag";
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

function withReplies(unread: boolean): ThreadDetail {
  const base = detail("k1", { unread });
  const reply = base.messages[1] as ThreadDetail["messages"][number];
  return { ...base, messages: [...base.messages, { ...reply, id: 3, unread }, { ...reply, id: 4, unread }] };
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
    await waitFor(() => expect(screen.getByRole("button", { name: strings.conversation.markUnread })).toBeTruthy());
    expect(screen.queryByRole("button", { name: strings.actions.markRead })).toBeNull();
    expect(screen.getByRole("toolbar", { name: strings.actions.toolbarLabel }).parentElement?.className).toContain(
      "conversation__toolbar",
    );
    await waitFor(() =>
      expect(api.actionCalls()).toContainEqual(expect.objectContaining({ op: "mark_read", threads: ["k1"] })),
    );

    // Only the newest and unread message bodies load; the older read one folds.
    await waitFor(() => expect(screen.getByRole("button", { name: "1 older message" })).toBeTruthy());

    // Expanding the run shows the older message's collapsed row, and expanding
    // that row mounts its body in place.
    const expandRun = screen.getByRole("button", { name: "1 older message" });
    await userEvent.click(expandRun);
    expect(expandRun.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByText("old")).toBeTruthy();
    expect(screen.queryByRole("button", { name: /^Ann/ })).toBeTruthy();

    const olderRow = screen.getByRole("button", { name: /^Ann/ });
    await userEvent.click(olderRow);
    await waitFor(() => expect(screen.getAllByTitle(strings.message.iframeTitle)).toHaveLength(2));

    const back = screen.getByRole("button", { name: strings.conversation.back });
    await userEvent.click(back);
    await waitFor(() => expect(navigation.path()).toBe("/inbox"));
  });

  it("keeps mail that arrived while open expanded once a re-read reports it read", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([]))
      .onThreadDetail("k1", detail("k1"));

    const { eventSource } = renderApp({ api, signedIn: true, path: "/inbox/k1" });
    await waitFor(() => expect(screen.getAllByTitle(strings.message.iframeTitle)).toHaveLength(1));

    for (const unread of [true, false]) {
      api.onThreadDetail("k1", withReplies(unread));
      await act(async () => {
        eventSource.last()?.push("changed", { threads: ["k1"], folders: [1] });
      });
      await waitFor(() => expect(screen.getAllByTitle(strings.message.iframeTitle)).toHaveLength(3));
    }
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

  it("offers the original message download on an expanded message without attachments", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"));

    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    // Only the newest message (id 2, no parts) is expanded; the older one is collapsed.
    const download = (await screen.findByText(strings.message.downloadMessage)) as HTMLAnchorElement;
    expect(download.getAttribute("href")).toBe("/api/messages/2/raw?download=1");
    expect(download.hasAttribute("download")).toBe(true);

    const original = screen.getByText(strings.message.showOriginal) as HTMLAnchorElement;
    expect(original.getAttribute("href")).toBe("/api/messages/2/raw");
    expect(screen.queryByText(strings.message.attachmentsHeading)).toBeNull();
  });

  it("shows a detail 404 as an error state", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreadDetailError({ status: 404, code: "not_found", message: "That conversation does not exist." });

    renderApp({ api, signedIn: true, path: "/inbox/missing" });

    await waitFor(() => expect(screen.getByRole("alert").textContent).toContain("does not exist"));
  });

  it("keeps the article and message frames mounted when a changed hint refetches the thread (velo-0l0)", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"));

    const { eventSource } = renderApp({ api, signedIn: true, path: "/inbox/k1" });

    // The loading view is also an article, so wait for the ready one (its frame) first.
    await waitFor(() => expect(document.querySelector("iframe")).not.toBeNull());
    const article = screen.getByRole("article");
    const frame = document.querySelector("iframe");
    const before = api.threadCalls().length;

    // The reader has scrolled; a background hint must not rebuild the page.
    eventSource.last()?.push("changed", { threads: ["k1"], folders: [] });
    await waitFor(() => expect(api.threadCalls().length).toBe(before + 1));

    expect(screen.getByRole("article")).toBe(article);
    expect(document.querySelector("iframe")).toBe(frame);
  });

  it("keeps the article and message frames mounted when the background refetch fails (velo-0l0)", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"));

    const { eventSource } = renderApp({ api, signedIn: true, path: "/inbox/k1" });

    // The loading view is also an article, so wait for the ready one (its frame) first.
    await waitFor(() => expect(document.querySelector("iframe")).not.toBeNull());
    const article = screen.getByRole("article");
    const frame = document.querySelector("iframe");
    const before = api.threadCalls().length;

    api.onThreadDetailError({ status: 503, code: "unavailable", message: "try later" });
    eventSource.last()?.push("changed", { threads: ["k1"], folders: [] });
    await waitFor(() => expect(api.threadCalls().length).toBe(before + 1));
    await screen.findByText(strings.conversation.refreshFailed);

    expect(screen.getByRole("article")).toBe(article);
    expect(document.querySelector("iframe")).toBe(frame);
    expect(screen.queryByText(strings.conversation.error)).toBeNull();
  });

  it("expands older messages as a native button and resets the state on navigation", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there"), threadRow("k2", "Another thread")]))
      .onThreadDetail("k1", detail("k1"))
      .onThreadDetail("k2", detail("k2", { subject: "Another thread" }));

    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox" });

    await userEvent.click(await screen.findByText("Hello there"));
    await waitFor(() => expect(navigation.path()).toBe("/inbox/k1"));

    const expandRun = await screen.findByRole("button", { name: "1 older message" });
    expect(expandRun.tagName).toBe("BUTTON");
    await userEvent.click(expandRun);
    await waitFor(() => expect(expandRun.getAttribute("aria-expanded")).toBe("true"));
    expect(screen.getByText("old")).toBeTruthy();

    await userEvent.click(screen.getByRole("button", { name: strings.conversation.back }));
    const other = await screen.findByText("Another thread");
    await userEvent.click(other);
    await waitFor(() => expect(navigation.path()).toBe("/inbox/k2"));

    await waitFor(() => {
      const run = screen.getByRole("button", { name: "1 older message" });
      expect(run.getAttribute("aria-expanded")).toBe("false");
    });
  });
});

describe("ConversationView \"me\" labels", () => {
  function open(senderAddress: string): void {
    const base = detail("k1");
    const newest = base.messages[1]!;
    const api = new FakeApi()
      .onSession({ ...session, settings: { ...session.settings, senderAddress } })
      .onFolders(folders)
      .onThreads("inbox", inbox([]))
      .onThreadDetail("k1", {
        ...base,
        messages: [
          {
            ...newest,
            to: [
              { name: "Alias Name", addr: "Alias@Example.test" },
              { name: "Ann", addr: address("ann") },
              { name: "Me", addr: address("me") },
            ],
          },
        ],
      });

    renderApp({ api, signedIn: true, path: "/inbox/k1" });
  }

  async function toLine(): Promise<string> {
    await waitFor(() => expect(document.querySelector(".conversation-message__to")).not.toBeNull());

    return document.querySelector(".conversation-message__to")!.textContent ?? "";
  }

  it("labels only the sign-in username \"me\" without a sending address", async () => {
    open("");

    expect(await toLine()).toBe(`${strings.conversation.to} Alias Name, Ann, ${strings.shell.me}`);
  });

  it("labels the sending address \"me\" as well, once", async () => {
    open(address("alias"));

    expect(await toLine()).toBe(`${strings.conversation.to} ${strings.shell.me}, Ann`);
  });
});

// The loading and failure states of an opened conversation (velo-3xm): the
// header paints at once from the list row, the spinner appears only after the
// injected clock passes the delay, and a failed load offers a retry.
// The reply bar is pinned to the bottom of the reading pane by CSS (velo-dvf);
// vitest has no layout engine, so these pin the structure the CSS relies on and
// the actions it dispatches. The sticky behaviour itself is checked in a browser.
describe("ConversationView reply bar (velo-dvf)", () => {
  function readyApi(): FakeApi {
    return new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"));
  }

  function subjectValue(): string {
    return (screen.getByLabelText(strings.compose.subject) as HTMLInputElement).value;
  }

  it("renders a labelled group of three buttons after the last message and before the inline reply", async () => {
    renderApp({ api: readyApi(), signedIn: true, path: "/inbox/k1" });

    const bar = await screen.findByRole("group", { name: strings.conversation.replyActions });
    expect(bar.classList.contains("conversation__reply")).toBe(true);
    expect(Array.from(bar.querySelectorAll("button")).map((b) => b.textContent)).toEqual([
      strings.compose.reply,
      strings.compose.replyAll,
      strings.compose.forward,
    ]);

    // The bar lives in the thread wrapper right after the messages: its sticky
    // containing block ends before the inline editor, so it never covers it.
    const thread = bar.parentElement;
    expect(thread?.className).toBe("conversation__thread");
    expect(bar.previousElementSibling?.className).toBe("conversation__messages");
    expect(thread?.nextElementSibling).toBeNull();

    // The reply buttons come after the toolbar in focus order.
    const toolbar = screen.getByRole("toolbar", { name: strings.actions.toolbarLabel });
    expect(toolbar.compareDocumentPosition(bar) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
  });

  it.each([
    ["reply", strings.compose.reply, "Re: Hello there"],
    ["reply all", strings.compose.replyAll, "Re: Hello there"],
    ["forward", strings.compose.forward, "Fwd: Re: Hello there"],
  ])("%s acts on the newest message", async (_name, label, subject) => {
    const user = userEvent.setup({ delay: null });
    renderApp({ api: readyApi(), signedIn: true, path: "/inbox/k1" });

    await user.click(await screen.findByRole("button", { name: label }));

    await waitFor(() => expect(subjectValue()).toBe(subject));
  });

  it("opens the inline editor after the thread wrapper, outside the bar's sticky containing block", async () => {
    const user = userEvent.setup({ delay: null });
    renderApp({ api: readyApi(), signedIn: true, path: "/inbox/k1" });

    const bar = await screen.findByRole("group", { name: strings.conversation.replyActions });
    await user.click(screen.getByRole("button", { name: strings.compose.reply }));

    await waitFor(() => expect(document.querySelector(".conversation__inline-compose")).toBeTruthy());
    const inline = document.querySelector(".conversation__inline-compose");
    expect(inline?.previousElementSibling).toBe(bar.parentElement);
    expect(bar.isConnected).toBe(true);
  });

  it("keeps the r shortcut on the same message as the button", async () => {
    const user = userEvent.setup({ delay: null });
    renderApp({ api: readyApi(), signedIn: true, path: "/inbox/k1" });

    await screen.findByRole("group", { name: strings.conversation.replyActions });
    await user.keyboard("r");

    await waitFor(() => expect(subjectValue()).toBe("Re: Hello there"));
  });

  it("is absent while the conversation loads", async () => {
    const clock = new FakeClock();
    const api = readyApi().holdThreadDetail();
    renderApp({ api, clock, signedIn: true, path: "/inbox/k1" });
    await waitFor(() => expect(api.threadCalls()).toHaveLength(1));
    act(() => clock.advance(spinnerDelayMs));
    expect(screen.getByText(strings.conversation.loading)).toBeTruthy();
    expect(document.querySelector(".conversation__reply")).toBeNull();

    api.releaseThreadDetail();
    await screen.findByRole("group", { name: strings.conversation.replyActions });
  });

  it("is absent on a failed load", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreadDetailError({ status: 500, code: "internal", message: "Server hiccup." });
    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    await screen.findByRole("alert");
    expect(document.querySelector(".conversation__reply")).toBeNull();
  });

  it("renders no empty bar for a conversation without messages", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1", { messages: [] }));
    renderApp({ api, signedIn: true, path: "/inbox/k1" });

    await screen.findByRole("heading", { level: 1, name: "Hello there" });
    expect(document.querySelector(".conversation__reply")).toBeNull();
  });
});

describe("ConversationView loading", () => {
  function loadingApi(): FakeApi {
    return new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"))
      .holdThreadDetail();
  }

  async function openFromList(clock: FakeClock, api: FakeApi): Promise<void> {
    renderApp({ api, clock, signedIn: true, path: "/inbox" });
    await userEvent.click(await screen.findByText("Hello there"));
    await waitFor(() => expect(api.threadCalls()).toHaveLength(1));
  }

  it("shows the list subject at once and no spinner for a load inside the delay", async () => {
    const clock = new FakeClock();
    const api = loadingApi();
    await openFromList(clock, api);

    const heading = screen.getByRole("heading", { level: 1 });
    expect(heading.textContent).toBe("Hello there");
    expect(screen.getByRole("button", { name: strings.conversation.back })).toBeTruthy();
    expect(screen.queryByText(strings.conversation.loading)).toBeNull();

    act(() => clock.advance(spinnerDelayMs - 1));
    expect(screen.queryByText(strings.conversation.loading)).toBeNull();

    api.releaseThreadDetail();
    await screen.findByRole("button", { name: "1 older message" });

    act(() => clock.advance(spinnerDelayMs * 5));
    expect(screen.queryByText(strings.conversation.loading)).toBeNull();
  });

  it("shows a spinner once the delay passes and replaces it with the content", async () => {
    const clock = new FakeClock();
    const api = loadingApi();
    await openFromList(clock, api);

    act(() => clock.advance(spinnerDelayMs));
    const spinner = screen.getByText(strings.conversation.loading);
    expect(spinner.closest("[role=status]")).not.toBeNull();
    expect(screen.getByRole("article").getAttribute("aria-busy")).toBe("true");
    expect(screen.getByRole("heading", { level: 1 }).textContent).toBe("Hello there");

    api.releaseThreadDetail();
    await screen.findByRole("button", { name: "1 older message" });

    expect(screen.queryByText(strings.conversation.loading)).toBeNull();
    expect(screen.getByRole("article").getAttribute("aria-busy")).toBeNull();
  });

  it("shows the error with a retry that loads the conversation instead of spinning forever", async () => {
    const clock = new FakeClock();
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there")]))
      .onThreadDetail("k1", detail("k1"))
      .onThreadDetailError({ status: 500, code: "internal", message: "Server hiccup." });

    renderApp({ api, clock, signedIn: true, path: "/inbox" });
    await userEvent.click(await screen.findByText("Hello there"));

    const alert = await screen.findByRole("alert");
    expect(alert.textContent).toContain("Server hiccup.");
    expect(screen.queryByText(strings.conversation.loading)).toBeNull();

    api.onThreadDetailError(null);
    await userEvent.click(screen.getByRole("button", { name: strings.conversation.retry }));

    await screen.findByRole("button", { name: "1 older message" });
    expect(screen.queryByRole("alert")).toBeNull();
    expect(api.threadCalls()).toHaveLength(2);
  });

  it("falls back to no heading when the subject is unknown (direct link)", async () => {
    const clock = new FakeClock();
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreadDetail("k9", detail("k9"))
      .holdThreadDetail();

    renderApp({ api, clock, signedIn: true, path: "/inbox/k9" });
    await waitFor(() => expect(api.threadCalls()).toHaveLength(1));

    expect(screen.queryByRole("heading", { level: 1 })).toBeNull();
    expect(screen.getByRole("article").getAttribute("aria-label")).toBe(strings.conversation.loading);

    act(() => clock.advance(spinnerDelayMs));
    expect(screen.getByText(strings.conversation.loading).closest("[role=status]")).not.toBeNull();

    api.releaseThreadDetail();
    await screen.findByRole("heading", { level: 1, name: "Hello there" });
  });
});

describe("ConversationView unread on open (velo-yiu)", () => {
  type Message = ThreadDetail["messages"][number];

  // Oldest first, one entry per message: true for unread. Ids count up from `first`.
  function mail(key: string, unread: boolean[], first = 1): ThreadDetail {
    const template = detail(key).messages[0]!;
    const messages: Message[] = unread.map((flag, index) => ({ ...template, id: first + index, unread: flag }));

    return detail(key, { unread: unread.includes(true), messages });
  }

  const mixed = [false, true, false, true];
  const mixedShape = ["1 older message", "open 2", "1 older message", "open 4"];
  const otherShape = ["1 older message", "open 12", "1 older message", "open 14"];

  function readyApi(): FakeApi {
    return new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inbox([threadRow("k1", "Hello there"), threadRow("k2", "Another thread")]))
      .onThreadDetail("k1", mail("k1", mixed))
      .onThreadDetail("k2", { ...mail("k2", mixed, 11), subject: "Another thread" });
  }

  function shape(): string[] {
    return Array.from(document.querySelectorAll(".conversation__messages > *")).map((el) => {
      const src = el.querySelector("iframe")?.getAttribute("src");
      return src == null ? (el.textContent ?? "") : `open ${src.split("/")[3]}`;
    });
  }

  async function markedRead(api: FakeApi, key = "k1"): Promise<void> {
    await waitFor(() => {
      expect(api.actionCalls()).toContainEqual(expect.objectContaining({ op: "mark_read", threads: [key] }));
      expect(document.querySelector(".conversation-message")).not.toBeNull();
      expect(document.querySelector('[data-unread="true"]')).toBeNull();
    });
  }

  async function back(): Promise<void> {
    await userEvent.click(screen.getByRole("button", { name: strings.conversation.back }));
  }

  it("keeps unread messages expanded once opening marks them read, and folds them on the next visit", async () => {
    const api = readyApi();
    renderApp({ api, signedIn: true, path: "/inbox" });

    await userEvent.click(await screen.findByText("Hello there"));
    await markedRead(api);
    expect(shape()).toEqual(mixedShape);

    await back();
    await userEvent.click(await screen.findByText("Hello there"));
    await waitFor(() => expect(shape()).toEqual(["3 older messages", "open 4"]));
  });

  it("keeps what a prefetched copy showed unread when the open reads it as read", async () => {
    const clock = new FakeClock();
    const api = readyApi();
    renderApp({ api, clock, signedIn: true, path: "/inbox" });

    const row = await screen.findByText("Hello there");
    await userEvent.hover(row);
    act(() => clock.advance(150));
    await waitFor(() => expect(api.threadCalls()).toHaveLength(1));

    api.onThreadDetail("k1", mail("k1", [false, false, false, false, true])).holdThreadDetail();
    await userEvent.click(row);
    await waitFor(() => expect(shape()).toEqual(mixedShape));

    api.releaseThreadDetail();
    await markedRead(api);
    expect(shape()).toEqual(["1 older message", "open 2", "1 older message", "open 4", "open 5"]);
  });

  it("folds them again after stepping to another conversation and back", async () => {
    const api = readyApi();
    renderApp({ api, signedIn: true, path: "/inbox" });
    const user = userEvent.setup();

    await user.click(await screen.findByText("Hello there"));
    await markedRead(api);

    // The neighbour is still loading when the reader steps back.
    api.holdThreadDetail();
    await user.keyboard("j");
    await waitFor(() => expect(screen.queryByRole("group", { name: strings.conversation.replyActions })).toBeNull());
    await user.keyboard("k");
    await waitFor(() => expect(shape()).toEqual(["3 older messages", "open 4"]));

    // Once both are cached, one ready conversation replaces the other directly.
    api.releaseThreadDetail();
    await user.keyboard("j");
    await markedRead(api, "k2");
    expect(shape()).toEqual(otherShape);
    await user.keyboard("k");
    await waitFor(() => expect(shape()).toEqual(["3 older messages", "open 4"]));
    await user.keyboard("j");
    await waitFor(() => expect(shape()).toEqual(["3 older messages", "open 14"]));
  });

  it("keeps them expanded when a merge renames the conversation while it is open", async () => {
    const api = readyApi();
    const { eventSource, navigation } = renderApp({ api, signedIn: true, path: "/inbox/k1" });
    await markedRead(api);

    api.onThreadDetail("k1", mail("k9", [false, false, false, false]));
    await act(async () => {
      eventSource.last()?.push("changed", { threads: ["k1"], folders: [1] });
    });
    await waitFor(() => expect(navigation.path()).toBe("/inbox/k9"));

    expect(shape()).toEqual(mixedShape);
  });

  it("keeps a message marked unread elsewhere open once it is read again", async () => {
    const api = readyApi().onThreadDetail("k1", mail("k1", [false, false, true]));
    const { eventSource } = renderApp({ api, signedIn: true, path: "/inbox/k1" });
    await markedRead(api);
    expect(shape()).toEqual(["2 older messages", "open 3"]);

    for (const unread of [true, false]) {
      api.onThreadDetail("k1", mail("k1", [false, unread, false]));
      await act(async () => {
        eventSource.last()?.push("changed", { threads: ["k1"], folders: [1] });
      });
      await waitFor(() => expect(shape()).toEqual(["1 older message", "open 2", "open 3"]));
    }
  });

  it("steps n and p through the messages that were unread", async () => {
    const api = readyApi();
    renderApp({ api, signedIn: true, path: "/inbox/k1" });
    const user = userEvent.setup();
    await markedRead(api);

    const focused = (): string | null | undefined => document.activeElement?.querySelector("iframe")?.getAttribute("src");
    await user.keyboard("n");
    await waitFor(() => expect(focused()).toBe("/api/messages/2/html"));
    await user.keyboard("n");
    await waitFor(() => expect(focused()).toBe("/api/messages/4/html"));
    await user.keyboard("p");
    await waitFor(() => expect(focused()).toBe("/api/messages/2/html"));
  });
});
