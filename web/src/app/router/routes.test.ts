import { describe, expect, it } from "vitest";
import { formatRoute, normalizePath, parseRoute } from "./routes";

// The route parser is pure and covers the whole §15.2 grammar (014, plan §2.3).
// Unknown and malformed paths normalise to the inbox; `/` becomes `/inbox`.
describe("parseRoute", () => {
  it("parses every role view", () => {
    for (const view of ["inbox", "starred", "sent", "drafts", "all", "spam", "trash"] as const) {
      expect(parseRoute(`/${view}`)).toEqual({ view, page: 1 });
    }
  });

  it("parses a page suffix", () => {
    expect(parseRoute("/inbox/p2")).toEqual({ view: "inbox", page: 2 });
    expect(parseRoute("/sent/p10")).toEqual({ view: "sent", page: 10 });
  });

  it("keeps a folder's encoded full name intact", () => {
    expect(parseRoute("/folder/Projects%2FVelo")).toEqual({
      view: "folder",
      folderName: "Projects/Velo",
      page: 1,
    });
  });

  it("parses a folder with a page and a trailing thread key", () => {
    expect(parseRoute("/folder/Archive/p3/key-42")).toEqual({
      view: "folder",
      folderName: "Archive",
      page: 3,
      threadKey: "key-42",
    });
  });

  it("retains a trailing thread key on a role view", () => {
    expect(parseRoute("/inbox/key-1")).toEqual({ view: "inbox", page: 1, threadKey: "key-1" });
    expect(parseRoute("/inbox/p2/key-1")).toEqual({ view: "inbox", page: 2, threadKey: "key-1" });
  });

  it("normalises / and unknown paths to the inbox", () => {
    expect(parseRoute("/")).toEqual({ view: "inbox", page: 1 });
    expect(parseRoute("/search/foo")).toEqual({ view: "inbox", page: 1 });
    expect(parseRoute("/settings/general")).toEqual({ view: "inbox", page: 1 });
    expect(parseRoute("/nonsense")).toEqual({ view: "inbox", page: 1 });
  });

  it("normalises a malformed page to the inbox", () => {
    expect(parseRoute("/inbox/p0")).toEqual({ view: "inbox", page: 1, threadKey: "p0" });
    expect(parseRoute("/inbox/px")).toEqual({ view: "inbox", page: 1, threadKey: "px" });
  });

  it("normalises a bad percent-escape to the inbox", () => {
    expect(parseRoute("/folder/%E0%A4%A")).toEqual({ view: "inbox", page: 1 });
  });

  it("treats extra segments as malformed", () => {
    expect(parseRoute("/inbox/p2/key/extra")).toEqual({ view: "inbox", page: 1 });
  });
});

describe("formatRoute", () => {
  it("renders role views, eliding page 1", () => {
    expect(formatRoute({ view: "inbox", page: 1 })).toBe("/inbox");
    expect(formatRoute({ view: "starred", page: 2 })).toBe("/starred/p2");
  });

  it("percent-encodes the folder name", () => {
    expect(formatRoute({ view: "folder", folderName: "Projects/Velo", page: 1 })).toBe(
      "/folder/Projects%2FVelo",
    );
  });

  it("round-trips every route", () => {
    const routes = [
      { view: "inbox" as const, page: 1 },
      { view: "inbox" as const, page: 3, threadKey: "k" },
      { view: "folder" as const, folderName: "A/B C", page: 2, threadKey: "thread key" },
    ];

    for (const route of routes) {
      expect(parseRoute(formatRoute(route))).toEqual(route);
    }
  });
});

describe("normalizePath", () => {
  it("canonicalises / to /inbox and leaves known routes alone", () => {
    expect(normalizePath("/")).toBe("/inbox");
    expect(normalizePath("/inbox/p1")).toBe("/inbox");
    expect(normalizePath("/folder/Archive")).toBe("/folder/Archive");
  });
});
