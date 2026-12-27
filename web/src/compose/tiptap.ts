// The TipTap editor wrapper (026, SPEC §15.1, §15.5, TESTING §5.1, §12.3). This
// module is imported dynamically on first compose so the app-shell bundle stays
// inside the §15.10 budget and only the editor tests pay TipTap's cost. It owns
// the Editor class and extensions; the DOM-facing component lives in Editor.tsx.
import { Editor } from "@tiptap/core";
import { closeHistory } from "@tiptap/pm/history";
import StarterKit from "@tiptap/starter-kit";
import { Color, FontSize, TextStyle } from "@tiptap/extension-text-style";

/** editorExtensions is StarterKit (which now bundles link and underline) plus text style. */
export function editorExtensions(): unknown[] {
  return [
    StarterKit.configure({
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

export { Editor };
