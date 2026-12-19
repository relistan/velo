import { describe, expect, it } from "vitest";
import { FakeNavigation } from "./FakeNavigation";

// FakeNavigation is the test half of the history seam (014, plan §2.2).
describe("FakeNavigation", () => {
  it("reports the current path and records pushes/replaces", () => {
    const nav = new FakeNavigation("/inbox");
    expect(nav.path()).toBe("/inbox");

    nav.push("/starred");
    expect(nav.path()).toBe("/starred");

    nav.replace("/starred/p2");
    expect(nav.path()).toBe("/starred/p2");
  });

  it("notifies subscribers on push, replace and backTo", () => {
    const nav = new FakeNavigation("/inbox");
    const seen: string[] = [];
    const off = nav.subscribe((path) => seen.push(path));

    nav.push("/a");
    nav.replace("/b");
    nav.backTo("/c");
    off();
    nav.push("/d");

    expect(seen).toEqual(["/a", "/b", "/c"]);
  });

  it("records the title set through the seam", () => {
    const nav = new FakeNavigation();
    nav.setTitle("Inbox (3) – Velo");

    expect(nav.titleText()).toBe("Inbox (3) – Velo");
  });
});
