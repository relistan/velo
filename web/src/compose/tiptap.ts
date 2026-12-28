// The TipTap editor wrapper (026, SPEC §15.1, §15.5, TESTING §5.1, §12.3). This
// module is imported dynamically on first compose so the app-shell bundle stays
// inside the §15.10 budget and only the editor tests pay TipTap's cost. It owns
// the Editor class and extensions; the DOM-facing component lives in Editor.tsx.
import { createDocument, Editor, type EditorOptions } from "@tiptap/core";
import { closeHistory } from "@tiptap/pm/history";
import Paragraph from "@tiptap/extension-paragraph";
import { AllSelection, TextSelection } from "@tiptap/pm/state";
import StarterKit from "@tiptap/starter-kit";
import { Color, FontSize, TextStyle } from "@tiptap/extension-text-style";
import { Fragment, Slice } from "@tiptap/pm/model";
import { dropEmptyDivs } from "./lines";

const blockSelector = "address,blockquote,div,dl,h1,h2,h3,h4,h5,h6,hr,ol,p,pre,table,ul";

// Enter starts a new line, not a spaced paragraph (SPEC §15.5): a line is a
// <div>. A <p> arriving in quoted or pasted HTML keeps its spacing, but the
// lines typed after it do not inherit it.
const Line = Paragraph.extend({
  addAttributes() {
    return { spaced: { default: false, keepOnSplit: false, rendered: false } };
  },

  parseHTML() {
    return [
      { tag: "p", attrs: { spaced: true } },
      // A wrapper <div> is not a line; its own blocks are.
      { tag: "div", getAttrs: (el) => (el.querySelector(blockSelector) === null ? null : false) },
    ];
  },

  renderHTML({ node, HTMLAttributes }) {
    return [node.attrs["spaced"] === true ? "p" : "div", HTMLAttributes, 0];
  },
});

/** editorOptions keeps one newline equal to one line through the clipboard. */
export const editorOptions = {
  editorProps: {
    // TipTap's serializer also separates lists, items and quotes, adding blank lines.
    clipboardTextSerializer: (slice) =>
      slice.content.textBetween(0, slice.content.size, "\n", (leaf) => (leaf.type.name === "hardBreak" ? "\n" : "")),
    // ProseMirror's own parser merges consecutive newlines, losing blank lines.
    clipboardTextParser: (text, context, _plain, view) => {
      const { schema } = view.state;
      const lines = text.split(/\r\n|\r|\n/).map((line) =>
        schema.nodes["paragraph"]!.create(null, line === "" ? null : schema.text(line, context.marks())));

      return new Slice(Fragment.from(lines), 1, 1);
    },
    // The paste parser already ignores a block's last <br>, so fromWire would
    // drop a second line. data-pm-slice marks the editor's own clipboard HTML.
    transformPastedHTML: (html) => (html.includes("data-pm-slice") ? html : dropEmptyDivs(html)),
  },
} satisfies Partial<EditorOptions>;

/** editorExtensions is StarterKit (which now bundles link and underline) plus text style. */
export function editorExtensions(): unknown[] {
  return [
    Line,
    StarterKit.configure({
      paragraph: false,
      link: { openOnClick: false, autolink: true },
      underline: {},
    }),
    TextStyle,
    Color,
    FontSize,
  ];
}

/** replaceContent swaps in external HTML, unreported, as an undo step of its own. */
export function replaceContent(editor: Editor, html: string, parseOptions: { preserveWhitespace?: "full" }): void {
  editor.view.dispatch(closeHistory(editor.state.tr));
  editor.commands.setContent(html, { emitUpdate: false, parseOptions });
  editor.view.dispatch(closeHistory(editor.state.tr));
}

/** appendContent adds external HTML at the end, leaving the caret and undo history alone. */
export function appendContent(editor: Editor, html: string): void {
  // Parsed as setContent would: insertContentAt rejects an empty original's blockquote.
  const added = createDocument(html, editor.schema).content;
  const { doc, selection, storedMarks } = editor.state;
  const tr = editor.state.tr
    .insert(doc.content.size, added)
    .setMeta("addToHistory", false)
    .setMeta("preventUpdate", true);

  // A select-all would otherwise grow to take in the quote, and the next key replace it.
  if (selection instanceof AllSelection) {
    tr.setSelection(TextSelection.between(tr.doc.resolve(0), tr.doc.resolve(doc.content.size)));
  }

  editor.view.dispatch(tr);
  // Formatting switched on at the caret survives. It is restored afterwards
  // because the trailing-paragraph plugin appends a step that clears it.
  editor.view.dispatch(editor.state.tr.setStoredMarks(storedMarks));
}

export { Editor };
