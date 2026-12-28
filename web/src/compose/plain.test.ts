import { describe, expect, it } from "vitest";
import { carriageParseOptions, plainCarriage, plainText } from "./plain";
import { forwardBlock, replyQuote, type QuoteOriginal } from "./quote";

const original: QuoteOriginal = {
  from: { name: "", addr: "ann@example.com" },
  to: [{ name: "", addr: "bo@example.com" }],
  cc: [],
  subject: "Hi",
  date: new Date("2026-03-03T14:02:00Z"),
  html: "<div>one</div><div><br></div><div>two</div>",
};

describe("plainText on rich HTML (velo-6hy)", () => {
  it.each([
    ["paragraphs", "<p>a</p><p>b</p>", "a\n\nb"],
    ["empty paragraph", "<p>a</p><p></p><p>b</p>", "a\n\nb"],
    ["empty div line", "<div>a</div><div><br></div><div>b</div>", "a\n\nb"],
    ["divs and breaks", "<div>a<br>b</div><div>c<br></div>", "a\nb\nc"],
    ["blank line from two breaks", "<p>a<br><br>b</p><p>c</p>", "a\n\nb\n\nc"],
    ["headings", "<h1>T</h1><h3>S</h3><p>x</p>", "T\n\nS\n\nx"],
    [
      "nested lists",
      "<p>p</p><ul><li><p>one</p><ul><li><p>deep</p></li></ul></li><li><p>two</p></li></ul><ol><li><p>x</p></li><li><p>y<br>z</p></li></ol>",
      "p\n\n- one\n  - deep\n- two\n1. x\n2. y\n  z",
    ],
    ["blockquote", "<p>a</p><blockquote><p>b</p><p>c</p></blockquote><p>d</p>", "a\n\n> b\n>\n> c\nd"],
    ["nested blockquote", "<blockquote>a<blockquote>b</blockquote></blockquote>", "> a\n> > b"],
    ["quote class without blockquote", '<div>a</div><div class="x yahoo_quoted">old</div>', "a\n\n> old"],
    [
      "code block",
      "<p>a</p><pre><code>x  = 1\n\n  &lt;y&gt;\n</code></pre><p>z</p>",
      "a\n\nx  = 1\n\n  <y>\nz",
    ],
    [
      "links",
      '<p>see <a href="https://e.com/x?a=1&amp;b=2">the <b>page</b></a></p><p><a href="mailto:a@b.co">Ann</a></p>',
      "see the page <https://e.com/x?a=1&b=2>\n\nAnn <mailto:a@b.co>",
    ],
    ["unsafe link target", '<p><a href=" java\tscript:alert(1)">js</a></p><p>b</p>', "js\n\nb"],
    [
      "entities",
      "<p>a&nbsp;b &amp; &lt;c&gt; &#34;d&#34; &#39;e&#39; &copy; &mdash;</p><p>&amp;lt;</p>",
      "a b & <c> \"d\" 'e' © —\n\n&lt;",
    ],
    ["source formatting", "<div>\n  <p>Hello\n  <i>big</i>   world</p>\n</div>\n", "Hello big world"],
    [
      "tables and rules",
      "<table><caption>cap</caption><tr><td><p>a</p></td><td>b</td></tr><tr><th>c</th></tr></table><hr><div>d</div>",
      "cap\na b\nc\n---\nd",
    ],
    ["marks only", "<p><strong>Hello</strong> <em>there</em></p>", "Hello there"],
    ["new message with signature", "<p></p><p>-- <br>Sig</p>", "\n\n--\nSig"],
    ["empty body", "<p></p>", ""],
    [
      "seeded reply",
      `<p></p>${replyQuote(original)}`,
      "\n\nOn Tue, 3 Mar 2026 at 14:02, <ann@example.com> wrote:\n\n> one\n>\n> two",
    ],
    [
      "seeded forward",
      `<p></p>${forwardBlock(original)}`,
      "\n\n---------- Forwarded message ---------\nFrom: <ann@example.com>\nDate: Tue, 3 Mar 2026 at 14:02\n" +
        "Subject: Hi\nTo: <bo@example.com>\n\none\n\ntwo",
    ],
  ])("%s", (_name, html, want) => {
    expect(plainText(html)).toBe(want);
  });

  it("drops hostile markup without running or mounting it", () => {
    const before = document.documentElement.innerHTML;
    const hostile = '<style>p{}</style><script>globalThis.velo6hy = 1</script><!-- c -->' +
      '<img src="x" onerror="globalThis.velo6hy = 1"><svg onload="globalThis.velo6hy = 1"></svg>' +
      "<p>a</p><p>&lt;img src=x&gt;</p>";

    expect(plainText(hostile)).toBe("a\n\n<img src=x>");
    expect("velo6hy" in globalThis).toBe(false);
    expect(document.documentElement.innerHTML).toBe(before);
  });
});

describe("plainText on the plain editor's own HTML", () => {
  it.each([
    '  a    "b" <c> & \'d\'\ne\n',
    "\n\nleading and trailing\n\n\n",
    "&amp; &nbsp; </p><p>",
    "tab\there nbsp\n> quoted\n- item",
    "",
  ])("round-trips %j", (text) => {
    expect(plainText(plainCarriage(text))).toBe(text);
  });

  it("reads the rich editor's serialization of the same paragraph", () => {
    expect(plainText('<p>  a  "b" &lt;c&gt;&nbsp;<br>d<br><br></p>')).toBe('  a  "b" <c> \nd\n');
  });
});

describe("carriageParseOptions", () => {
  it("keeps the spacing of unformatted editor lines", () => {
    expect(carriageParseOptions("<div>a    b</div><div><br></div>")).toEqual({ preserveWhitespace: "full" });
    expect(carriageParseOptions("<div><strong>a</strong></div>")).toEqual({});
  });

  it("keeps the spacing of a paragraph the rich editor saved", () => {
    expect(carriageParseOptions(`<p>a    "b" 'c'&nbsp;</p>`)).toEqual({ preserveWhitespace: "full" });
    expect(carriageParseOptions("<p>a</p><p>b</p>")).toEqual({});
  });
});

describe("plainText on pathologically nested HTML", () => {
  it.each(["blockquote", "span"])("keeps the text of deeply nested <%s>", (tag) => {
    const nested = `<${tag}>`.repeat(3000) + "deep";

    expect(plainText(`<p>first</p>${nested}`)).toMatch(/^first\n+deep$/);
  });
});

describe("plainText on drawn blank lines (velo-c7k)", () => {
  it("keeps every blank line the editor shows around formatting", () => {
    expect(plainText("<div>a</div><div><br></div><div><br></div><div><strong>b</strong></div>")).toBe("a\n\n\nb");
  });
});
