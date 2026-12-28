import { cleanup, fireEvent, render, waitFor } from "@testing-library/preact";
import { afterEach, describe, expect, it, vi } from "vitest";
import { ComposeEditor } from "./Editor";
import type { Editor } from "./tiptap";

async function mount(initialHtml: string) {
  const onChange = vi.fn<(html: string) => void>();
  render(<ComposeEditor initialHtml={initialHtml} seeded={null} plain={false} onChange={onChange} />);
  const editor = await waitFor(() => {
    const el = document.querySelector(".ProseMirror") as (HTMLElement & { editor?: Editor }) | null;
    if (el?.editor === undefined) {
      throw new Error("editor not mounted yet");
    }

    return el.editor;
  });
  editor.commands.focus("start");

  return { editor, html: () => onChange.mock.lastCall?.[0] };
}

const enter = (editor: Editor): void => {
  fireEvent.keyDown(editor.view.dom, { key: "Enter" });
};

describe("ComposeEditor line breaks (SPEC §15.5)", () => {
  afterEach(cleanup);

  it("starts one new line per Enter, not a paragraph", async () => {
    const { editor, html } = await mount("<div><br></div>");

    editor.commands.insertContent("a");
    enter(editor);
    enter(editor);
    editor.commands.insertContent("b");

    expect(html()).toBe("<div>a</div><div><br></div><div>b</div>");
  });

  it("shows a stored empty line as one line, not two", async () => {
    const { editor } = await mount('<div><br></div><div class="gmail_quote"><div>On x</div></div>');

    expect(editor.getHTML()).toBe("<div></div><div>On x</div>");
  });

  it("keeps a quoted paragraph but does not continue its spacing", async () => {
    const { editor, html } = await mount("<p>quoted</p>");

    editor.commands.focus("end");
    enter(editor);
    editor.commands.insertContent("mine");

    expect(html()).toBe("<p>quoted</p><div>mine</div>");
  });

  it("makes a list item on Enter and leaves the list on an empty one", async () => {
    const { editor, html } = await mount("<ul><li><div>one</div></li></ul>");

    editor.commands.setTextSelection(6);
    enter(editor);
    editor.commands.insertContent("two");
    enter(editor);
    enter(editor);
    editor.commands.insertContent("after");

    expect(html()).toBe("<ul><li><div>one</div></li><li><div>two</div></li></ul><div>after</div><div><br></div>");
  });

  it("pastes plain text one line per newline, keeping blank lines", async () => {
    const { editor, html } = await mount("<div><br></div>");

    editor.view.pasteText("a\r\nb\n\nc");

    expect(html()).toBe("<div>a</div><div>b</div><div><br></div><div>c</div>");
  });

  it.each([
    ["<div><br></div>", "<div><br></div>"],
    ["<div>a<br></div>", "<div>a</div>"],
    ["<div>a<br><br></div><div>b</div>", "<div>a<br><br></div><div>b</div>"],
    ["<div></div><div>a</div>", "<div>a</div>"],
  ])("pastes HTML %s with the lines a browser draws", async (pasted, expected) => {
    const { editor, html } = await mount("<div><br></div>");

    editor.view.pasteHTML(pasted);
    editor.commands.insertContentAt(0, "<div>top</div>");

    expect(html()).toBe(`<div>top</div>${expected}`);
  });

  it("copies lists and quotes without blank lines between their lines", async () => {
    const { editor } = await mount(
      "<div>a</div><ul><li><div>b</div></li><li><div>c</div></li></ul><blockquote><div>d</div></blockquote><div><br></div><div>e<br>f</div>",
    );

    editor.commands.selectAll();
    const data = new DataTransfer();
    fireEvent.copy(editor.view.dom, { clipboardData: data });

    expect(data.getData("text/plain")).toBe("a\nb\nc\nd\n\ne\nf");
  });

  it("copies lines separated by a single newline", async () => {
    const { editor } = await mount("<div>a</div><div>b</div>");

    editor.commands.selectAll();

    expect(editor.view.serializeForClipboard(editor.state.selection.content()).dom.childNodes).toHaveLength(2);
    const data = new DataTransfer();
    fireEvent.copy(editor.view.dom, { clipboardData: data });
    expect(data.getData("text/plain")).toBe("a\nb");
  });
});
