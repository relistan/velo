import { describe, expect, it } from "vitest";
import type { DetailMessage } from "../api/types";
import { strings } from "../strings";
import {
  formatParticipant,
  insertPrintHeader,
  prepareFrameForPrint,
  printFrameWidth,
  printFrameWidthPx,
  printHeaderId,
  printHeaderRows,
  printStyleId,
} from "./print";

// Printing one message: the header block's rows (and the Bcc rule), the header
// the frame document receives, and laying the live frame out for paper (velo-92s).
// happy-dom computes no layout, so sizing runs against a stubbed document.

const inputs = { locale: "en-US", timeZone: "UTC" };

function message(overrides: Partial<DetailMessage> = {}): DetailMessage {
  return {
    id: 7,
    from: { name: "Ann Lee", addr: "ann@example.test" },
    to: [{ name: "Me", addr: "me@example.test" }],
    cc: [{ name: "", addr: "bob@example.test" }],
    replyTo: "ann+reply@example.test",
    subject: "Quarterly report",
    snippet: "snippet",
    date: "2024-03-04T13:00:00Z",
    folders: [{ id: 1, name: "INBOX", role: "inbox" }],
    unread: false,
    starred: false,
    hasAttachment: false,
    parts: [],
    ...overrides,
  };
}

function parseFrame(html: string): Document {
  return new DOMParser().parseFromString(html, "text/html");
}

/** frameWith returns a frame element whose contentDocument is `doc`. */
function frameWith(doc: Document | null): HTMLIFrameElement {
  const frame = document.createElement("iframe");
  Object.defineProperty(frame, "contentDocument", { configurable: true, get: () => doc });

  return frame;
}

describe("formatParticipant", () => {
  it("shows the name and the address as the viewer shows the sender", () => {
    expect(formatParticipant({ name: "Ann Lee", addr: "ann@example.test" })).toBe("Ann Lee <ann@example.test>");
  });

  it("shows the bare address when there is no name or the name is the address", () => {
    expect(formatParticipant({ name: "", addr: "bob@example.test" })).toBe("bob@example.test");
    expect(formatParticipant({ name: "bob@example.test", addr: "bob@example.test" })).toBe("bob@example.test");
  });

  it("falls back to the name when there is no address", () => {
    expect(formatParticipant({ name: "Undisclosed recipients", addr: "" })).toBe("Undisclosed recipients");
  });
});

describe("printHeaderRows", () => {
  it("lists From, To, Cc, Date and Subject, in that order", () => {
    const rows = printHeaderRows(message(), inputs);

    expect(rows.map((row) => row.label)).toEqual([
      strings.conversation.from,
      strings.conversation.to,
      strings.conversation.cc,
      strings.conversation.date,
      strings.conversation.subject,
    ]);
    expect(rows[0]?.value).toBe("Ann Lee <ann@example.test>");
    expect(rows[1]?.value).toBe("Me <me@example.test>");
    expect(rows[2]?.value).toBe("bob@example.test");
    expect(rows[3]?.value).toMatch(/Monday, March 4, 2024/);
    expect(rows[3]?.value).toMatch(/1:00.PM/);
    expect(rows[4]?.value).toBe("Quarterly report");
  });

  it("joins several recipients and leaves out an empty To or Cc", () => {
    const several = printHeaderRows(
      message({
        to: [
          { name: "Me", addr: "me@example.test" },
          { name: "Cy", addr: "cy@example.test" },
        ],
        cc: [],
      }),
      inputs,
    );

    expect(several.find((row) => row.label === strings.conversation.to)?.value).toBe(
      "Me <me@example.test>, Cy <cy@example.test>",
    );
    expect(several.some((row) => row.label === strings.conversation.cc)).toBe(false);

    const none = printHeaderRows(message({ to: [], cc: [] }), inputs);
    expect(none.map((row) => row.label)).toEqual([
      strings.conversation.from,
      strings.conversation.date,
      strings.conversation.subject,
    ]);
  });

  it("names a message without a subject", () => {
    const rows = printHeaderRows(message({ subject: "" }), inputs);

    expect(rows.at(-1)?.value).toBe(strings.conversation.noSubject);
  });

  it("never prints a Bcc, nor Reply-To, even if the message object carried one", () => {
    // DetailMessage has no Bcc: a received message's Bcc is never shown
    // (SPEC §12.2). The header reads only its own five fields, so a stray
    // property cannot reach paper either.
    const sneaky = { ...message(), bcc: [{ name: "Hidden", addr: "hidden@example.test" }] } as DetailMessage;
    const text = printHeaderRows(sneaky, inputs)
      .map((row) => `${row.label} ${row.value}`)
      .join("\n");

    expect(text).not.toMatch(/bcc/i);
    expect(text).not.toContain("hidden@example.test");
    expect(text).not.toContain("ann+reply@example.test");
  });
});

describe("insertPrintHeader", () => {
  it("puts the labelled lines first in the frame document, as text", () => {
    const doc = parseFrame(`<body><p>The body</p></body>`);

    const block = insertPrintHeader(doc, [
      { label: "From", value: "<script>alert(1)</script> <a@b.test>" },
      { label: "Subject", value: "Hi" },
    ]);

    expect(doc.body.firstElementChild).toBe(block);
    expect(block.id).toBe(printHeaderId);
    expect(block.textContent).toBe("From<script>alert(1)</script> <a@b.test>SubjectHi");
    expect(block.querySelector("script")).toBeNull();
    expect(doc.body.querySelector("p")?.textContent).toBe("The body");
  });

  it("styles every part inline and important, out of reach of the sender's stylesheet", () => {
    const doc = parseFrame(`<head><style>div{display:none}</style></head><body></body>`);

    const block = insertPrintHeader(doc, [{ label: "From", value: "Ann" }]);
    const styles = [block, ...Array.from(block.querySelectorAll("div, span"))].map((el) => el.getAttribute("style") ?? "");

    for (const style of styles) {
      expect(style).not.toBe("");
      for (const declaration of style.split(";")) {
        expect(declaration).toMatch(/ !important$/);
      }
    }
    expect(styles[0]).toContain("break-inside:avoid !important");
  });

  it("makes every inserted element immune to rules that hide, move or clip it", () => {
    const doc = parseFrame(`<body></body>`);

    const block = insertPrintHeader(doc, [
      { label: "From", value: "Ann" },
      { label: "Subject", value: "Hi" },
    ]);
    const elements = [block, ...Array.from(block.querySelectorAll("div, span"))];

    // The block, 2 lines and their 2 labels and 2 values.
    expect(elements).toHaveLength(7);
    for (const el of elements) {
      const style = el.getAttribute("style") ?? "";
      const declared = (property: string): string | undefined =>
        style
          .split(";")
          .map((declaration) => declaration.trim())
          .find((declaration) => declaration.startsWith(`${property}:`))
          ?.slice(property.length + 1)
          .replace(" !important", "");

      expect(declared("display")).toMatch(/^(block|flex)$/);
      expect(declared("visibility")).toBe("visible");
      expect(declared("opacity")).toBe("1");
      expect(declared("position")).toBe("static");
      expect(declared("float")).toBe("none");
      expect(declared("clip")).toBe("auto");
      expect(declared("clip-path")).toBe("none");
      expect(declared("overflow")).toBe("visible");
      expect(declared("max-height")).toBe("none");
      expect(declared("height")).toBe("auto");
      expect(declared("transform")).toBe("none");
    }
  });
});

describe("prepareFrameForPrint", () => {
  const rows = [{ label: "From", value: "Ann" }];

  /** layout stubs the measurements happy-dom does not compute. */
  function layout(doc: Document, sizes: { clientWidth: number; scrollWidth: number; height: number }): void {
    Object.defineProperty(doc.documentElement, "clientWidth", { configurable: true, value: sizes.clientWidth });
    Object.defineProperty(doc.documentElement, "scrollWidth", { configurable: true, value: sizes.scrollWidth });
    doc.documentElement.getBoundingClientRect = () => ({ height: sizes.height }) as DOMRect;
  }

  it("sizes the frame to print width and its full content height, and puts it back", () => {
    const doc = parseFrame(`<body><p>Body</p></body>`);
    layout(doc, { clientWidth: 624, scrollWidth: 624, height: 2400.4 });
    const frame = frameWith(doc);
    frame.style.height = "300px";

    const restore = prepareFrameForPrint(frame, rows);

    expect(frame.style.width).toBe(printFrameWidth);
    // Not capped by the container, or a phone would measure the body at its own width.
    expect(frame.style.maxWidth).toBe("none");
    expect(frame.style.height).toBe("2401px");
    expect(doc.body.style.getPropertyValue("zoom")).toBe("");
    expect(doc.getElementById(printHeaderId)).not.toBeNull();
    expect(doc.getElementById(printStyleId)).not.toBeNull();

    restore();

    expect(frame.style.width).toBe("");
    expect(frame.style.maxWidth).toBe("");
    expect(frame.style.height).toBe("300px");
    expect(doc.getElementById(printHeaderId)).toBeNull();
    expect(doc.getElementById(printStyleId)).toBeNull();
  });

  it("zooms content wider than the page down to fit, never below the floor", () => {
    const wide = parseFrame(`<body><table></table></body>`);
    layout(wide, { clientWidth: 600, scrollWidth: 780, height: 900 });

    const restore = prepareFrameForPrint(frameWith(wide), rows);
    expect(Number(wide.body.style.getPropertyValue("zoom"))).toBeCloseTo(printFrameWidthPx / 780, 5);
    restore();
    expect(wide.body.style.getPropertyValue("zoom")).toBe("");

    const huge = parseFrame(`<body></body>`);
    layout(huge, { clientWidth: 600, scrollWidth: 6000, height: 900 });
    prepareFrameForPrint(frameWith(huge), rows);
    expect(Number(huge.body.style.getPropertyValue("zoom"))).toBe(0.4);
  });

  it("measures against the print width, not a root width the sender pinned", () => {
    const doc = parseFrame(`<body><table></table></body>`);
    // The sender's rule pins the root, so its own clientWidth lies.
    layout(doc, { clientWidth: 1, scrollWidth: 780, height: 900 });
    doc.documentElement.style.setProperty("width", "1px", "important");
    let widthWhileMeasuring = "";
    doc.documentElement.getBoundingClientRect = () => {
      widthWhileMeasuring = doc.documentElement.style.getPropertyValue("width");

      return { height: 900 } as DOMRect;
    };

    const restore = prepareFrameForPrint(frameWith(doc), rows);

    // Zoom comes from the fixed print width (a pinned 1px root would give 0.4).
    expect(Number(doc.body.style.getPropertyValue("zoom"))).toBeCloseTo(printFrameWidthPx / 780, 5);
    expect(widthWhileMeasuring).toBe("auto");
    // The sender's own width is back for the printer, and again after restore.
    expect(doc.documentElement.style.getPropertyValue("width")).toBe("1px");
    expect(doc.documentElement.style.getPropertyPriority("width")).toBe("important");
    restore();
    expect(doc.documentElement.style.getPropertyValue("width")).toBe("1px");
  });

  it("keeps images inside the page and folded-quote toggles off the paper", () => {
    const doc = parseFrame(`<body></body>`);
    layout(doc, { clientWidth: 600, scrollWidth: 600, height: 100 });

    prepareFrameForPrint(frameWith(doc), rows);

    const css = doc.getElementById(printStyleId)?.textContent ?? "";
    expect(css).toContain("max-width:100%");
    expect(css).toMatch(/\.velo-quote-fold\{display:none\}/);
  });

  it("does nothing, and restores nothing, when there is no frame document", () => {
    expect(() => prepareFrameForPrint(null, rows)()).not.toThrow();
    expect(() => prepareFrameForPrint(frameWith(null), rows)()).not.toThrow();
  });
});
