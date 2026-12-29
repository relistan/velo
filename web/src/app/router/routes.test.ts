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
    expect(parseRoute("/search")).toEqual({ view: "inbox", page: 1 });
    expect(parseRoute("/nonsense")).toEqual({ view: "inbox", page: 1 });
  });

  it("parses a settings tab and defaults to general; unknown tabs fall back", () => {
    expect(parseRoute("/settings/general")).toEqual({ view: "settings", tab: "general", page: 1 });
    expect(parseRoute("/settings/accounts")).toEqual({ view: "settings", tab: "accounts", page: 1 });
    // An absent tab defaults to general and is never normalised to the inbox.
    expect(parseRoute("/settings")).toEqual({ view: "settings", tab: "general", page: 1 });
    // An unknown tab falls back to general rather than inbox.
    expect(parseRoute("/settings/bogus")).toEqual({ view: "settings", tab: "general", page: 1 });
  });

  it("round-trips the status screen and rejects extra segments", () => {
    expect(parseRoute("/status")).toEqual({ view: "status", page: 1 });
    expect(formatRoute({ view: "status", page: 1 })).toBe("/status");
    expect(parseRoute("/status/key")).toEqual({ view: "inbox", page: 1 });
  });

  it("normalises a settings path with extra segments to the inbox", () => {
    expect(parseRoute("/settings/general/key")).toEqual({ view: "inbox", page: 1 });
  });

  it("parses a search query and is never normalised to the inbox", () => {
    expect(parseRoute("/search/quokka")).toEqual({ view: "search", query: "quokka", page: 1 });
    // An empty or whitespace-only segment is malformed: the API refuses blank q.
    expect(parseRoute("/search/")).toEqual({ view: "inbox", page: 1 });
    expect(parseRoute("/search/%20")).toEqual({ view: "inbox", page: 1 });
  });

  it("parses a search with a page and a trailing thread key", () => {
    expect(parseRoute("/search/quokka/p2")).toEqual({ view: "search", query: "quokka", page: 2 });
    expect(parseRoute("/search/quokka/key-1")).toEqual({
      view: "search",
      query: "quokka",
      page: 1,
      threadKey: "key-1",
    });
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

  it("percent-encodes the search query", () => {
    expect(formatRoute({ view: "search", query: "from:ann has:attachment", page: 1 })).toBe(
      "/search/from%3Aann%20has%3Aattachment",
    );
  });

  it("round-trips a search query with quotes, colons, spaces and non-ASCII", () => {
    const routes = [
      { view: "search" as const, query: 'from:"Ann Lee" -subject:re', page: 1 },
      { view: "search" as const, query: "café OR 寿司", page: 3, threadKey: "k" },
    ];

    for (const route of routes) {
      expect(parseRoute(formatRoute(route))).toEqual(route);
    }
  });

  it("renders a settings route", () => {
    expect(formatRoute({ view: "settings", tab: "general", page: 1 })).toBe("/settings/general");
    expect(formatRoute({ view: "settings", tab: "accounts", page: 1 })).toBe("/settings/accounts");
  });

  it("round-trips every route", () => {
    const routes = [
      { view: "inbox" as const, page: 1 },
      { view: "inbox" as const, page: 3, threadKey: "k" },
      { view: "folder" as const, folderName: "A/B C", page: 2, threadKey: "thread key" },
      { view: "search" as const, query: "has:attachment", page: 1 },
      { view: "settings" as const, tab: "accounts" as const, page: 1 },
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

  it("leaves a search route alone rather than normalising it to the inbox", () => {
    expect(normalizePath("/search/quokka")).toBe("/search/quokka");
    expect(normalizePath("/search/from%3Aann%20p1")).toBe("/search/from%3Aann%20p1");
  });

  it("leaves a settings route alone rather than normalising it to the inbox", () => {
    expect(normalizePath("/settings/general")).toBe("/settings/general");
    expect(normalizePath("/settings/accounts")).toBe("/settings/accounts");
  });
});
