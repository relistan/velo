import type { JSX } from "preact";
import { useEffect, useLayoutEffect, useRef, useState } from "preact/hooks";
import type { Editor } from "./tiptap";
import { strings } from "../app/strings";
import { fromWire, toWire } from "./lines";
import { carriageParseOptions, plainCarriage, plainText } from "./plain";
import "./compose.css";

// The rich editor host (026, SPEC §15.5, TESTING §5.1/§12.3). It lazy-loads the
// TipTap module on mount so the app shell never pays its cost, creates the
// Editor, and reports HTML changes up. The formatting bar drives the editor
// through runCommand, keeping the bar a thin, testable surface.
//
// Content can arrive after mount: a reply/forward fetches the sanitized original
// and calls store.seedQuote once it lands. The editor therefore watches its
// initialHtml prop and applies later changes with setContent (guarded against
// echoing the editor's own onUpdate), so the seeded quote actually renders.

/** EditorCommand is one formatting action the bar dispatches. */
export type EditorCommand =
  | "bold"
  | "italic"
  | "underline"
  | "bulletList"
  | "orderedList"
  | "quote"
  | "unlink"
  | "indent"
  | "outdent"
  | "clear"
  | "color"
  | "fontSize"
  | "link"
  | "focusStart";

/** EditorProps are the editor host's inputs. */
export interface EditorProps {
  /** initialHtml is the seeded body (quote/forward block, or typed text). */
  readonly initialHtml: string;
  /** onChange reports the editor's current HTML after every keystroke. */
  readonly onChange: (html: string) => void;
  /** plain disables formatting (plain-text mode). */
  readonly plain: boolean;
  /** onReady receives a command runner once the editor exists. */
  readonly onReady?: (run: (command: EditorCommand, value?: string) => void) => void;
}

/** ComposeEditor mounts the TipTap editor and its formatting bar. */
export function ComposeEditor(props: EditorProps): JSX.Element {
  const { initialHtml, onChange, plain, onReady } = props;
  const hostRef = useRef<HTMLDivElement | null>(null);
  const editorRef = useRef<Editor | null>(null);
  const tiptapRef = useRef<typeof import("./tiptap") | null>(null);
  const [ready, setReady] = useState(false);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;

  // lastApplied is the HTML the editor last held (from mount or setContent); it
  // lets the sync effect tell an external seed from the editor's own keystrokes.
  const lastApplied = useRef(initialHtml);
  const htmlRef = useRef(initialHtml);
  htmlRef.current = initialHtml;

  // A window that opens plain creates the editor when rich mode is first shown.
  // After that the editor and its host stay mounted, hidden while plain, so the
  // document and undo history survive the toggle.
  const richShown = useRef(!plain);
  richShown.current ||= !plain;

  useEffect(() => {
    if (!richShown.current) {
      return;
    }

    let disposed = false;

    void import("./tiptap").then((mod) => {
      if (disposed || hostRef.current === null) {
        return;
      }

      tiptapRef.current = mod;
      lastApplied.current = htmlRef.current;

      const editor = new mod.Editor({
        element: hostRef.current,
        extensions: mod.editorExtensions() as never,
        content: fromWire(lastApplied.current),
        parseOptions: carriageParseOptions(lastApplied.current),
        editorProps: {
          ...mod.editorOptions.editorProps,
          attributes: { "aria-label": strings.compose.body },
        },
        onUpdate: ({ editor: e }) => {
          const html = toWire(e.getHTML());
          lastApplied.current = html;
          onChangeRef.current(html);
        },
      });

      editorRef.current = editor;
      setReady(true);
      onReady?.((command, value) => runCommand(editor, command, value));
    });

    return () => {
      disposed = true;
      editorRef.current?.destroy();
      editorRef.current = null;
    };
    // richShown only ever goes false to true, so this creates one editor; the
    // effect below applies later external content.
  }, [richShown.current]);

  // Apply a later external body (a reply/forward quote seed, or text typed in
  // plain mode, applied on return to rich). Skip when the value is already what
  // the editor holds, so a plain toggle or keystroke echo does not reset the
  // caret.
  //
  // This must be a layout effect. A passive effect flushes after the next frame
  // (or 100 ms), so a keystroke typed in between makes lastApplied newer than
  // the prop this render captured; the stale prop then looked like an external
  // seed and setContent rewound the editor, dropping characters. A layout effect
  // runs synchronously in the commit, so it compares against lastApplied before
  // the passive-effect flush window in which that input could land.
  useLayoutEffect(() => {
    const editor = editorRef.current;
    const mod = tiptapRef.current;
    if (editor === null || mod === null || plain || initialHtml === lastApplied.current) {
      return;
    }

    lastApplied.current = initialHtml;
    mod.replaceContent(editor, fromWire(initialHtml), carriageParseOptions(initialHtml));
  }, [initialHtml, ready, plain]);

  return (
    <div class={plain ? "compose-editor compose-editor--plain" : "compose-editor"} aria-busy={ready ? "false" : "true"}>
      {plain ? <PlainEditor initialHtml={initialHtml} onChange={onChange} /> : null}
      <div ref={hostRef} class="compose-editor__rich" hidden={plain} />
      {!ready && !plain ? <p class="compose-editor__loading">{strings.compose.editorLoading}</p> : null}
    </div>
  );
}

/** PlainEditor is the plain-text fallback: a textarea carrying the message text. */
function PlainEditor(props: { readonly initialHtml: string; readonly onChange: (html: string) => void }): JSX.Element {
  const [text, setText] = useState(() => plainText(props.initialHtml));

  useEffect(() => {
    setText(plainText(props.initialHtml));
  }, [props.initialHtml]);

  return (
    <textarea
      class="compose-editor__plain"
      aria-label={strings.compose.body}
      value={text}
      onInput={(ev) => {
        const value = (ev.currentTarget as HTMLTextAreaElement).value;
        setText(value);
        props.onChange(plainCarriage(value));
      }}
    />
  );
}

/** runCommand maps one bar action onto the real ProseMirror command. */
export function runCommand(editor: Editor, command: EditorCommand, value?: string): void {
  // TipTap's focus command waits for a frame, and building a chain runs it.
  if (command === "focusStart") {
    editor.commands.setTextSelection(0);
    editor.view.focus();
    editor.commands.scrollIntoView();
    return;
  }

  const chain = editor.chain().focus();

  switch (command) {
    case "bold":
      chain.toggleBold().run();
      break;
    case "italic":
      chain.toggleItalic().run();
      break;
    case "underline":
      chain.toggleUnderline().run();
      break;
    case "bulletList":
      chain.toggleBulletList().run();
      break;
    case "orderedList":
      chain.toggleOrderedList().run();
      break;
    case "quote":
      chain.toggleBlockquote().run();
      break;
    case "unlink":
      chain.unsetLink().run();
      break;
    case "color":
      chain.setColor(value ?? "").run();
      break;
    case "fontSize":
      chain.setFontSize(value ?? "").run();
      break;
    case "link":
      if (value !== undefined && value !== "") {
        chain.setLink({ href: value }).run();
      }
      break;
    case "indent":
      // TipTap ships no paragraph indent; sinking a list item is the common
      // Gmail indent case (§15.5), noted as a simpler equivalent (plan §3).
      chain.sinkListItem("listItem").run();
      break;
    case "outdent":
      chain.liftListItem("listItem").run();
      break;
    case "clear":
      chain.unsetAllMarks().clearNodes().run();
      break;
  }
}
