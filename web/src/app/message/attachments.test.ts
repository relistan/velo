import { describe, expect, it } from "vitest";
import {
  attachmentLabel,
  attachmentSize,
  closeLightbox,
  isImagePart,
  openLightbox,
  partDownloadURL,
  partURL,
  rawURL,
  type PartMeta,
} from "./attachments";

// The pure attachment helpers (017, plan §5): the URLs never trust a sender
// value, image detection is by declared type, and the lightbox state machine
// opens/closes deterministically.

const imagePart: PartMeta = {
  part: "1.2",
  filename: "photo.png",
  contentType: "image/png",
  size: 1234,
  inline: true,
};

describe("attachment helpers", () => {
  it("builds part URLs from the message id and cached part", () => {
    expect(partURL(7, "1.2")).toBe("/api/messages/7/parts/1.2");
    expect(partURL(7, "a/b")).toBe("/api/messages/7/parts/a%2Fb");
    expect(partDownloadURL(7, "1.2")).toBe("/api/messages/7/parts/1.2?download=1");
  });

  it("builds raw URLs with the download flag only when asked", () => {
    expect(rawURL(7, false)).toBe("/api/messages/7/raw");
    expect(rawURL(7, true)).toBe("/api/messages/7/raw?download=1");
  });

  it("detects image parts by declared type", () => {
    expect(isImagePart(imagePart)).toBe(true);
    expect(isImagePart({ ...imagePart, contentType: "application/pdf" })).toBe(false);
  });

  it("falls back to a safe label when the sender names nothing", () => {
    expect(attachmentLabel({ ...imagePart, filename: "" })).toBe("part-1-2");
    expect(attachmentLabel(imagePart)).toBe("photo.png");
  });

  it("formats attachment sizes for chips", () => {
    expect(attachmentSize(512)).toBe("512 B");
    expect(attachmentSize(219136)).toBe("214 KB");
    expect(attachmentSize(3 * 1024 * 1024)).toBe("3.0 MB");
  });

  it("opens and closes the lightbox", () => {
    const open = openLightbox(imagePart);
    expect(open.open).toBe(true);
    expect(open.part).toBe(imagePart);
    expect(closeLightbox().open).toBe(false);
  });
});
