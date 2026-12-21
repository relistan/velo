import { fireEvent, screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import type { DetailMessage, SessionResponse, ThreadDetail } from "../api/types";
import { FakeApi } from "../../testing/FakeApi";
import { FakePrint } from "../../testing/FakePrint";
import { renderApp } from "../../testing/renderApp";
import { printHeaderId } from "../message/print";
import { strings } from "../strings";

// Printing one message from the conversation view (velo-92s): the per-message
// Print button, that it waits for the body frame, that pressing it prints through
// the injected seam with only that message marked for print, and that the header
// block put in the frame carries the right fields (and never a Bcc). Real paper is
// checked in the browser; here window.print is never touched.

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
  folders: [{ id: 1, name: "INBOX", parentId: null, role: "inbox", total: 1, unread: 1 }],
  delim: "/",
};

function message(id: number, overrides: Partial<DetailMessage> = {}): DetailMessage {
  return {
    id,
    from: { name: "Ann Lee", addr: address("ann") },
    to: [{ name: "Me", addr: address("me") }],
    cc: [],
    replyTo: "",
    subject: `Subject ${id}`,
    snippet: `snippet ${id}`,
    date: "2024-03-04T13:00:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: true,
    starred: false,
    hasAttachment: false,
    parts: [],
    ...overrides,
  };
}

function thread(messages: DetailMessage[]): ThreadDetail {
  return {
    key: "k1",
    subject: "Subject 1",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: true,
    starred: false,
    hasAttachment: false,
    messages,
  };
}

const threadRow = {
  key: "k1",
  subject: "Subject 1",
  participants: [{ name: "Ann Lee", addr: address("ann") }],
  messageCount: 3,
  snippet: "s",
  date: "2024-03-04T14:14:00Z",
  folders: [{ id: 1, name: "INBOX", role: "inbox" }],
  unread: true,
  starred: false,
  hasAttachment: false,
};

/**
 * open renders the app on the thread and, as a reader would, opens every older
 * message (opening a conversation marks it read, so only the newest starts
 * expanded). With `expandOlder` false the older messages stay folded.
 */
async function open(messages: DetailMessage[], print = new FakePrint(), expandOlder = true) {
  const api = new FakeApi()
    .onSession(session)
    .onFolders(folders)
    .onThreads("inbox", { total: 1, items: [threadRow] })
    .onThreadDetail("k1", thread(messages));

  const rendered = renderApp({ api, signedIn: true, path: "/inbox/k1", print });
  await screen.findByRole("group", { name: strings.conversation.replyActions });

  const user = userEvent.setup();
  if (expandOlder && messages.length > 1) {
    await user.click(await screen.findByRole("button", { name: /older message/ }));
    for (let toggle = document.querySelector("button.conversation-message__toggle"); toggle !== null; toggle = document.querySelector("button.conversation-message__toggle")) {
      await user.click(toggle);
    }
  }

  await waitFor(() => expect(document.querySelectorAll("iframe").length).toBe(expandOlder ? messages.length : 1));

  return { ...rendered, print };
}

function frames(): HTMLIFrameElement[] {
  return Array.from(document.querySelectorAll("iframe"));
}

function printButtons(): HTMLButtonElement[] {
  return screen.getAllByRole("button", { name: strings.conversation.print }) as HTMLButtonElement[];
}

/** stubFrameBody gives a frame the document a loaded body would have. */
function stubFrameBody(frame: HTMLIFrameElement, html: string): Document {
  const doc = new DOMParser().parseFromString(html, "text/html");
  Object.defineProperty(frame, "contentDocument", { configurable: true, get: () => doc });

  return doc;
}

const okBody = `<body data-velo-message="1"><p>The body</p></body>`;

/** loaded finishes loading one message's frame the way the browser would. */
function loaded(frame: HTMLIFrameElement, html = okBody): Document {
  const doc = stubFrameBody(frame, html);
  fireEvent.load(frame);

  return doc;
}

/** printingSections returns the messages marked for print right now. */
function printingSections(): HTMLElement[] {
  return Array.from(document.querySelectorAll<HTMLElement>(".conversation-message--printing"));
}

describe("printing one message (velo-92s)", () => {
  it("gives each expanded message a Print button and waits, disabled, for its body to load", async () => {
    await open([message(1), message(2)]);

    const buttons = printButtons();
    expect(buttons).toHaveLength(2);
    for (const button of buttons) {
      expect(button.disabled).toBe(true);
      expect(button.title).toBe(strings.conversation.printWaiting);
    }

    // Only the second body has loaded: only its button wakes.
    loaded(frames()[1]!);

    await waitFor(() => expect(printButtons()[1]!.disabled).toBe(false));
    expect(printButtons()[0]!.disabled).toBe(true);
    expect(printButtons()[1]!.title).toBe(strings.conversation.print);
  });

  it("keeps Print off a body the server could not render", async () => {
    await open([message(1)]);

    loaded(frames()[0]!, `<body data-velo-error="not-found"></body>`);

    await screen.findByRole("button", { name: strings.message.retry });
    expect(printButtons()[0]!.disabled).toBe(true);
  });

  it("offers no Print on a collapsed older message, and does once it is opened", async () => {
    const user = userEvent.setup();
    await open([message(1), message(2)], new FakePrint(), false);

    // The older message is one line: no body, no Print.
    expect(printButtons()).toHaveLength(1);

    await user.click(screen.getByRole("button", { name: /1 older message/ }));
    await user.click(document.querySelector("button.conversation-message__toggle")!);
    await waitFor(() => expect(printButtons()).toHaveLength(2));
  });

  it("prints through the injected seam, marking only the chosen message, then puts the page back", async () => {
    const user = userEvent.setup();
    const marked: string[][] = [];
    const print = new FakePrint().onPrint(() => {
      marked.push(printingSections().map((section) => section.querySelector("iframe")?.getAttribute("src") ?? ""));
    });
    await open([message(1), message(2), message(3)], print);
    for (const frame of frames()) {
      loaded(frame);
    }
    await waitFor(() => expect(printButtons().every((button) => !button.disabled)).toBe(true));

    // Three expanded messages; print the middle one.
    await user.click(printButtons()[1]!);

    await waitFor(() => expect(print.count()).toBe(1));
    expect(marked).toEqual([["/api/messages/2/html"]]);

    // The dialog closed: nothing stays marked, and the button is usable again.
    await waitFor(() => expect(printingSections()).toHaveLength(0));
    expect(printButtons()[1]!.disabled).toBe(false);
  });

  it("holds the message marked and the button off while the dialog is open", async () => {
    const user = userEvent.setup();
    const print = new FakePrint().hold();
    await open([message(1), message(2)], print);
    for (const frame of frames()) {
      loaded(frame);
    }
    await waitFor(() => expect(printButtons().every((button) => !button.disabled)).toBe(true));

    await user.click(printButtons()[0]!);
    await waitFor(() => expect(print.count()).toBe(1));

    expect(printingSections()).toHaveLength(1);
    expect(printButtons()[0]!.disabled).toBe(true);
    await user.click(printButtons()[0]!);
    expect(print.count()).toBe(1);

    print.finish();
    await waitFor(() => expect(printingSections()).toHaveLength(0));
    expect(printButtons()[0]!.disabled).toBe(false);
  });

  it("puts the header block, with no Bcc, at the top of the printed frame and removes it afterwards", async () => {
    const user = userEvent.setup();
    let printed = "";
    let doc: Document | null = null;
    const print = new FakePrint().onPrint(() => {
      printed = doc?.getElementById(printHeaderId)?.textContent ?? "";
    });
    // A message object that carries a Bcc (the wire type has none): it must not print.
    const withBcc = {
      ...message(1, {
        cc: [{ name: "Bob", addr: address("bob") }],
        subject: "Quarterly report",
        replyTo: "reply-to@example.test",
      }),
      bcc: [{ name: "Hidden", addr: address("hidden") }],
    } as DetailMessage;
    await open([withBcc], print);
    doc = loaded(frames()[0]!);
    await waitFor(() => expect(printButtons()[0]!.disabled).toBe(false));

    await user.click(printButtons()[0]!);

    await waitFor(() => expect(print.count()).toBe(1));
    expect(printed).toContain("Ann Lee <ann@example.test>");
    expect(printed).toContain("Me <me@example.test>");
    expect(printed).toContain("Bob <bob@example.test>");
    expect(printed).toContain("Quarterly report");
    expect(printed).toMatch(/Monday, March 4, 2024/);
    expect(printed).not.toMatch(/bcc/i);
    expect(printed).not.toContain("hidden@example.test");
    expect(printed).not.toContain("reply-to@example.test");

    await waitFor(() => expect(doc?.getElementById(printHeaderId)).toBeNull());
  });

  it("returns focus to the Print button once the dialog closes", async () => {
    const user = userEvent.setup();
    const print = new FakePrint()
      // A disabled button loses focus; the dialog taking focus does the same.
      .onPrint(() => (document.activeElement as HTMLElement | null)?.blur());
    await open([message(1)], print);
    loaded(frames()[0]!);
    await waitFor(() => expect(printButtons()[0]!.disabled).toBe(false));

    await user.click(printButtons()[0]!);

    await waitFor(() => expect(print.count()).toBe(1));
    await waitFor(() => expect(document.activeElement).toBe(printButtons()[0]));
  });

  it("returns focus to the Print button, and restores the page, when print fails to open", async () => {
    const user = userEvent.setup();
    const print = new FakePrint()
      .onPrint(() => (document.activeElement as HTMLElement | null)?.blur())
      .fail();
    await open([message(1)], print);
    const doc = loaded(frames()[0]!);
    await waitFor(() => expect(printButtons()[0]!.disabled).toBe(false));

    await user.click(printButtons()[0]!);

    await waitFor(() => expect(print.count()).toBe(1));
    await waitFor(() => expect(printingSections()).toHaveLength(0));
    expect(doc.getElementById(printHeaderId)).toBeNull();
    await waitFor(() => expect(document.activeElement).toBe(printButtons()[0]));
  });

  it("prints the message even when the page has no frame document to measure", async () => {
    // The frame's document is unreadable (e.g. the load event fired with nothing
    // behind it): printing still goes through rather than hanging.
    const user = userEvent.setup();
    const print = new FakePrint();
    await open([message(1)], print);
    fireEvent.load(frames()[0]!);
    await waitFor(() => expect(printButtons()[0]!.disabled).toBe(false));

    await user.click(printButtons()[0]!);

    await waitFor(() => expect(print.count()).toBe(1));
  });
});
