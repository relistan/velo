import { act, screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { FakeViewport } from "../../testing/FakeViewport";
import { strings } from "../strings";
import type { SessionResponse, ThreadSummary, ThreadsResponse } from "../api/types";

// The shell render tests (014, plan §5). They assert by role and accessible name
// (TESTING §12.2, §6.2), never a DOM snapshot, and prove the session drives the
// list shape, the chrome is complete, and pagination navigates by URL.

// address builds a participant address distinct from the signed-in
// username, so "me" substitution (SPEC §15.3) is provable in the fixtures.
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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 12, unread: 12 },
    { id: 2, name: "Drafts", parentId: null, role: "drafts", total: 2, unread: 0 },
    { id: 3, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
    { id: 4, name: "Projects", parentId: null, role: null, total: 0, unread: 0 },
    { id: 5, name: "Projects/Velo", parentId: 4, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

function thread(key: string, subject: string, overrides: Partial<ThreadSummary> = {}): ThreadSummary {
  return {
    key,
    subject,
    participants: [{ name: "Ann Lee", addr: address("ann.lee") }],
    messageCount: 3,
    snippet: "the snippet",
    date: "2024-03-04T14:14:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    ...overrides,
  };
}

function inboxPage(items: ThreadSummary[], total = items.length): ThreadsResponse {
  return { total, items };
}

// signedInApp renders the shell directly via the bootstrap hint.
function signedInApp(api: FakeApi, options: { path?: string } = {}) {
  return renderApp({ api, signedIn: true, path: options.path ?? "/inbox" });
}

describe("Shell chrome", () => {
  it("shows the wordmark and the account name", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    signedInApp(api);

    expect(await screen.findByText(strings.appName)).toBeTruthy();
    expect(screen.getByText(session.user.username)).toBeTruthy();
  });

  it("shows a status light by the account that follows the backend connection", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    const { eventSource } = signedInApp(api);

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await waitFor(() => expect(eventSource.sources).toHaveLength(1));

    const connecting = screen.getByRole("img", { name: strings.shell.connection.connecting });
    expect(connecting.getAttribute("data-state")).toBe("connecting");

    eventSource.last()?.open();
    await waitFor(() =>
      expect(screen.getByRole("img", { name: strings.shell.connection.connected }).getAttribute("data-state")).toBe("connected"),
    );

    eventSource.last()?.fail();
    await waitFor(() =>
      expect(screen.getByRole("img", { name: strings.shell.connection.disconnected }).getAttribute("data-state")).toBe(
        "disconnected",
      ),
    );
  });

  it("lists the role views with Inbox unread and Drafts total counts", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    signedInApp(api);

    const nav = await screen.findByRole("navigation", { name: strings.shell.navLabel });
    const roleList = nav.querySelector("ul.nav__list") as HTMLElement;
    await waitFor(() =>
      expect(within(roleList).getByRole("link", { name: /Inbox/ }).textContent).toContain("12"),
    );

    expect(within(roleList).getByRole("link", { name: /Drafts/ }).textContent).toContain("2");
    expect(within(roleList).getByRole("link", { name: /Starred/ })).toBeTruthy();
    expect(within(roleList).getByRole("link", { name: /All Mail/ })).toBeTruthy();
  });

  it("nests the folder tree from parentId", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    // happy-dom is 1024 px wide, so the CSS applies the icon-rail media query and
    // hides the folder tree (033 B2). Model that band and expand the rail so the
    // tree becomes reachable, then assert the nesting.
    renderApp({ api, signedIn: true, path: "/inbox", viewport: new FakeViewport(false, true) });

    const nav = await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await user.click(screen.getByRole("button", { name: strings.shell.menuButton }));
    // The Folders section starts collapsed; open it and then the parent to
    // reach the nested child.
    await user.click(within(nav).getByRole("button", { name: strings.shell.foldersHeading }));
    await user.click(within(nav).getByRole("button", { name: strings.shell.expandFolder.replace("{folder}", "Projects") }));
    await waitFor(() => expect(within(nav).queryByRole("link", { name: /Velo/ })).not.toBeNull());
    const velo = within(nav).getByRole("link", { name: /Velo/ });
    // Velo is a child of Projects: its link sits inside the outer list item.
    expect(velo.closest("ul.nav__tree")?.parentElement?.closest("li")?.textContent).toContain("Projects");
  });

  it("sets the title through the injected seam and offers no dead controls", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    const { navigation } = signedInApp(api);

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await waitFor(() => expect(navigation.titleText()).toBe("Inbox (12) – Vélo"));

    // The menu button is always present; help lands with 032. 026 adds the
    // Compose launcher; 030 adds the search box; 031 adds the settings gear and
    // the account menu.
    expect(screen.getByRole("button", { name: strings.shell.menuButton })).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.compose.title })).toBeTruthy();
    expect(screen.getByRole("searchbox", { name: strings.search.label })).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.settings.title })).toBeTruthy();
    expect(screen.getByRole("button", { name: session.user.username })).toBeTruthy();
  });

  it("navigates to settings from the account menu and signs out", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    const { navigation } = signedInApp(api);

    await user.click(await screen.findByRole("button", { name: session.user.username }));
    const settingsItem = await screen.findByRole("menuitem", { name: strings.settings.title });
    await user.click(settingsItem);

    await waitFor(() => expect(navigation.path()).toBe("/settings/general"));

    // The account menu's Sign out calls signOut(false).
    await user.click(screen.getByRole("button", { name: session.user.username }));
    await user.click(await screen.findByRole("menuitem", { name: strings.settings.signOutHeading }));

    await waitFor(() => expect(api.calls.some((c) => c.kind === "signOut")).toBe(true));
  });

  it("toggles the navigation with the menu button", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    signedInApp(api);

    const nav = await screen.findByRole("navigation", { name: strings.shell.navLabel });
    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    expect(menu.getAttribute("aria-expanded")).toBe("true");

    await user.click(menu);

    // Collapsed: the nav is inert/hidden, so it leaves both the tab order and
    // the accessibility tree rather than leaving invisible links focusable
    // (033 B2). It is not removed from the DOM, only from reach.
    expect(menu.getAttribute("aria-expanded")).toBe("false");
    expect(nav.hasAttribute("inert")).toBe(true);
    expect(screen.queryByRole("navigation", { name: strings.shell.navLabel })).toBeNull();
  });

  it("shows a polite top-bar sync status that clears when sync finishes", async () => {
    // The stray footer text is gone; the first-sync indicator lives in the top
    // bar, names the folder and message counts, and disappears when done
    // (velo-r7h).
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    const { eventSource } = renderApp({ api, signedIn: true, path: "/inbox" });

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    await waitFor(() => expect(eventSource.sources).toHaveLength(1));
    expect(screen.queryByText(/Syncing/)).toBeNull();

    eventSource.last()?.push("sync", { phase: "syncing", folder: "Inbox", done: 120, total: 5400 });

    await waitFor(() => expect(screen.getByRole("status").textContent).toContain("Syncing Inbox: 120 of 5,400 messages"));
    expect(screen.getByRole("status").getAttribute("aria-live")).toBe("polite");

    eventSource.last()?.push("sync", { phase: "done", done: 5400, total: 5400 });
    await waitFor(() => expect(screen.queryByText(/Syncing/)).toBeNull());
  });
});

describe("Message list", () => {
  it("renders participant, subject, snippet, folder chip, attachment and a date", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads(
        "inbox",
        inboxPage([thread("k1", "Lunch Friday", { hasAttachment: true, participants: [{ name: "Ann Lee", addr: "ann@x.test" }] })]),
      );
    // A clock on the same day as the row so it renders the time, as Gmail does.
    const clock = new FakeClock(new Date("2024-03-04T15:30:00Z"));
    renderApp({ api, clock, signedIn: true, path: "/inbox" });

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    expect(within(table).getByText("Lunch Friday")).toBeTruthy();
    expect(within(table).getByText(/the snippet/)).toBeTruthy();
    expect(within(table).getByText("INBOX")).toBeTruthy();
    expect(within(table).getByLabelText(strings.shell.attachmentLabel)).toBeTruthy();
    expect(within(table).getByText("2:14 PM")).toBeTruthy();
    // The message count (3) is shown next to the participants.
    expect(table.textContent).toContain("Ann Lee 3");
  });

  it("substitutes \"me\" for the signed-in user's own address", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads(
        "inbox",
        inboxPage([
          thread("k1", "Lunch Friday", {
            participants: [
              { name: "Bo Chen", addr: address("bo.chen") },
              { name: "My Own Name", addr: session.user.username },
            ],
          }),
        ]),
      );
    signedInApp(api);

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    // The participant whose address is the user's own renders as "me"; the
    // other keeps its display name (SPEC §15.3, plan §1/§5).
    expect(table.textContent).toContain(`Bo Chen, ${strings.shell.me} 3`);
    expect(table.textContent).not.toContain("My Own Name");
  });

  it("reads the sending address as \"me\" too, once saved, without a reload", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onSettings(session.settings)
      .onFolders(folders)
      .onThreads(
        "inbox",
        inboxPage([
          thread("k1", "Lunch Friday", {
            participants: [
              { name: "Bo Chen", addr: address("bo.chen") },
              { name: "My Alias", addr: "Alias@Example.test" },
              { name: "My Own Name", addr: session.user.username },
            ],
          }),
        ]),
      );
    const user = userEvent.setup();
    const { navigation } = renderApp({ api, signedIn: true, path: "/inbox" });
    const before = await screen.findByRole("grid", { name: strings.shell.listLabel });
    expect(before.textContent).toContain(`Bo Chen, My Alias, ${strings.shell.me} 3`);

    act(() => navigation.push("/settings/accounts"));
    await user.type(await screen.findByLabelText(strings.settings.sendingAddressLabel), address("alias"));
    await user.click(screen.getByRole("button", { name: strings.settings.saveSendingAddress }));
    await screen.findByText(strings.settings.sendingAddressSaved);
    act(() => navigation.push("/inbox"));

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    await waitFor(() => expect(table.textContent).toContain(`Bo Chen, ${strings.shell.me} 3`));
  });

  it("leaves a thread without the user's own address unaffected", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([thread("k1", "Lunch Friday")]));
    signedInApp(api);

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    expect(table.textContent).toContain("Ann Lee 3");
    expect(table.textContent).not.toContain(strings.shell.me);
  });

  it("marks unread rows for assistive technology", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([thread("k1", "Unread one", { unread: true })]));
    signedInApp(api);

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    const row = within(table).getAllByRole("row")[0];
    expect(row?.getAttribute("data-unread")).toBe("true");
    expect(row?.textContent).toContain(strings.shell.unreadLabel);
  });

  it("places folder labels at the end of the row, capped at two plus a +N chip", async () => {
    const many = [
      { id: 1, name: "INBOX", role: "inbox" },
      { id: 2, name: "Projects", role: null },
      { id: 3, name: "Work", role: null },
      { id: 4, name: "Receipts", role: null },
      { id: 5, name: "Travel", role: null },
    ];
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([thread("k1", "Lunch Friday", { folders: many })]));
    signedInApp(api);

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    const subject = within(table).getByText("Lunch Friday");
    const chips = table.querySelector(".row__folders") as HTMLElement;
    // Labels trail the subject text, not precede it (051).
    expect(subject.compareDocumentPosition(chips) & Node.DOCUMENT_POSITION_FOLLOWING).toBeTruthy();
    // Two chips plus a +N overflow chip naming the remaining count and the full text.
    expect(chips.querySelectorAll(".row__folder:not(.row__folder--more)")).toHaveLength(2);
    const more = chips.querySelector(".row__folder--more") as HTMLElement;
    expect(more.textContent).toBe("+3");
    expect(more.getAttribute("title")).toBe(`${strings.shell.folderMarker}: Work, Receipts, Travel`);
  });

  it("renders message rows when conversation view is off", async () => {
    const off: SessionResponse = { ...session, settings: { ...session.settings, conversationView: false } };
    const api = new FakeApi()
      .onSession(off)
      .onFolders(folders)
      .onThreads("inbox", {
        total: 1,
        items: [
          {
            id: 7,
            threadKey: "k1",
            from: { name: "Bo Chen", addr: "bo@x.test" },
            subject: "Q3 plan",
            snippet: "attached",
            date: "2024-03-04T14:14:00Z",
            folder: { id: 1, name: "INBOX", role: "inbox" },
            unread: false,
            starred: false,
            hasAttachment: false,
          },
        ],
      });
    signedInApp(api);

    const table = await screen.findByRole("grid", { name: strings.shell.listLabel });
    expect(within(table).getByText("Bo Chen")).toBeTruthy();
    expect(within(table).getByText("Q3 plan")).toBeTruthy();
  });

  it("shows the empty state for an empty view", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    signedInApp(api);

    expect(await screen.findByText(strings.shell.empty)).toBeTruthy();
  });
});

describe("Pagination", () => {
  it("shows the range and disabled arrows at both ends", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([thread("k1", "one")], 2345));
    signedInApp(api);

    expect(await screen.findByText("1–50 of 2,345")).toBeTruthy();
    expect((screen.getByRole("button", { name: strings.shell.prevPage }) as HTMLButtonElement).disabled).toBe(true);
    expect((screen.getByRole("button", { name: strings.shell.nextPage }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("pushes /inbox/p2 and requests page 2 on next", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([thread("k1", "one")], 2345));
    const { navigation } = signedInApp(api);

    await screen.findByText("1–50 of 2,345");
    await user.click(screen.getByRole("button", { name: strings.shell.nextPage }));

    await waitFor(() => expect(navigation.path()).toBe("/inbox/p2"));
    const lastThreads = api.calls.filter((c) => c.kind === "threads").at(-1);
    expect(lastThreads?.kind === "threads" ? lastThreads.query.page : undefined).toBe(2);
    expect(lastThreads?.kind === "threads" ? lastThreads.query.size : undefined).toBe(50);
  });

  it("pushes /inbox on previous and requests page 1", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([thread("k1", "one")], 2345));
    const { navigation } = signedInApp(api, { path: "/inbox/p2" });

    // On page 2 both arrows are enabled; the request carries page=2.
    await waitFor(() => expect(navigation.titleText()).toBe("Inbox (12) – Vélo"));
    await waitFor(() => {
      const last = api.calls.filter((c) => c.kind === "threads").at(-1);
      expect(last?.kind === "threads" ? last.query.page : undefined).toBe(2);
    });

    await user.click(screen.getByRole("button", { name: strings.shell.prevPage }));

    await waitFor(() => expect(navigation.path()).toBe("/inbox"));
    const lastThreads = api.calls.filter((c) => c.kind === "threads").at(-1);
    expect(lastThreads?.kind === "threads" ? lastThreads.query.page : undefined).toBe(1);
    expect(lastThreads?.kind === "threads" ? lastThreads.query.size : undefined).toBe(50);
  });
  it("keeps a way back from a page past the end", async () => {
    // The server does not clamp past-end pages: total>0 but no items. The empty
    // state still renders the pagination, so ‹ gives a way back (plan §5).
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", inboxPage([], 2345));
    signedInApp(api, { path: "/inbox/p99" });

    expect(await screen.findByText(strings.shell.empty)).toBeTruthy();
    const prev = screen.getByRole("button", { name: strings.shell.prevPage }) as HTMLButtonElement;
    expect(prev.disabled).toBe(false);
    expect((screen.getByRole("button", { name: strings.shell.nextPage }) as HTMLButtonElement).disabled).toBe(true);
  });
});

describe("Shell lifecycle", () => {
  it("probes the session when the signedIn hint is set", async () => {
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    signedInApp(api);

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    expect(api.sessionCalls()).toBe(1);
  });

  it("transitions to the shell and requests the session after sign-in", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", inboxPage([]));
    // Start signed out; the sign-in form is the first synchronous frame.
    renderApp({ api, signedIn: false });

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), "ann@example.test");
    await user.type(screen.getByLabelText(strings.signIn.passwordLabel), "hunter2");
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    await screen.findByRole("navigation", { name: strings.shell.navLabel });
    expect(api.sessionCalls()).toBe(1);
  });

  it("collapses to sign-in when the probe is a 401", async () => {
    const api = new FakeApi();
    api.session = () => Promise.reject({ status: 401, code: "signed_out", message: "" });
    signedInApp(api);

    expect(await screen.findByLabelText(strings.signIn.usernameLabel)).toBeTruthy();
  });
});
