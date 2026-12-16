import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import type { Editor } from "./tiptap";
import { strings } from "../app/strings";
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
  | "link";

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
  const [ready, setReady] = useState(false);
  const onChangeRef = useRef(onChange);
  onChangeRef.current = onChange;

  // lastApplied is the HTML the editor last held (from mount or setContent); it
  // lets the sync effect tell an external seed from the editor's own keystrokes.
  const lastApplied = useRef(initialHtml);
  const plainRef = useRef(plain);
  plainRef.current = plain;

  useEffect(() => {
    let disposed = false;

    void import("./tiptap").then((mod) => {
      if (disposed || hostRef.current === null) {
        return;
      }

      const editor = new mod.Editor({
        element: hostRef.current,
        extensions: mod.editorExtensions() as never,
        content: lastApplied.current,
        onUpdate: ({ editor: e }) => {
          const html = e.getHTML();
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
    // Mount-time inputs only; the editor owns content after and the effect
    // below applies later external seeds.
  }, []);

  // Apply a later external body (reply/forward quote seed). Skip when the value
  // is already what the editor holds, so a plain toggle or keystroke echo does
  // not reset the caret. emitUpdate:false keeps this from re-reporting upward.
  useEffect(() => {
    const editor = editorRef.current;
    if (editor === null || initialHtml === lastApplied.current) {
      return;
    }

    lastApplied.current = initialHtml;
    editor.commands.setContent(initialHtml, { emitUpdate: false });
  }, [initialHtml, ready]);

  return (
    <div class={plain ? "compose-editor compose-editor--plain" : "compose-editor"} aria-busy={ready ? "false" : "true"}>
      {plain ? (
        <PlainEditor initialHtml={initialHtml} onChange={onChange} />
      ) : (
        <div ref={hostRef} class="compose-editor__rich" aria-label={strings.compose.body} />
      )}
      {!ready && !plain ? <p class="compose-editor__loading">{strings.compose.editorLoading}</p> : null}
    </div>
  );
}

/** PlainEditor is the plain-text fallback: a textarea carrying the message text. */
function PlainEditor(props: { readonly initialHtml: string; readonly onChange: (html: string) => void }): JSX.Element {
  const [text, setText] = useState(props.initialHtml);

  useEffect(() => {
    setText(props.initialHtml);
  }, [props.initialHtml]);

  return (
    <textarea
      class="compose-editor__plain"
      aria-label={strings.compose.body}
      value={text}
      onInput={(ev) => {
        const value = (ev.currentTarget as HTMLTextAreaElement).value;
        setText(value);
        props.onChange(value === "" ? "" : `<p>${escapeHTML(value).replace(/\n/g, "<br>")}</p>`);
      }}
    />
  );
}

/** escapeHTML escapes the five HTML-significant characters. */
function escapeHTML(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&#34;")
    .replace(/'/g, "&#39;");
}

/** runCommand maps one bar action onto the real ProseMirror command. */
export function runCommand(editor: Editor, command: EditorCommand, value?: string): void {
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
