import { describe, expect, it } from "vitest";
import printCss from "./print.css?raw";
import { printFrameWidth } from "../message/print";

// The print stylesheet (velo-92s). happy-dom does no layout and ignores print
// media, so the rendered result is checked in a browser (a PDF of a thread: one
// message, no chrome, header and body on page one). What is testable here are the
// rules that guarantee it, and that nothing leaks into the screen layout.

/** stripComments removes CSS comments so a rule's words cannot match its prose. */
function stripComments(css: string): string {
  return css.replace(/\/\*[\s\S]*?\*\//g, "");
}

/** mediaPrintBody returns the contents of the file's single @media print block. */
function mediaPrintBody(css: string): string {
  const stripped = stripComments(css);
  const start = stripped.indexOf("@media print");
  expect(start).toBeGreaterThanOrEqual(0);

  let depth = 0;
  for (let i = stripped.indexOf("{", start); i < stripped.length; i++) {
    depth += stripped[i] === "{" ? 1 : stripped[i] === "}" ? -1 : 0;
    if (depth === 0) {
      return stripped.slice(stripped.indexOf("{", start) + 1, i);
    }
  }

  throw new Error("unterminated @media print block");
}

/** ruleBody returns the declarations of the first rule whose selector contains `selector`. */
function ruleBody(css: string, selector: string): string {
  const escaped = selector.replace(/[.*+?^${}()|[\]\\:-]/g, "\\$&");
  const match = new RegExp(`(?:^|[}\\s])${escaped}\\s*\\{([^}]*)\\}`).exec(css);

  return match?.[1] ?? "";
}

describe("print stylesheet", () => {
  const print = mediaPrintBody(printCss);

  it("styles nothing on screen: every rule sits inside @media print", () => {
    const outside = stripComments(printCss).replace(print, "");

    // Only the empty shell of the @media block is left: no rule outside it.
    expect(outside.replace(/\s+/g, "")).toBe("@mediaprint{}");
  });

  it("only acts while a message is marked for print", () => {
    // Without the marker class an ordinary print of the app is left alone: every
    // selector in the block names it (the @page rule is the one exception).
    const selectors = print
      .replace(/@page\s*\{[^}]*\}/, "")
      .split("}")
      .map((rule) => rule.split("{")[0]?.trim() ?? "")
      .filter((selector) => selector !== "");

    expect(selectors.length).toBeGreaterThan(5);
    for (const selector of selectors) {
      expect(selector).toContain("conversation-message--printing");
    }
  });

  it("removes everything that is neither the message, its ancestors, nor inside it", () => {
    const hide = ruleBody(print, ":not(:has(.conversation-message--printing)):not(.conversation-message--printing):not(.conversation-message--printing *)");

    expect(hide).toMatch(/display:\s*none\s*!important/);
    expect(print).toMatch(/html:has\(\.conversation-message--printing\)\s+body/);
  });

  it("turns the message's ancestors into a plain unscrolled, unpinned block on white paper", () => {
    const ancestors = ruleBody(print, ":has(.conversation-message--printing)");

    for (const declaration of [
      "display: block",
      "position: static",
      "height: auto",
      "max-height: none",
      "overflow: visible",
      "box-shadow: none",
      "background: #fff",
      "color: #000",
    ]) {
      expect(ancestors).toContain(`${declaration} !important`);
    }
  });

  it("prints black on white whatever the theme, and the body frame on white", () => {
    expect(ruleBody(print, ".conversation-message--printing *")).toMatch(/color:\s*#000\s*!important/);
    expect(ruleBody(print, ".conversation-message--printing .message-body__frame")).toMatch(/background:\s*#fff\s*!important/);
  });

  it("drops screen controls: header, consent banner, retry, spinner, raw links, actions, overlays", () => {
    expect(ruleBody(print, ".conversation-message--printing .conversation-message__header")).toMatch(/display:\s*none/);

    for (const selector of [
      ".message-body__banner",
      ".message-body__error",
      ".message-body__retry",
      ".message-body__loading",
      ".attachments__actions",
      ".attachments__raw",
      ".lightbox",
      ".pdf-preview",
    ]) {
      expect(print).toContain(`.conversation-message--printing ${selector}`);
    }
    expect(print).toMatch(/\.attachments__actions[\s\S]*?\{\s*display:\s*none\s*!important/);
  });

  it("keeps the attachment list together and shows it as names, without chips", () => {
    expect(ruleBody(print, ".conversation-message--printing .attachments")).toMatch(/break-inside:\s*avoid/);
    expect(ruleBody(print, ".conversation-message--printing .attachments__chip")).toMatch(/padding:\s*0/);
  });

  it("sets page margins that leave the room the frame prints at", () => {
    const margin = /@page\s*\{[^}]*margin:\s*(\d+)mm/.exec(print)?.[1];
    expect(margin).toBe("18");

    // A4 is the narrower page: 210mm less both margins must hold the frame.
    const inches = Number(/^([\d.]+)in$/.exec(printFrameWidth)?.[1]);
    expect((210 - 2 * Number(margin)) / 25.4).toBeGreaterThanOrEqual(inches);
  });
});
