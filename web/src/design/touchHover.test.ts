import { describe, expect, it } from "vitest";
import composeCss from "../compose/compose.css?raw";
import conversationCss from "../app/conversation/conversation.css?raw";
import messageCss from "../app/message/message.css?raw";
import shellCss from "../app/shell/shell.css?raw";
import baseCss from "./base.css?raw";

// iOS applies :hover on tap and, when that reveals or hides something, waits for
// a second tap before clicking (velo-2gd). :hover rules may only repaint.

const sheets = { baseCss, composeCss, conversationCss, messageCss, shellCss };

/** revealing matches declarations that show, hide or insert content. */
const revealing = /(?:^|[;\s])(display|visibility|opacity|content)\s*:/;

describe("hover styles on touch devices", () => {
  it.each(Object.entries(sheets))("%s shows and hides nothing on :hover", (_name, css) => {
    const stripped = css.replace(/\/\*[\s\S]*?\*\//g, "");
    const offenders = [...stripped.matchAll(/([^{}]+)\{([^}]*)\}/g)]
      .filter((rule) => (rule[1] ?? "").includes(":hover") && revealing.test(rule[2] ?? ""))
      .map((rule) => (rule[1] ?? "").trim());
    expect(offenders).toEqual([]);
  });

  it("leaves no row highlight stuck after a tap", () => {
    expect(shellCss.replace(/\/\*[\s\S]*?\*\//g, "")).not.toMatch(/\.row:hover/);
  });

  it("reveals no row actions for the focus a tap leaves behind", () => {
    expect(shellCss.replace(/\/\*[\s\S]*?\*\//g, "")).not.toMatch(/\.row:focus(-within)?(?![-\w])/);
  });
});
