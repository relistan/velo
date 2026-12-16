import { describe, expect, it } from "vitest";
import {
  buildSearchQuery,
  emptySearchForm,
  normalizeSearchText,
  quoteValue,
  type SearchForm,
} from "./query";

// The advanced-search builder is pure (030, SPEC §11.3): fields in, one
// Gmail-syntax string out, using only the operators `internal/search` parses.
// The clock is an explicit input, so a relative date is deterministic.

const now = new Date("2024-03-04T14:14:00Z");

function form(overrides: Partial<SearchForm> = {}): SearchForm {
  return { ...emptySearchForm, ...overrides };
}

describe("buildSearchQuery", () => {
  it("yields an empty string for an untouched form", () => {
    expect(buildSearchQuery(emptySearchForm, { now })).toBe("");
  });

  it("emits from, to and subject, quoting multi-word values", () => {
    expect(buildSearchQuery(form({ from: "ann" }), { now })).toBe("from:ann");
    expect(buildSearchQuery(form({ to: "bo@example.test" }), { now })).toBe("to:bo@example.test");
    expect(buildSearchQuery(form({ subject: "Q3 plan" }), { now })).toBe('subject:"Q3 plan"');
  });

  it("passes Has the words through as free text and negates Doesn't have per word", () => {
    expect(buildSearchQuery(form({ hasWords: 'subject:"exact" quokka' }), { now })).toBe(
      'subject:"exact" quokka',
    );
    expect(buildSearchQuery(form({ doesntHave: "spam drafts" }), { now })).toBe("-spam -drafts");
  });

  it("emits size with its unit suffix and skips a blank amount", () => {
    expect(buildSearchQuery(form({ sizeOp: "larger", sizeAmount: "5", sizeUnit: "MB" }), { now })).toBe(
      "larger:5M",
    );
    expect(buildSearchQuery(form({ sizeOp: "smaller", sizeAmount: "200", sizeUnit: "KB" }), { now })).toBe(
      "smaller:200K",
    );
    expect(buildSearchQuery(form({ sizeOp: "larger", sizeAmount: "500", sizeUnit: "bytes" }), { now })).toBe(
      "larger:500",
    );
    // No amount: no size term at all (never `larger:` with no value).
    expect(buildSearchQuery(form({ sizeOp: "larger", sizeAmount: "" }), { now })).toBe("");
  });

  it("resolves a relative date preset against the injected clock", () => {
    // One week before 2024-03-04 is 2024-02-26.
    expect(buildSearchQuery(form({ dateWithin: "1w" }), { now })).toBe("after:2024/02/26");
    expect(buildSearchQuery(form({ dateWithin: "1y" }), { now })).toBe("after:2023/03/05");
  });

  it("maps a role Search-in to in: and a folder name to label:", () => {
    expect(buildSearchQuery(form({ searchIn: "inbox" }), { now })).toBe("in:inbox");
    expect(buildSearchQuery(form({ searchIn: "spam" }), { now })).toBe("in:spam");
    // A folder name with no space needs no quoting; one with a space does.
    expect(buildSearchQuery(form({ searchIn: "Projects/Velo" }), { now })).toBe("label:Projects/Velo");
    expect(buildSearchQuery(form({ searchIn: "My Projects" }), { now })).toBe('label:"My Projects"');
  });

  it("emits has:attachment last", () => {
    expect(buildSearchQuery(form({ hasAttachment: true }), { now })).toBe("has:attachment");
  });

  it("combines every field in a stable order", () => {
    const q = buildSearchQuery(
      form({
        from: "ann",
        to: "bo",
        subject: "plan",
        hasWords: "quokka",
        doesntHave: "spam",
        sizeOp: "larger",
        sizeAmount: "1",
        sizeUnit: "MB",
        dateWithin: "1d",
        searchIn: "sent",
        hasAttachment: true,
      }),
      { now },
    );

    expect(q).toBe('from:ann to:bo subject:plan quokka -spam larger:1M after:2024/03/03 in:sent has:attachment');
  });
});

describe("quoteValue", () => {
  it("leaves a bare word alone and quotes what the lexer would split", () => {
    expect(quoteValue("ann")).toBe("ann");
    expect(quoteValue("Ann Lee")).toBe('"Ann Lee"');
    expect(quoteValue("a:b")).toBe("a:b");
    expect(quoteValue("OR")).toBe('"OR"');
    expect(quoteValue("-x")).toBe('"-x"');
    expect(quoteValue('say "hi"')).toBe('"say ""hi"""');
  });
});

describe("normalizeSearchText", () => {
  it("trims and refuses blank or whitespace-only text", () => {
    expect(normalizeSearchText("  quokka  ")).toBe("quokka");
    expect(normalizeSearchText("")).toBeNull();
    expect(normalizeSearchText("   ")).toBeNull();
  });
});
