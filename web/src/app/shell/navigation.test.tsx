import { screen, waitFor, within } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeViewport } from "../../testing/FakeViewport";
import { strings } from "../strings";
import type { SessionResponse, ThreadsResponse } from "../api/types";

// The navigation breakpoints, the skip link and the live region (033, SPEC
// §15.8/§15.9, plan §6). happy-dom has no layout, so the real breakpoint *layout*
// (rail at 1280 px, single column at 768 px) is 037's axe pass; the unit tier
// asserts the state machine, the ARIA hooks and the accessible names the CSS
// depends on.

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
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 2 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

const emptyInbox: ThreadsResponse = { total: 0, items: [] };

function app(options: { viewport?: FakeViewport; path?: string } = {}) {
  const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", emptyInbox).onThreads("archive", emptyInbox);
  return renderApp({ api, signedIn: true, path: options.path ?? "/inbox", viewport: options.viewport });
}

const treeFolders = {
  folders: [
    { id: 1, name: "INBOX", parentId: null, role: "inbox", total: 2, unread: 2 },
    { id: 2, name: "Archive", parentId: null, role: null, total: 0, unread: 0 },
    { id: 4, name: "Projects", parentId: null, role: null, total: 0, unread: 3 },
    { id: 5, name: "Projects/Velo", parentId: 4, role: null, total: 0, unread: 0 },
    { id: 6, name: "Work", parentId: null, role: null, total: 0, unread: 0 },
    { id: 7, name: "Work/Reports", parentId: 6, role: null, total: 0, unread: 0 },
  ],
  delim: "/",
};

function treeApp(path = "/inbox") {
  const api = new FakeApi().onSession(session).onFolders(treeFolders).onThreads("inbox", emptyInbox);
  // happy-dom is 1024 px wide, so the CSS applies the icon-rail media query and
  // hides the folder tree until the rail is expanded (033 B2).
  return renderApp({ api, signedIn: true, path, viewport: new FakeViewport(false, true) });
}

async function expandRail(user: ReturnType<typeof userEvent.setup>): Promise<void> {
  const menu = await screen.findByRole("button", { name: strings.shell.menuButton });
  if (menu.getAttribute("aria-expanded") === "false") {
    await user.click(menu);
  }
}

/** shellReady waits for the first load to finish, so a route change cannot reset the nav mid-test. */
async function shellReady(): Promise<void> {
  await screen.findByText(strings.shell.empty);
}

describe("navigation rail and drawer (033)", () => {
  it("keeps every role view reachable by accessible name when open, and hides the collapsed nav", async () => {
    const user = userEvent.setup({ delay: null });
    app();
    await shellReady();

    const nav = screen.getByRole("navigation", { name: strings.shell.navLabel });
    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    expect(menu.getAttribute("aria-expanded")).toBe("true");

    // Open: every role view is reachable by accessible name, so the glyphs
    // never stand alone even when CSS clips the label to a rail (plan §3.4).
    for (const view of ["inbox", "starred", "sent", "drafts", "all", "spam", "trash"] as const) {
      expect(within(nav).getByRole("link", { name: new RegExp(strings.shell.views[view]) })).toBeTruthy();
    }

    // Collapsed: the nav (and every destination in it) leaves the accessibility
    // tree and the tab order, so a keyboard user cannot land on an invisible
    // control (033 B2).
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("false"));
    expect(nav.getAttribute("aria-hidden")).toBe("true");
    expect(nav.hasAttribute("inert")).toBe(true);
    expect(screen.queryByRole("navigation", { name: strings.shell.navLabel })).toBeNull();

    // Expanding again brings the destinations back.
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));
    expect(screen.getByRole("navigation", { name: strings.shell.navLabel })).toBe(nav);
    expect(nav.getAttribute("aria-hidden")).toBeNull();
  });

  it("does not let Tab reach into a collapsed navigation (033 B2)", async () => {
    const user = userEvent.setup({ delay: null });
    app();
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("false"));

    const nav = document.getElementById("velo-nav") as HTMLElement;
    menu.focus();
    await user.tab();
    expect(nav.contains(document.activeElement)).toBe(false);
  });

  it("expands the 768–1279 px icon rail to reveal labels and folders (033 B2)", async () => {
    const user = userEvent.setup({ delay: null });
    // The rail band: an icon rail by default, where a press must widen the nav
    // rather than only zero it (B2's "cannot expand" defect).
    app({ viewport: new FakeViewport(false, true) });
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    const nav = document.getElementById("velo-nav") as HTMLElement;
    // Default: the rail is present (open, not inert) but not expanded.
    expect(menu.getAttribute("aria-expanded")).toBe("false");
    expect(nav.classList.contains("nav--expanded")).toBe(false);
    expect(nav.hasAttribute("inert")).toBe(false);

    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));
    expect(nav.classList.contains("nav--expanded")).toBe(true);
    // The folder tree is revealed once expanded and its section opened.
    await user.click(within(nav).getByRole("button", { name: strings.shell.foldersHeading }));
    await waitFor(() => expect(screen.queryByRole("link", { name: /Archive/ })).not.toBeNull());

    // A second press returns to the icon rail, still visible (not collapsed).
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("false"));
    expect(nav.classList.contains("nav--expanded")).toBe(false);
    expect(nav.hasAttribute("inert")).toBe(false);
  });

  it("opens a drawer below 768 px with a backdrop, and Esc closes it", async () => {
    const user = userEvent.setup({ delay: null });
    const viewport = new FakeViewport(true);
    app({ viewport });
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    // Narrow starts with the drawer closed: the navigation is off-screen.
    expect(menu.getAttribute("aria-expanded")).toBe("false");
    // A closed drawer is aria-hidden, so read it by id rather than by role.
    const nav = document.getElementById("velo-nav") as HTMLElement;
    expect(nav.classList.contains("nav--drawer")).toBe(true);
    // A closed drawer is inert/hidden, not just translated off-screen (033 B2).
    expect(nav.hasAttribute("inert")).toBe(true);
    expect(nav.getAttribute("aria-hidden")).toBe("true");

    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));
    expect(nav.hasAttribute("inert")).toBe(false);
    expect(nav.getAttribute("aria-hidden")).toBeNull();
    // No aria-modal: the nav is not a dialog role; the backdrop + Esc close it.
    expect(nav.getAttribute("aria-modal")).toBeNull();

    // A backdrop button closes it.
    const backdrop = screen.getByRole("button", { name: strings.shell.drawerClose });
    await user.click(backdrop);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("false"));

    // Esc closes it too.
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));
    await user.keyboard("{Escape}");
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("false"));
  });

  it("closes the drawer and restores focus to the menu button on backdrop click", async () => {
    const user = userEvent.setup({ delay: null });
    const viewport = new FakeViewport(true);
    app({ viewport });
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));

    await user.click(screen.getByRole("button", { name: strings.shell.drawerClose }));
    await waitFor(() => expect(document.activeElement).toBe(menu));
  });

  it("restores focus to the menu button after choosing a drawer destination (033 B5)", async () => {
    const user = userEvent.setup({ delay: null });
    const viewport = new FakeViewport(true);
    app({ viewport });
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));

    // Activate a view link inside the drawer: the link unmounts with the drawer,
    // so focus must return to the menu button rather than fall to <body>.
    const nav = screen.getByRole("navigation", { name: strings.shell.navLabel });
    await user.click(within(nav).getByRole("link", { name: /Starred/ }));
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("false"));
    await waitFor(() => expect(document.activeElement).toBe(menu));
    expect(document.activeElement).not.toBe(document.body);
  });

  it("reacts to a resize into the narrow breakpoint without a remount", async () => {
    const viewport = new FakeViewport(false);
    app({ viewport });
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    const nav = document.getElementById("velo-nav") as HTMLElement;
    expect(nav.classList.contains("nav--drawer")).toBe(false);

    viewport.set(true);
    // Narrow starts closed, so the nav is aria-hidden; read it by id, not role.
    await waitFor(() => expect(nav.classList.contains("nav--drawer")).toBe(true));
    expect(nav.hasAttribute("inert")).toBe(true);
    expect(menu.getAttribute("aria-expanded")).toBe("false");
  });

  it("follows a resize into the 768–1279 px rail band so a press expands (033 B4)", async () => {
    const user = userEvent.setup({ delay: null });
    // Start wide: the nav is the full column and a press would collapse it.
    const viewport = new FakeViewport(false);
    app({ viewport });
    await shellReady();

    const menu = screen.getByRole("button", { name: strings.shell.menuButton });
    const nav = document.getElementById("velo-nav") as HTMLElement;
    expect(nav.classList.contains("nav--expanded")).toBe(false);

    // Shrink into the icon-rail band without crossing 768 px. The JS rail state
    // must follow, so the next press expands rather than collapsing to zero.
    viewport.setRail(true);
    await waitFor(() => expect(nav.hasAttribute("inert")).toBe(false));

    await user.click(menu);
    await waitFor(() => expect(menu.getAttribute("aria-expanded")).toBe("true"));
    expect(nav.classList.contains("nav--expanded")).toBe(true);
    expect(nav.hasAttribute("inert")).toBe(false);
  });
});

describe("accessibility pass (033)", () => {
  it("hides the Folders section by default and toggles it from the keyboard", async () => {
    const user = userEvent.setup({ delay: null });
    treeApp();
    await shellReady();
    await expandRail(user);

    const nav = screen.getByRole("navigation", { name: strings.shell.navLabel });
    const toggle = await within(nav).findByRole("button", { name: strings.shell.foldersHeading });
    expect(toggle.getAttribute("aria-expanded")).toBe("false");
    expect(toggle.getAttribute("aria-controls")).toBe("velo-folders");
    expect(document.getElementById("velo-folders")?.hidden).toBe(true);
    expect(within(nav).queryByRole("link", { name: "Archive" })).toBeNull();

    // Keyboard-operable: focus and Enter opens the section and reveals the tree.
    toggle.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(toggle.getAttribute("aria-expanded")).toBe("true"));
    expect(document.getElementById("velo-folders")?.hidden).toBe(false);
    expect(within(nav).getByRole("link", { name: "Archive" })).toBeTruthy();

    // A second press collapses it again.
    await user.keyboard("{Enter}");
    await waitFor(() => expect(toggle.getAttribute("aria-expanded")).toBe("false"));
    expect(within(nav).queryByRole("link", { name: "Archive" })).toBeNull();
  });

  it("expands and collapses folder parents independently with a chevron", async () => {
    const user = userEvent.setup({ delay: null });
    treeApp();
    await shellReady();
    await expandRail(user);

    const nav = screen.getByRole("navigation", { name: strings.shell.navLabel });
    await user.click(await within(nav).findByRole("button", { name: strings.shell.foldersHeading }));

    const projects = within(nav).getByRole("button", { name: strings.shell.expandFolder.replace("{folder}", "Projects") });
    const work = within(nav).getByRole("button", { name: strings.shell.expandFolder.replace("{folder}", "Work") });
    expect(projects.getAttribute("aria-expanded")).toBe("false");
    expect(work.getAttribute("aria-expanded")).toBe("false");
    expect(within(nav).queryByRole("link", { name: "Velo" })).toBeNull();
    expect(within(nav).queryByRole("link", { name: "Reports" })).toBeNull();

    await user.click(projects);
    await waitFor(() => expect(projects.getAttribute("aria-expanded")).toBe("true"));
    expect(within(nav).getByRole("link", { name: "Velo" })).toBeTruthy();
    // The sibling parent is untouched: expansion is independent.
    expect(work.getAttribute("aria-expanded")).toBe("false");
    expect(within(nav).queryByRole("link", { name: "Reports" })).toBeNull();

    // Enter on a focused chevron collapses the parent again.
    projects.focus();
    await user.keyboard("{Enter}");
    await waitFor(() => expect(projects.getAttribute("aria-expanded")).toBe("false"));
    expect(within(nav).queryByRole("link", { name: "Velo" })).toBeNull();
  });

  it("keeps the open folder visible when the route points into a collapsed section", async () => {
    treeApp("/folder/Projects%2FVelo");
    await expandRail(userEvent.setup({ delay: null }));

    const nav = await screen.findByRole("navigation", { name: strings.shell.navLabel });
    // The route forces both the section and its parent open.
    const toggle = await within(nav).findByRole("button", { name: strings.shell.foldersHeading });
    await waitFor(() => expect(toggle.getAttribute("aria-expanded")).toBe("true"));
    const velo = await within(nav).findByRole("link", { name: "Velo" });
    expect(velo.getAttribute("aria-current")).toBe("page");
    expect(within(nav).getByRole("button", { name: strings.shell.collapseFolder.replace("{folder}", "Projects") })).toBeTruthy();
    // The other parent is not forced open.
    expect(within(nav).getByRole("button", { name: strings.shell.expandFolder.replace("{folder}", "Work") })).toBeTruthy();
  });

  it("offers a skip link that jumps to main", async () => {
    app();
    await shellReady();

    const skip = screen.getByRole("link", { name: strings.shell.skipToContent });
    expect(skip.getAttribute("href")).toBe("#velo-main");
    const main = document.getElementById("velo-main");
    expect(main?.tagName).toBe("MAIN");
    expect(main?.getAttribute("tabindex")).toBe("-1");
  });

  it("announces a view change in a polite live region", async () => {
    const user = userEvent.setup({ delay: null });
    const { navigation } = app();
    await shellReady();

    // The announcer is a bare polite region, kept mounted so the change fires.
    const announcer = document.querySelector('[data-announce="view"]') as HTMLElement;
    expect(announcer.getAttribute("aria-live")).toBe("polite");

    await user.click(within(screen.getByRole("navigation")).getByRole("link", { name: /Starred/ }));
    await waitFor(() => expect(navigation.path()).toBe("/starred"));
    await waitFor(() => expect(announcer.textContent).toBe(strings.shell.views.starred));
  });

  it("clears the keyboard prefix cue when the window loses focus (032 note 8)", async () => {
    const user = userEvent.setup({ delay: null });
    app();
    await shellReady();

    await user.keyboard("g");
    expect(screen.queryByText(strings.keyboard.pendingPrefix)).not.toBeNull();

    window.dispatchEvent(new Event("blur"));
    await waitFor(() => expect(screen.queryByText(strings.keyboard.pendingPrefix)).toBeNull());
  });
});
