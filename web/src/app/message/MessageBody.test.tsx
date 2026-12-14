import { fireEvent, render, screen, waitFor } from "@testing-library/preact";
import { describe, expect, it } from "vitest";
import { FakeApi } from "../../testing/FakeApi";
import { MessageBody } from "./MessageBody";
import { frameError, frameSandbox, frameSrc, hiddenImageCount } from "./frame";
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

function renderBody(api: FakeApi, imagesSetting: "ask" | "always" = "ask", onSignedOut = () => undefined) {
  return render(
    <MessageBody
      api={api}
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
