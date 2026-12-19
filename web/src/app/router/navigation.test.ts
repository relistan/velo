import { describe, expect, it } from "vitest";
import { browserNavigation } from "./navigation";

// The real history seam (014, plan §2.2). It is tested against a fake window so
// no real browser history or DOM is touched (TESTING §4.3).
function fakeWindow() {
  const listeners: ((event: Event) => void)[] = [];
  const state = { pathname: "/inbox", search: "", hash: "" };
  const pushes: { path: string; replace: boolean }[] = [];

  const win = {
    location: state,
    history: {
      pushState: (_data: unknown, _title: string, path: string) => {
        applyPath(path);
        pushes.push({ path, replace: false });
      },
      replaceState: (_data: unknown, _title: string, path: string) => {
        applyPath(path);
        pushes.push({ path, replace: true });
      },
    },
    addEventListener: (type: string, fn: (event: Event) => void) => {
      if (type === "popstate") {
        listeners.push(fn);
      }
    },
  } as unknown as Window;

  function applyPath(path: string): void {
    const [pathname, rest = ""] = path.split("?");
    state.pathname = pathname ?? "";
    const [search, hash = ""] = rest.split("#");
    state.search = search !== "" ? `?${search}` : "";
    state.hash = hash !== "" ? `#${hash}` : "";
  }

  const doc = { title: "Velo" } as Document;

  return { win, doc, pushes, firePopstate: () => listeners.forEach((fn) => fn(new Event("popstate"))), state };
}

describe("browserNavigation", () => {
  it("reads the current path including query and hash", () => {
    const { win, doc, state } = fakeWindow();
    state.pathname = "/inbox";
    state.search = "?a=1";
    state.hash = "#x";

    expect(browserNavigation(win, doc).path()).toBe("/inbox?a=1#x");
  });

  it("pushes and replaces history and notifies subscribers", () => {
    const { win, doc, pushes } = fakeWindow();
    const nav = browserNavigation(win, doc);
    const seen: string[] = [];
    nav.subscribe((path) => seen.push(path));

    nav.push("/starred");
    nav.replace("/starred/p2");

    expect(pushes).toEqual([
      { path: "/starred", replace: false },
      { path: "/starred/p2", replace: true },
    ]);
    expect(seen).toEqual(["/starred", "/starred/p2"]);
  });

  it("notifies on popstate (Back/Forward)", () => {
    const { win, doc, firePopstate, state } = fakeWindow();
    const nav = browserNavigation(win, doc);
    const seen: string[] = [];
    nav.subscribe((path) => seen.push(path));

    state.pathname = "/sent";
    firePopstate();

    expect(seen).toEqual(["/sent"]);
  });

  it("sets the document title", () => {
    const { win, doc } = fakeWindow();
    browserNavigation(win, doc).setTitle("Inbox (12) – Velo");

    expect(doc.title).toBe("Inbox (12) – Velo");
  });

  it("unsubscribes cleanly", () => {
    const { win, doc } = fakeWindow();
    const nav = browserNavigation(win, doc);
    const seen: string[] = [];
    const off = nav.subscribe((path) => seen.push(path));
    off();

    nav.push("/trash");
    expect(seen).toEqual([]);
  });
});
