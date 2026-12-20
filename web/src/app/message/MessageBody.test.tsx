import { act, fireEvent, render, screen, waitFor } from "@testing-library/preact";
import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { FakeClock } from "../../testing/FakeClock";
import { spinnerDelayMs } from "../loading/useDelayedFlag";
import { MessageBody } from "./MessageBody";
import {
  foldQuotes,
  frameError,
  frameSandbox,
  frameSrc,
  hiddenImageCount,
  quoteFoldClass,
  releaseDocumentHeight,
} from "./frame";
import { strings } from "../strings";

// The message body frame tests (016, plan §5). They prove the exact sandbox
// attribute has no allow-scripts, that the server's marker document drives the
// hidden-images banner, that consent reloads with ?images=1, that "always from"
// POSTs then reloads, and that the fake records the allowlist call. Frame sizing
// and browser sandboxing are 018/037.

/** parseFrame builds a Document from a frame-document string, the stub the test
 * hands the component in place of a real same-origin frame body. */
function parseFrame(html: string): Document {
  return new DOMParser().parseFromString(html, "text/html");
}

/** stubFrameBody installs a parsed document as the iframe's contentDocument, so
 * the component's onload marker read sees a server-shaped body. */
function stubFrameBody(frame: HTMLIFrameElement, html: string): void {
  Object.defineProperty(frame, "contentDocument", {
    configurable: true,
    get: () => parseFrame(html),
  });
}

const hiddenBody = `<body data-velo-message="1" data-velo-hidden-images="3"></body>`;

function renderBody(
  api: FakeApi,
  imagesSetting: "ask" | "always" = "ask",
  onSignedOut = () => undefined,
  clock: FakeClock = new FakeClock(),
) {
  return render(
    <MessageBody
      api={api}
      clock={clock}
      imagesSetting={imagesSetting}
      messageId={7}
      sender={"ann" + "@" + "example.test"}
      onSignedOut={onSignedOut}
    />,
  );
}

describe("frame helpers", () => {
  it("builds the frame URL with images only when shown", () => {
    expect(frameSrc(7, "hidden")).toBe("/api/messages/7/html");
    expect(frameSrc(7, "shown")).toBe("/api/messages/7/html?images=1");
  });

  it("never puts allow-scripts in the sandbox attribute", () => {
    expect(frameSandbox).not.toContain("allow-scripts");
    expect(frameSandbox).toContain("allow-same-origin");
  });

  it("reads the server markers and ignores malformed values", () => {
    expect(hiddenImageCount(parseFrame(hiddenBody))).toBe(3);
    expect(hiddenImageCount(parseFrame(`<body data-velo-hidden-images="oops"></body>`))).toBe(0);
    expect(frameError(parseFrame(`<body data-velo-error="not-found"></body>`))).toBe("not-found");
    expect(frameError(parseFrame(hiddenBody))).toBeNull();
  });
});

describe("document height release (velo-bm9)", () => {
  // Real mail (a Zillow alert, an An Post notice, a Thuisbezorgd order) carries
  // html{height:100%}, some with !important and some on body too. Pinned to the
  // viewport, the document measures as the frame's own height, so the frame
  // never grows past its first 120px and shows a thin slice of the header.
  const pinned = `<html><head><style>html,body{height:100% !important;min-height:100%}</style></head>
    <body data-velo-message="1"><p>Whole message</p></body></html>`;

  it("overrides sender height rules on html and body with important inline values", () => {
    const doc = parseFrame(pinned);

    releaseDocumentHeight(doc);

    for (const el of [doc.documentElement, doc.body]) {
      expect(el.style.getPropertyValue("height")).toBe("auto");
      expect(el.style.getPropertyPriority("height")).toBe("important");
      expect(el.style.getPropertyValue("min-height")).toBe("0px");
      expect(el.style.getPropertyPriority("min-height")).toBe("important");
    }
  });

  it("tolerates a missing document", () => {
    expect(() => releaseDocumentHeight(null)).not.toThrow();
  });

  it("sizes the frame to the content of a height:100% message", () => {
    renderBody(new FakeApi());
    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;

    // A stub layout: while the document is pinned it measures as the 120px
    // viewport; once its height is released it measures its content.
    const doc = parseFrame(pinned);
    const contentHeight = 1840;
    doc.documentElement.getBoundingClientRect = () =>
      ({ height: doc.documentElement.style.getPropertyValue("height") === "auto" ? contentHeight : 120 }) as DOMRect;
    Object.defineProperty(frame, "contentDocument", { configurable: true, get: () => doc });

    fireEvent.load(frame);

    expect(frame.style.height).toBe(`${contentHeight}px`);
  });
});

describe("quote folding (038)", () => {
  const quotedBody = `<body data-velo-message="1">
    <div><p>Newest reply text</p>
      <div class="velo-quote"><blockquote>Old quoted history</blockquote></div>
    </div>
  </body>`;

  it("folds each velo-quote root behind a toggle and reveals it on click", () => {
    const doc = parseFrame(quotedBody);

    expect(foldQuotes(doc)).toBe(1);

    const quote = doc.querySelector("div.velo-quote") as HTMLElement;
    expect(quote.hidden).toBe(true);

    const toggle = doc.querySelector(`.${quoteFoldClass}`) as HTMLButtonElement;
    expect(toggle).toBeTruthy();
    expect(toggle.getAttribute("aria-expanded")).toBe("false");

    toggle.click();
    expect(quote.hidden).toBe(false);
    expect(toggle.getAttribute("aria-expanded")).toBe("true");

    // The newest reply text stays outside the folded root, so it is unaffected.
    expect(doc.body.textContent).toContain("Newest reply text");
  });

  it("leaves a quote-less body unchanged", () => {
    const doc = parseFrame(`<body data-velo-message="1"><p>Just text</p></body>`);

    expect(foldQuotes(doc)).toBe(0);
    expect(doc.querySelector(`.${quoteFoldClass}`)).toBeNull();
  });

  it("is idempotent: a second load pass folds nothing twice", () => {
    const doc = parseFrame(quotedBody);
    foldQuotes(doc);
    expect(foldQuotes(doc)).toBe(0);
    expect(doc.querySelectorAll(`.${quoteFoldClass}`)).toHaveLength(1);
  });
});

describe("MessageBody", () => {
  it("renders a script-less sandboxed frame with the message URL", () => {
    renderBody(new FakeApi());

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    expect(frame.getAttribute("sandbox")).toBe(frameSandbox);
    expect(frame.getAttribute("sandbox")).not.toContain("allow-scripts");
    expect(frame.getAttribute("referrerpolicy")).toBe("no-referrer");
    expect(frame.getAttribute("src")).toBe("/api/messages/7/html");
  });

  it("shows the hidden-images banner from the frame marker", () => {
    renderBody(new FakeApi());

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, hiddenBody);
    fireEvent.load(frame);

    expect(screen.getByText(strings.message.imagesHidden)).toBeTruthy();
    expect(screen.getByText(strings.message.displayImages)).toBeTruthy();
  });

  it("reloads with ?images=1 when the user displays images", () => {
    renderBody(new FakeApi());

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, hiddenBody);
    fireEvent.load(frame);

    fireEvent.click(screen.getByText(strings.message.displayImages));

    const reloaded = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    expect(reloaded.getAttribute("src")).toBe("/api/messages/7/html?images=1");
  });

  it("POSTs the allowlist then reloads when always-from is chosen", async () => {
    const api = new FakeApi();
    renderBody(api);

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, hiddenBody);
    fireEvent.load(frame);

    fireEvent.click(screen.getByText(/Always display images from/));

    await waitFor(() => {
      expect(api.senderCalls()).toEqual([{ kind: "add", addr: "ann" + "@" + "example.test" }]);
    });

    const reloaded = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    expect(reloaded.getAttribute("src")).toBe("/api/messages/7/html?images=1");
  });

  it("requests images first when the setting is always", () => {
    renderBody(new FakeApi(), "always");

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    expect(frame.getAttribute("src")).toBe("/api/messages/7/html?images=1");
  });

  it("surfaces an error marker as text", () => {
    renderBody(new FakeApi());

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, `<body data-velo-error="not-found"></body>`);
    fireEvent.load(frame);

    const alert = screen.getByRole("alert");
    expect(alert.textContent).toBe(strings.message.showImagesError);
  });

  it("calls the signed-out hook when always-from answers signed_out", async () => {
    const api = new FakeApi();
    // Force the add to fail signed_out by scripting via the onSessionError path
    // is not available; instead replace the method for this test instance.
    api.addSenderImages = async () => {
      const err = { status: 401, code: "signed_out", message: "" };
      throw err;
    };

    let signedOut = false;
    renderBody(api, "ask", () => {
      signedOut = true;
    });

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, hiddenBody);
    fireEvent.load(frame);

    fireEvent.click(screen.getByText(/Always display images from/));

    await waitFor(() => {
      expect(signedOut).toBe(true);
    });

    // It did not reload to show images after a signed-out refusal.
    const after = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    expect(after.getAttribute("src")).toBe("/api/messages/7/html");
  });
});

describe("MessageBody loading (velo-3xm)", () => {
  it("shows no spinner for a body that loads within the delay", () => {
    const clock = new FakeClock();
    renderBody(new FakeApi(), "ask", () => undefined, clock);

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    act(() => clock.advance(spinnerDelayMs - 1));
    stubFrameBody(frame, `<body data-velo-message="1"></body>`);
    fireEvent.load(frame);

    act(() => clock.advance(spinnerDelayMs * 5));
    expect(screen.queryByRole("status")).toBeNull();
    expect(clock.pending()).toBe(0);
  });

  it("shows a busy spinner after the delay and removes it when the body arrives", () => {
    const clock = new FakeClock();
    const { container } = renderBody(new FakeApi(), "ask", () => undefined, clock);
    const root = container.querySelector(".message-body");
    expect(root?.getAttribute("aria-busy")).toBe("true");
    expect(screen.queryByRole("status")).toBeNull();

    act(() => clock.advance(spinnerDelayMs));
    expect(screen.getByRole("status").textContent).toBe(strings.message.loading);

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, `<body data-velo-message="1"></body>`);
    fireEvent.load(frame);

    expect(screen.queryByRole("status")).toBeNull();
    expect(root?.getAttribute("aria-busy")).toBe("false");
  });

  it("clears the spinner even when the loaded frame cannot be read", () => {
    const clock = new FakeClock();
    renderBody(new FakeApi(), "ask", () => undefined, clock);
    act(() => clock.advance(spinnerDelayMs));
    expect(screen.queryByRole("status")).not.toBeNull();

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    Object.defineProperty(frame, "contentDocument", { configurable: true, get: () => null });
    fireEvent.load(frame);

    expect(screen.queryByRole("status")).toBeNull();
  });

  it("starts a fresh delayed spinner when images are displayed and the frame reloads", () => {
    const clock = new FakeClock();
    renderBody(new FakeApi(), "ask", () => undefined, clock);

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, hiddenBody);
    fireEvent.load(frame);
    expect(clock.pending()).toBe(0);

    // The hidden-images banner is also a status region, so match the label.
    fireEvent.click(screen.getByText(strings.message.displayImages));
    expect(screen.queryByText(strings.message.loading)).toBeNull();
    expect(clock.pending()).toBe(1);

    act(() => clock.advance(spinnerDelayMs));
    expect(screen.queryByText(strings.message.loading)).not.toBeNull();
  });

  it("offers a retry on a failed body that reloads the frame", () => {
    const clock = new FakeClock();
    renderBody(new FakeApi(), "ask", () => undefined, clock);

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, `<body data-velo-error="not-found"></body>`);
    fireEvent.load(frame);

    expect(screen.getByRole("alert").textContent).toBe(strings.message.showImagesError);
    expect(screen.queryByRole("status")).toBeNull();

    fireEvent.click(screen.getByRole("button", { name: strings.message.retry }));

    // The error is gone, a fresh frame is loading, and its spinner is delayed.
    expect(screen.queryByRole("alert")).toBeNull();
    expect(screen.queryByRole("button", { name: strings.message.retry })).toBeNull();
    const reloaded = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    expect(reloaded).not.toBe(frame);
    expect(reloaded.getAttribute("src")).toBe("/api/messages/7/html");
    expect(screen.queryByRole("status")).toBeNull();

    act(() => clock.advance(spinnerDelayMs));
    expect(screen.getByRole("status").textContent).toBe(strings.message.loading);

    stubFrameBody(reloaded, `<body data-velo-message="1"></body>`);
    fireEvent.load(reloaded);
    expect(screen.queryByRole("status")).toBeNull();
    expect(screen.queryByRole("alert")).toBeNull();
  });

  it("offers no retry for a body that loaded", () => {
    renderBody(new FakeApi());

    const frame = screen.getByTitle(strings.message.iframeTitle) as HTMLIFrameElement;
    stubFrameBody(frame, hiddenBody);
    fireEvent.load(frame);

    expect(screen.queryByRole("button", { name: strings.message.retry })).toBeNull();
  });
});
