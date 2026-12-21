import { screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { strings } from "../strings";
import type { SessionResponse, ThreadSummary, ThreadsResponse } from "../api/types";

// The search bar and advanced form (030, SPEC §11.2/§11.3). Queried by role and
// accessible name, every test drives its own FakeApi/FakeNavigation: the field
// pushes `/search/…`, submits nothing when blank, mirrors the route's query, and
// the form builds Gmail syntax into it (P5).

const session: SessionResponse = {
  user: { id: 42, username: "me@example.test" },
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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 3, unread: 2 },
    { id: 2, name: "Projects/Velo", parentId: null, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

function result(key: string, subject: string): ThreadSummary {
  return {
    key,
    subject,
    participants: [{ name: "Ann", addr: "ann@example.test" }],
    messageCount: 1,
    snippet: "s",
    date: "2024-03-04T14:14:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
  };
}

function searchPage(items: ThreadSummary[], searching: boolean, query: string): ThreadsResponse {
  return { total: items.length, items, searching, query };
}

function signedIn(api: FakeApi, path = "/inbox") {
  return renderApp({ api, signedIn: true, path, clock: new FakeClock(new Date("2024-03-04T14:14:00Z")) });
}

describe("Search bar", () => {
  it("submits the trimmed query as a search route and requests view=search&q=", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", { total: 0, items: [] })
      .onThreads("search:quokka", searchPage([result("k1", "Quokka report")], false, "quokka"));
    const { navigation } = signedIn(api);

    const box = await screen.findByRole("searchbox", { name: strings.search.label });
    await user.type(box, "  quokka  ");
    await user.keyboard("{Enter}");

    await waitFor(() => expect(navigation.path()).toBe("/search/quokka"));
    const lastSearch = api.calls.filter((c) => c.kind === "threads" && c.query.view === "search").at(-1);
    expect(lastSearch?.kind === "threads" ? lastSearch.query.q : undefined).toBe("quokka");
    // The results appear in the same list component (chips, rows, empty state).
    expect(await screen.findByText("Quokka report")).toBeTruthy();
  });

  it("does not navigate for a blank or whitespace-only submit", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    const { navigation } = signedIn(api);

    const box = await screen.findByRole("searchbox", { name: strings.search.label });
    await user.type(box, "   ");
    await user.keyboard("{Enter}");

    // The path never left the inbox and no search request was sent.
    expect(navigation.path()).toBe("/inbox");
    expect(api.calls.filter((c) => c.kind === "threads" && c.query.view === "search")).toHaveLength(0);
  });

  it("shows the route's query in the field on a search route", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("search:has:attachment", searchPage([], false, "has:attachment"));
    signedIn(api, "/search/has%3Aattachment");

    const box = await screen.findByRole("searchbox", { name: strings.search.label });
    expect((box as HTMLInputElement).value).toBe("has:attachment");
  });

  it("follows the route after navigation, so Back shows the active query and leaving search clears it", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", { total: 0, items: [] })
      .onThreads("search:quokka", searchPage([], false, "quokka"));
    const { navigation } = signedIn(api, "/inbox");

    const box = (await screen.findByRole("searchbox", { name: strings.search.label })) as HTMLInputElement;
    expect(box.value).toBe("");
    // The store subscribes to navigation on start; wait for the first inbox
    // load before driving Back so the subscription is in place.
    await waitFor(() => expect(api.calls.some((c) => c.kind === "threads")).toBe(true));

    // Type without submitting: an unsent edit on the inbox route.
    await user.type(box, "wombat");
    expect(box.value).toBe("wombat");

    // A navigation wins: the unsent edit does not shadow the new route's query.
    navigation.backTo("/search/quokka");
    await waitFor(() => expect(box.value).toBe("quokka"));

    // Leaving search clears the field rather than keeping a search term.
    navigation.backTo("/inbox");
    await waitFor(() => expect(box.value).toBe(""));
  });

  it("expands the advanced form from a labelled toggle with aria-expanded", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    signedIn(api);

    const toggle = await screen.findByRole("button", { name: strings.search.advancedToggle });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(screen.queryByRole("group", { name: strings.search.formLegend })).toBeNull();

    await user.click(toggle);

    expect(toggle.getAttribute("aria-expanded")).toBe("true");
    expect(screen.getByRole("group", { name: strings.search.formLegend })).toBeTruthy();
  });

  it("shows the Searching older mail… notice while the answer reports searching", async () => {
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("search:quokka", searchPage([result("k1", "Quokka report")], true, "quokka"));
    signedIn(api, "/search/quokka");

    const notice = await screen.findByRole("status");
    expect(notice.textContent).toContain(strings.search.searching);
    expect(notice.getAttribute("aria-live")).toBe("polite");
  });
});

describe("Advanced search form", () => {
  it("builds a query from its fields, writes it into the field and searches", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", { total: 0, items: [] })
      .onThreads("search:from:ann has:attachment", searchPage([result("k1", "attached")], false, "from:ann has:attachment"));
    const { navigation } = signedIn(api);

    await user.click(await screen.findByRole("button", { name: strings.search.advancedToggle }));
    const form = screen.getByRole("group", { name: strings.search.formLegend });

    await user.type(within(form).getByLabelText(strings.search.from), "ann");
    await user.click(within(form).getByLabelText(strings.search.hasAttachment));
    await user.click(within(form).getByRole("button", { name: strings.search.submit }));

    await waitFor(() => expect(navigation.path()).toBe("/search/from%3Aann%20has%3Aattachment"));
    const box = screen.getByRole("searchbox", { name: strings.search.label }) as HTMLInputElement;
    expect(box.value).toBe("from:ann has:attachment");
  });

  it("disables Search until a field produces a query", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    signedIn(api);

    await user.click(await screen.findByRole("button", { name: strings.search.advancedToggle }));
    const form = screen.getByRole("group", { name: strings.search.formLegend });

    expect((within(form).getByRole("button", { name: strings.search.submit }) as HTMLButtonElement).disabled).toBe(true);

    await user.type(within(form).getByLabelText(strings.search.subject), "plan");
    expect((within(form).getByRole("button", { name: strings.search.submit }) as HTMLButtonElement).disabled).toBe(false);
  });
});
