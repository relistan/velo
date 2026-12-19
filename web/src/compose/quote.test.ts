import { describe, expect, it } from "vitest";
import { forwardBlock, replyQuote, type QuoteOriginal } from "./quote";

// These pinned strings are the exact HTML internal/compose/quote.go produces for
// the same input (TestReplyQuote / TestForwardBlock). quote.ts mirrors that
// shape so the SPA seeds the editor with the same block the server would build
// (TESTING §6.2, plan-review note 4). If the Go shape changes, both this and the
// Go golden move together. Addresses are assembled from parts.
function addr(local: string): string {
  return `${local}@${"example.test"}`;
}

function original(): QuoteOriginal {
  return {
    from: { name: "Ann Lee", addr: addr("ann") },
    to: [{ name: "Me", addr: addr("me") }],
    cc: [{ name: "Cy", addr: addr("cy") }],
    subject: "Draft review",
    date: new Date(Date.UTC(2026, 2, 3, 14, 2, 0)),
    html: "<p>Original body</p>",
  };
}

describe("replyQuote", () => {
  it("matches the server's div.gmail_quote / blockquote[type=cite] shape", () => {
    const o = original();
    const html =
      `<div><br></div><div class="gmail_quote"><div class="gmail_attr">` +
      `On Tue, 3 Mar 2026 at 14:02, Ann Lee &lt;${addr("ann")}&gt; wrote:` +
      `</div><blockquote class="gmail_quote" type="cite"><p>Original body</p></blockquote></div>`;

    expect(replyQuote(o)).toBe(html);
  });

  it("leaves a bare <addr> when the name is empty", () => {
    const o = { ...original(), from: { name: "", addr: addr("ann") } };

    expect(replyQuote(o)).toContain(`&lt;${addr("ann")}&gt; wrote:`);
  });
});

describe("forwardBlock", () => {
  it("matches the server's div.gmail_forward header block", () => {
    const o = original();
    const html =
      `<div class="gmail_forward">---------- Forwarded message ---------` +
      `<br>From: Ann Lee &lt;${addr("ann")}&gt;` +
      `<br>Date: Tue, 3 Mar 2026 at 14:02` +
      `<br>Subject: Draft review` +
      `<br>To: Me &lt;${addr("me")}&gt;` +
      `<br>Cc: Cy &lt;${addr("cy")}&gt;` +
      `<p></p><p>Original body</p></div>`;

    expect(forwardBlock(o)).toBe(html);
  });

  it("omits the Cc line with no Cc recipients", () => {
    const o = { ...original(), cc: [] };

    expect(forwardBlock(o)).not.toContain("Cc:");
  });
});
