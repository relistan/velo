import { fireEvent, render, screen } from "@testing-library/preact";
import { describe, expect, it } from "vitest";
import { strings } from "../strings";
import { AttachmentList } from "./AttachmentList";
import { RawLinks } from "./RawLinks";
import { Lightbox } from "./Lightbox";
import { isPDFPart, partDownloadURL, partURL, previewURL, rawURL, type PartMeta } from "./attachments";

// The lightbox and attachments affordance (017, plan §5): an image part uses the
// part helper URL, never a sender URL; Escape and the backdrop close it; the raw
// download helpers appear.

const imagePart: PartMeta = {
  part: "1.2",
  filename: "photo.png",
  contentType: "image/png",
  size: 1234,
  inline: true,
};

const pdfPart: PartMeta = {
  part: "1.3",
  filename: "report.pdf",
  contentType: "application/pdf",
  size: 4321,
  inline: false,
};

describe("Lightbox", () => {
  it("shows the part helper URL and closes on Escape", () => {
    let closed = false;
    render(<Lightbox messageId={7} part={imagePart} onClose={() => (closed = true)} />);

    const img = screen.getByRole("img") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe(partURL(7, imagePart.part));
    expect(img.getAttribute("src")).not.toContain("sender");

    fireEvent.keyDown(document, { key: "Escape" });
    expect(closed).toBe(true);
  });

  it("closes on a backdrop click", () => {
    let closed = false;
    render(<Lightbox messageId={7} part={imagePart} onClose={() => (closed = true)} />);

    fireEvent.click(screen.getByLabelText(strings.message.closeLightbox));
    expect(closed).toBe(true);
  });
});

describe("AttachmentList", () => {
  it("previews an image part in the lightbox", () => {
    render(<AttachmentList messageId={7} parts={[imagePart, pdfPart]} />);

    fireEvent.click(screen.getByText(strings.message.openImage));

    const img = screen.getByRole("img") as HTMLImageElement;
    expect(img.getAttribute("src")).toBe(partURL(7, "1.2"));

    const downloads = screen.getAllByText(strings.message.downloadAttachment) as HTMLAnchorElement[];
    expect(downloads[0]!.getAttribute("href")).toBe(partDownloadURL(7, "1.2"));
    expect(downloads[0]!.hasAttribute("download")).toBe(true);
  });

  it("links a non-image part via the helper", () => {
    render(<AttachmentList messageId={7} parts={[pdfPart]} />);

    const download = screen.getByText(strings.message.downloadAttachment) as HTMLAnchorElement;
    expect(download.getAttribute("href")).toBe(partDownloadURL(7, "1.3"));
  });

  it("links the raw message via the helpers, with no attachments needed", () => {
    render(<RawLinks messageId={7} />);

    const original = screen.getByText(strings.message.showOriginal) as HTMLAnchorElement;
    expect(original.getAttribute("href")).toBe(rawURL(7, false));

    const eml = screen.getByText(strings.message.downloadMessage) as HTMLAnchorElement;
    expect(eml.getAttribute("href")).toBe(rawURL(7, true));
    expect(eml.hasAttribute("download")).toBe(true);
  });

  it("offers Preview for a PDF and opens the viewer overlay", () => {
    render(<AttachmentList messageId={7} parts={[pdfPart]} />);

    fireEvent.click(screen.getByText(strings.message.previewPDF));

    const frame = screen.getByTitle("report.pdf") as HTMLIFrameElement;
    // A plain iframe (no sandbox attribute): Chromium refuses its PDF viewer in
    // a sandbox-attribute frame, so the response CSP is the sandbox (038).
    expect(frame.hasAttribute("sandbox")).toBe(false);
    expect(frame.getAttribute("src")).toBe(previewURL(7, "1.3"));
    expect(frame.getAttribute("src")).toContain("?preview=1");
  });

  it("shows a download fallback when the PDF viewer fails", () => {
    render(<AttachmentList messageId={7} parts={[pdfPart]} />);

    fireEvent.click(screen.getByText(strings.message.previewPDF));
    fireEvent.error(screen.getByTitle("report.pdf"));

    expect(screen.getByText(strings.message.pdfPreviewFallback)).toBeTruthy();
    const links = screen.getAllByText(strings.message.downloadAttachment) as HTMLAnchorElement[];
    expect(links.every((link) => link.getAttribute("href") === partDownloadURL(7, "1.3"))).toBe(true);
  });

  it("keeps a non-PDF, non-image part download-only and off the viewer", () => {
    const textPart: PartMeta = { part: "1.4", filename: "notes.txt", contentType: "text/plain", size: 9, inline: false };
    render(<AttachmentList messageId={7} parts={[textPart]} />);

    expect(screen.queryByText(strings.message.previewPDF)).toBeNull();
    expect(isPDFPart(textPart)).toBe(false);
    expect(isPDFPart(pdfPart)).toBe(true);
  });
});
