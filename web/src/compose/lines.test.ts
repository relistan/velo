import { describe, expect, it } from "vitest";
import { fromWire, toWire } from "./lines";
import { plainCarriage, plainText } from "./plain";

describe("wire form", () => {
  it("gives empty and break-terminated blocks a drawn line", () => {
    expect(toWire("<div></div><p></p>")).toBe("<div><br></div><p><br></p>");
    expect(toWire("<div>a<br></div>")).toBe("<div>a<br><br></div>");
    expect(toWire("<div><strong>a<br></strong></div>")).toBe("<div><strong>a<br></strong><br></div>");
    expect(toWire("<div>a<br>b</div>")).toBe("<div>a<br>b</div>");
  });

  it("is undone before the editor parses it", () => {
    for (const html of ["<div></div>", "<div>a<br></div>", "<div><br></div>"]) {
      expect(fromWire(toWire(html))).toBe(html);
    }
  });

  it("drops a foreign empty div, which draws nothing", () => {
    expect(fromWire('<div class="x"></div><div>a</div>')).toBe("<div>a</div>");
  });
});

describe("plain carriage", () => {
  it("round trips every newline", () => {
    for (const text of ["a", "a\nb", "a\n", "a\n\n\nb", "\na", "x < y\n&"]) {
      expect(plainText(plainCarriage(text))).toBe(text);
    }
  });

  it("reads one line per block of rich HTML", () => {
    expect(plainText("<div>a</div><div><br></div><ul><li><div>b</div></li></ul><p>c<br><br></p>"))
      .toBe("a\n\n- b\nc");
  });
});
