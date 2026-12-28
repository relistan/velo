import { act, fireEvent, screen, waitFor } from "@testing-library/preact";
import type { Editor } from "@tiptap/core";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { render } from "@testing-library/preact";
import { FakeApi } from "../testing/FakeApi";
import { FakeClock } from "../testing/FakeClock";
import { FakeRandom } from "../testing/FakeRandom";
import { FakeSystemTheme } from "../testing/FakeSystemTheme";
import { FakeViewport } from "../testing/FakeViewport";
import { DepsContext, type Deps } from "../app/deps";
import { ComposeWindow } from "./ComposeWindow";
import { createComposeStore, type ComposeSeed } from "./state";
import { strings } from "../app/strings";

// The compose window's semantic shape and behaviour (026, plan §4): roles and
// names, Cc/Bcc disclosure, ⌘/Ctrl+Enter, minimise/full-screen, close saves, the
// formatting bar driving real editor commands, and attachment removal.

function addr(local: string): string {
  return `${local}@${"example.test"}`;
}

function deps(api: FakeApi, clock: FakeClock): Deps {
  return {
    api,
    clock,
    allowCustomServers: true,
    signedIn: true,
    navigation: {
      path: () => "/inbox",
      push: () => undefined,
      replace: () => undefined,
      subscribe: () => () => undefined,
      setTitle: () => undefined,
    },
    locale: "en-US",
    timeZone: "UTC",
    eventSource: () => ({
      addEventListener: () => undefined,
      close: () => undefined,
      onerror: null,
      onopen: null,
    }),
    random: new FakeRandom(),
    confirm: () => true,
    systemTheme: new FakeSystemTheme(false),
    viewport: new FakeViewport(false),
    print: () => Promise.resolve(),
  };
}

function renderWindow(seed: ComposeSeed = { mode: "new" }, api = new FakeApi(), stackIndex?: number) {
  const clock = new FakeClock();
  const d = deps(api, clock);
  const store = createComposeStore(seed, {
    api,
    clock,
    random: new FakeRandom(),
    viewport: { width: d.viewport.width(), height: d.viewport.height() },
  });

  const { unmount } = render(
    <DepsContext.Provider value={d}>
      <ComposeWindow store={store} api={api} clock={clock} stackIndex={stackIndex} />
    </DepsContext.Provider>,
  );

  return { api, clock, store, unmount };
}

async function mountedEditor(): Promise<Editor> {
  return waitFor(() => {
    const el = document.querySelector(".ProseMirror") as (HTMLElement & { editor?: Editor }) | null;
    if (el?.editor === undefined) {
      throw new Error("editor not mounted yet");
    }
    return el.editor;
  });
}

async function togglePlain(): Promise<void> {
  await act(() => void fireEvent.click(screen.getByRole("button", { name: strings.compose.plain })));
}

describe("ComposeWindow", () => {
  it("keeps the dock offset in a custom property, never an inline right (038 B1)", async () => {
    const user = userEvent.setup({ delay: null });
    renderWindow({ mode: "new" }, new FakeApi(), 2);

    const section = document.querySelector("section.compose") as HTMLElement;
    expect(section.style.right).toBe("");
    expect(section.style.getPropertyValue("--compose-offset")).toBe("1096px");

    // Full screen is a class the stylesheet applies; an inline right would beat
    // it, so it must stay absent after toggling.
    await user.click(screen.getByRole("button", { name: strings.compose.fullscreen }));
    expect(section.classList.contains("compose--fullscreen")).toBe(true);
    expect(section.style.right).toBe("");
  });

  it("resizes from the keyboard and clamps to the viewport minimum", () => {
    const { store } = renderWindow({ mode: "new" });
    const handle = screen.getByRole("separator", { name: strings.compose.resize });
    const before = store.size.value;

    fireEvent.keyDown(handle, { key: "ArrowLeft" });
    expect(store.size.value.width).toBe(before.width + 16);

    for (let i = 0; i < 20; i++) {
      fireEvent.keyDown(handle, { key: "ArrowDown" });
    }

    expect(store.size.value.height).toBe(320);
  });

  it("resizes by pointer drag and clamps inside the viewport", () => {
    const { store } = renderWindow({ mode: "new" });
    const handle = screen.getByRole("separator", { name: strings.compose.resize });
    const before = store.size.value;

    fireEvent.pointerDown(handle, { button: 0, pointerId: 1, clientX: 100, clientY: 100 });
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: 50, clientY: 60 });

    expect(store.size.value).toEqual({ width: before.width + 50, height: before.height + 40 });

    fireEvent.pointerUp(handle, { pointerId: 1, clientX: 50, clientY: 60 });
    fireEvent.pointerMove(handle, { pointerId: 1, clientX: 0, clientY: 0 });
    expect(store.size.value).toEqual({ width: before.width + 50, height: before.height + 40 });
  });

  it("updates the window custom properties and keeps the editor flexible", () => {
    renderWindow({ mode: "new" });
    const handle = screen.getByRole("separator", { name: strings.compose.resize });
    fireEvent.keyDown(handle, { key: "ArrowLeft" });

    const section = document.querySelector("section.compose") as HTMLElement;
    expect(section.style.getPropertyValue("--compose-width")).toBe("576px");
    expect(section.style.getPropertyValue("--compose-height")).toBe("640px");
  });

  it("clamps a remembered size when opening in a smaller viewport and remembers resizes", () => {
    const api = new FakeApi();
    const clock = new FakeClock();
    const viewport = new FakeViewport(false, false, 600, 500);
    const store = createComposeStore(
      { mode: "new" },
      {
        api,
        clock,
        random: new FakeRandom(),
        size: { width: 900, height: 700 },
        viewport: { width: viewport.width(), height: viewport.height() },
      },
    );

    expect(store.size.value).toEqual({ width: 568, height: 400 });
  });

  it("shows the window controls and the To/Subject fields by role and name", () => {
    renderWindow();

    expect(screen.getByRole("button", { name: strings.compose.minimize })).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.compose.fullscreen })).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.compose.close })).toBeTruthy();
    expect(screen.getByRole("combobox", { name: strings.compose.to })).toBeTruthy();
    expect(screen.getByRole("textbox", { name: strings.compose.subject })).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.compose.send })).toBeTruthy();
  });

  it("reveals Cc and Bcc on demand", async () => {
    const user = userEvent.setup({ delay: null });
    renderWindow();

    expect(screen.queryByRole("combobox", { name: strings.compose.cc })).toBeNull();

    await user.click(screen.getByRole("button", { name: strings.compose.showCc }));
    expect(screen.getByRole("combobox", { name: strings.compose.cc })).toBeTruthy();

    await user.click(screen.getByRole("button", { name: strings.compose.showBcc }));
    expect(screen.getByRole("combobox", { name: strings.compose.bcc })).toBeTruthy();
  });

  it("sends on ⌘/Ctrl+Enter", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderWindow({ mode: "new", to: [{ name: "", addr: addr("bob") }], subject: "Hi" });

    await user.click(screen.getByRole("textbox", { name: strings.compose.subject }));
    await user.keyboard("{Control>}{Enter}{/Control}");

    await waitFor(() => expect(api.sendDraftCalls()).toHaveLength(1));
    expect(api.sendDraftCalls()[0]!.request.full).toBe(true);
  });

  it("full-saves and closes on Close", async () => {
    const user = userEvent.setup({ delay: null });
    const { api, store } = renderWindow();

    await user.click(screen.getByRole("button", { name: strings.compose.close }));

    await waitFor(() => expect(api.saveDraftCalls()).toHaveLength(1));
    expect(store.open.value).toBe(false);
  });

  it("minimise full-saves and collapses the window", async () => {
    const user = userEvent.setup({ delay: null });
    const { api, store } = renderWindow();

    await user.click(screen.getByRole("button", { name: strings.compose.minimize }));

    await waitFor(() => expect(api.saveDraftCalls()).toHaveLength(1));
    expect(store.minimized.value).toBe(true);
  });

  it("drives real editor formatting commands", async () => {
    const user = userEvent.setup({ delay: null });
    renderWindow({ mode: "new", body: "<p>Hello</p>" });

    // The lazy editor loads; wait for the bold button to be usable.
    const bold = await screen.findByRole("button", { name: strings.compose.bold });
    expect(bold).toBeTruthy();

    // Wait for the lazily-imported editor to mount, then select the content.
    const editable = (await waitFor(() => {
      const el = document.querySelector(".ProseMirror") as HTMLElement | null;
      if (el === null) {
        throw new Error("editor not mounted yet");
      }
      return el;
    })) as HTMLElement;
    editable.focus();
    const range = document.createRange();
    range.selectNodeContents(editable);
    const sel = window.getSelection();
    sel?.removeAllRanges();
    sel?.addRange(range);

    await user.click(bold);

    await waitFor(() => expect(document.querySelector(".ProseMirror")?.innerHTML ?? "").toContain("<strong>"));
  });

  it("shows an attachment and removes it", async () => {
    const user = userEvent.setup({ delay: null });
    const { store } = renderWindow();

    const file = new File(["data"], "notes.txt", { type: "text/plain" });
    await store.addAttachment(file);

    expect(await screen.findByText("notes.txt")).toBeTruthy();

    await user.click(screen.getByRole("button", { name: `${strings.compose.removeAttachment}: notes.txt` }));
    expect(store.attachments.value).toHaveLength(0);
  });

  it("renders a quote seeded after the editor mounted", async () => {
    const { store } = renderWindow({ mode: "reply", subject: "Re: Hello" });

    // Wait for the lazy editor to mount.
    await waitFor(() => expect(document.querySelector(".ProseMirror")).not.toBeNull());

    // The reply body arrives after mount (the sanitized original is fetched).
    store.seedQuote('<div class="gmail_quote"><blockquote>Late quote</blockquote></div>');

    await waitFor(() => expect(document.querySelector(".ProseMirror")?.innerHTML ?? "").toContain("Late quote"));
  });

  it("keeps every keystroke typed between a render and its effect flush", async () => {
    const { store } = renderWindow({ mode: "new", body: "<p></p>" });

    const dom = await waitFor(() => {
      const el = document.querySelector(".ProseMirror") as (HTMLElement & { editor?: Editor }) | null;
      if (el?.editor === undefined) {
        throw new Error("editor not mounted yet");
      }
      return el;
    });
    const editor = dom.editor!;

    // The first keystroke renders the window; the second lands before that
    // render's effects flush. The sync effect must not mistake the first
    // keystroke's echo for an external seed and reset the editor to it.
    editor.commands.insertContent("a");
    await Promise.resolve();
    await Promise.resolve();
    editor.commands.insertContent("b");
    await act(async () => undefined);

    expect(editor.getText()).toBe("ab");
    expect(store.html.value).toBe("<p>ab</p>");
  });

  it("offers the font-size, colour and insert-link controls", async () => {
    const { store } = renderWindow({ mode: "new", body: "<p>Hello</p>" });

    await waitFor(() => expect(document.querySelector(".ProseMirror")).not.toBeNull());

    expect(screen.getByRole("combobox", { name: strings.compose.fontSize })).toBeTruthy();
    expect(screen.getByLabelText(strings.compose.color)).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.compose.link })).toBeTruthy();
    expect(store.open.value).toBe(true);
  });

  it("drives a font-size command onto the selected text", async () => {
    const user = userEvent.setup({ delay: null });
    renderWindow({ mode: "new", body: "<p>Hello</p>" });

    const editable = (await waitFor(() => {
      const el = document.querySelector(".ProseMirror") as HTMLElement | null;
      if (el === null) {
        throw new Error("editor not mounted yet");
      }
      return el;
    })) as HTMLElement;
    editable.focus();
    const range = document.createRange();
    range.selectNodeContents(editable);
    const sel = window.getSelection();
    sel?.removeAllRanges();
    sel?.addRange(range);

    const fontSize = screen.getByRole("combobox", { name: strings.compose.fontSize });
    await user.selectOptions(fontSize, "18px");

    await waitFor(() => expect(document.querySelector(".ProseMirror")?.innerHTML ?? "").toContain("font-size"));
  });

  it("turns a pasted image into an uploaded attachment", async () => {
    const { api } = renderWindow();

    const file = new File(["png"], "shot.png", { type: "image/png" });
    const paste = new Event("paste", { bubbles: true, cancelable: true });
    Object.defineProperty(paste, "clipboardData", {
      value: {
        items: [
          {
            kind: "file",
            type: "image/png",
            getAsFile: () => file,
          },
        ],
      },
    });

    document.querySelector(".compose")?.dispatchEvent(paste as unknown as ClipboardEvent);

    await waitFor(() => expect(api.uploadCalls()).toEqual(["shot.png"]));
  });

  it("posts a delete for the window's key on discard", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi();
    const clock = new FakeClock();
    const store = createComposeStore({ mode: "new" }, { api, clock, random: new FakeRandom() });
    const d = deps(api, clock);

    render(
      <DepsContext.Provider value={d}>
        <ComposeWindow store={store} api={api} clock={clock} />
      </DepsContext.Provider>,
    );

    // The server copy exists after a save; discard must DELETE it.
    await store.save(true);
    await user.click(screen.getByRole("button", { name: strings.compose.discard }));

    await waitFor(() => expect(api.deleteDraftCalls()).toHaveLength(1));
    expect(api.deleteDraftCalls()[0]!.key).toBe(store.draftKey);
  });

  it("keeps one editor, its content and its formatting across plain toggles (velo-ayf)", async () => {
    const { store } = renderWindow({ mode: "new", body: "<p><strong>Hello</strong></p>" });
    const editor = await mountedEditor();

    for (let i = 0; i < 3; i++) {
      await togglePlain();
      expect((screen.getByRole("textbox", { name: strings.compose.body }) as HTMLTextAreaElement).value).toBe("Hello");
      await togglePlain();
    }

    expect(await mountedEditor()).toBe(editor);
    expect(document.querySelectorAll(".ProseMirror")).toHaveLength(1);
    expect(screen.getByRole("textbox", { name: strings.compose.body })).toBe(editor.view.dom);
    expect(editor.getHTML()).toBe("<p><strong>Hello</strong></p>");
    expect(store.html.value).toBe("<p><strong>Hello</strong></p>");
  });

  it("shows text typed in plain mode in the rich editor and saves later edits (velo-ayf)", async () => {
    const user = userEvent.setup({ delay: null });
    const { api, store } = renderWindow({ mode: "new" });
    const editor = await mountedEditor();

    await togglePlain();
    fireEvent.input(screen.getByRole("textbox", { name: strings.compose.body }), {
      target: { value: '  a    "b" <c>\nd\n' },
    });
    await togglePlain();

    expect(editor.getText({ blockSeparator: "\n" })).toBe('  a    "b" <c>\nd\n');

    act(() => void editor.commands.insertContent("!"));
    await act(async () => void (await store.save(true)));
    expect(api.saveDraftCalls().at(-1)!.request.body).toEqual({ html: editor.getHTML(), plain: false });
    expect(store.html.value).toContain('  a    "b"');
    expect(editor.getText()).toContain("!");

    await user.click(screen.getByRole("button", { name: strings.compose.bulletList }));
    expect(store.html.value).toContain("<ul>");
  });

  it("switches a window opened in plain mode to the rich editor (velo-ayf)", async () => {
    const { store } = renderWindow({ mode: "new", body: "<p>one    two<br>three</p>", plain: true });

    await togglePlain();
    const editor = await mountedEditor();

    expect(editor.getText()).toBe("one    two\nthree");
    expect(document.querySelectorAll(".ProseMirror")).toHaveLength(1);
    act(() => void editor.commands.insertContent("!"));
    expect(store.html.value).toContain("!");
  });

  it("keeps undo history across a toggle that changes nothing (velo-ayf)", async () => {
    const { store } = renderWindow({ mode: "new", body: "<p>Hello</p>" });
    const editor = await mountedEditor();
    act(() => void editor.commands.insertContent("x"));
    const typed = store.html.value;

    await togglePlain();
    await togglePlain();
    expect(screen.getByRole("textbox", { name: strings.compose.body })).toBe(editor.view.dom);
    act(() => void editor.commands.undo());

    expect(typed).not.toBe("<p>Hello</p>");
    expect(store.html.value).toBe("<p>Hello</p>");
  });

  it("undoes a plain-mode edit as its own step (velo-ayf)", async () => {
    const { store } = renderWindow({ mode: "new", body: "<p>Hello</p>" });
    const editor = await mountedEditor();
    act(() => void editor.commands.insertContent("x"));
    const typed = store.html.value;

    await togglePlain();
    fireEvent.input(screen.getByRole("textbox", { name: strings.compose.body }), { target: { value: "rewritten" } });
    await togglePlain();

    act(() => void editor.commands.undo());
    expect(store.html.value).toBe(typed);
    act(() => void editor.commands.redo());
    expect(store.html.value).toBe("<div>rewritten</div>");
  });

  it("shows a quote seeded while in plain mode (velo-ayf)", async () => {
    const { store } = renderWindow({ mode: "reply", subject: "Re: Hello" });
    await mountedEditor();

    await togglePlain();
    act(() => store.seedQuote('<div class="gmail_quote"><blockquote>Late quote</blockquote></div>'));
    await togglePlain();

    const quotes = screen.getByRole("textbox", { name: strings.compose.body }).querySelectorAll("blockquote");
    expect([...quotes].map((quote) => quote.textContent)).toEqual(["Late quote"]);
  });

  it("mounts one editor when plain mode is toggled before it loads (velo-ayf)", async () => {
    renderWindow({ mode: "new", body: "<p>Hello</p>" });

    fireEvent.click(screen.getByRole("button", { name: strings.compose.plain }));
    await togglePlain();
    const editor = await mountedEditor();

    expect(document.querySelectorAll(".ProseMirror")).toHaveLength(1);
    expect(editor.getText()).toBe("Hello");
  });

  it("destroys the editor when the window closes (velo-ayf)", async () => {
    const { store } = renderWindow();
    const editor = await mountedEditor();

    await togglePlain();
    await togglePlain();
    act(() => void (store.open.value = false));

    expect(editor.isDestroyed).toBe(true);
    expect(document.querySelector(".ProseMirror")).toBeNull();
  });

  it("keeps paragraphs apart in plain mode and leaves the saved HTML alone (velo-6hy)", async () => {
    const body = "<p>a</p><p>b</p><ul><li><p>c</p></li></ul>";
    const { api, store } = renderWindow({ mode: "new", body });
    await mountedEditor();

    await togglePlain();
    const textarea = screen.getByRole("textbox", { name: strings.compose.body }) as HTMLTextAreaElement;
    expect(textarea.value).toBe("a\n\nb\n\n- c");
    await act(async () => void (await store.save(true)));
    expect(api.saveDraftCalls().at(-1)!.request.body).toEqual({ html: body, plain: true });
    await togglePlain();
    expect(store.html.value).toBe(body);

    await togglePlain();
    const again = screen.getByRole("textbox", { name: strings.compose.body }) as HTMLTextAreaElement;
    fireEvent.input(again, { target: { value: `${again.value}!` } });
    expect(store.html.value).toBe("<div>a</div><div><br></div><div>b</div><div><br></div><div>- c!</div>");
  });

  it("renders the size-gate badge and the one-time attachment notice", async () => {
    const api = new FakeApi().onDraftSaveReply({ omittedAttachments: true });
    const { store } = renderWindow({ mode: "new" }, api);

    await store.save(false);

    expect(await screen.findByText(strings.compose.attachmentsPending)).toBeTruthy();
    expect(screen.getByText(strings.compose.attachmentsNotice)).toBeTruthy();
  });

  it("renders the two-clients conflict notice on a duplicate", async () => {
    const api = new FakeApi().onDraftSaveReply({ duplicate: true });
    const { store } = renderWindow({ mode: "new" }, api);

    await store.save(true);

    expect(await screen.findByText(strings.compose.conflictNotice)).toBeTruthy();
  });
});

describe("a quote arriving after typing has started (velo-uvd)", () => {
  const quote = '<div><br></div><div class="gmail_quote"><blockquote>Late quote</blockquote></div>';
  const signature = "<div><br></div><div><br></div><div>-- <br>Sig</div>";
  const reply: ComposeSeed = { mode: "reply", subject: "Re: Hello", body: signature };

  const textarea = (): HTMLTextAreaElement =>
    screen.getByRole("textbox", { name: strings.compose.body }) as HTMLTextAreaElement;

  const count = (text: string, part: string): number => text.split(part).length - 1;

  function expectOnceInOrder(text: string, parts: readonly string[]): void {
    expect(parts.map((part) => count(text, part))).toEqual(parts.map(() => 1));
    const at = parts.map((part) => text.indexOf(part));
    expect(at).toEqual([...at].sort((a, b) => a - b));
  }

  it("keeps rich text, the caret and undo", async () => {
    const { store } = renderWindow(reply);
    const editor = await mountedEditor();
    act(() => void editor.chain().setTextSelection(1).insertContent("Hello ").run());

    act(() => store.seedQuote(quote));

    expectOnceInOrder(editor.getText(), ["Hello", "Sig", "Late quote"]);
    act(() => void editor.commands.insertContent("there"));
    expect(editor.state.doc.firstChild?.textContent).toBe("Hello there");
    expectOnceInOrder(store.html.value, ["Hello there", "Sig", "Late quote"]);

    act(() => void editor.commands.undo());
    expect(editor.getText()).not.toContain("there");
    expectOnceInOrder(editor.getText(), ["Sig", "Late quote"]);
  });

  it("keeps plain text, its spacing and the caret, then shows both in rich", async () => {
    const { api, store } = renderWindow(reply);
    await mountedEditor();
    await togglePlain();
    fireEvent.input(textarea(), { target: { value: "one    two \n-- \nSig" } });
    textarea().setSelectionRange(8, 8);

    act(() => store.seedQuote(quote));

    expect(textarea().value.startsWith("one    two \n-- \nSig\n\n")).toBe(true);
    expectOnceInOrder(textarea().value, ["Sig", "Late quote"]);
    expect([textarea().selectionStart, textarea().selectionEnd]).toEqual([8, 8]);
    await act(async () => void (await store.save(true)));
    expectOnceInOrder(api.saveDraftCalls().at(-1)!.request.body.html ?? "", ["one    two", "Sig", "Late quote"]);

    await togglePlain();
    const editor = await mountedEditor();
    expect(editor.getText({ blockSeparator: "\n" })).toContain("one    two \n-- \nSig");
    expectOnceInOrder(editor.getText(), ["one", "Sig", "Late quote"]);
    expect(editor.view.dom.querySelectorAll("blockquote")).toHaveLength(1);

    await togglePlain();
    expect(textarea().value).toContain("one    two \n-- \nSig\n\n");
  });

  it("keeps text typed in plain mode when back in rich before the quote lands", async () => {
    const { store } = renderWindow(reply);
    const editor = await mountedEditor();
    await togglePlain();
    fireEvent.input(textarea(), { target: { value: "typed    plain\nSig" } });
    await togglePlain();

    act(() => store.seedQuote(quote));

    expect(editor.getText({ blockSeparator: "\n" })).toContain("typed    plain\nSig");
    expectOnceInOrder(editor.getText(), ["typed", "Sig", "Late quote"]);
    act(() => void editor.commands.undo());
    expectOnceInOrder(editor.getText(), ["Sig", "Late quote"]);
  });

  it("appends to text typed in plain mode before the editor first loads", async () => {
    const { store } = renderWindow({ ...reply, body: "<div>typed    early</div>", plain: true });
    act(() => store.seedQuote(quote));

    await togglePlain();
    const editor = await mountedEditor();

    expect(editor.getText()).toContain("typed    early");
    expectOnceInOrder(editor.getText(), ["typed", "Late quote"]);
  });

  it("keeps formatting switched on at the caret", async () => {
    const { store } = renderWindow(reply);
    const editor = await mountedEditor();
    act(() => void editor.chain().setTextSelection(1).toggleBold().run());

    act(() => store.seedQuote(quote));
    // insertText, as typing does, honours the marks; insertContent does not.
    act(() => editor.view.dispatch(editor.state.tr.insertText("loud")));

    expect(store.html.value).toContain("<strong>loud</strong>");
  });

  it("keeps a select-all from taking in the quote", async () => {
    const { store } = renderWindow(reply);
    const editor = await mountedEditor();
    act(() => void editor.commands.selectAll());

    act(() => store.seedQuote(quote));
    act(() => void editor.commands.insertContent("replaced"));

    expectOnceInOrder(editor.getText(), ["replaced", "Late quote"]);
  });

  it("appends the quote of an empty original", async () => {
    const { store } = renderWindow(reply);
    const editor = await mountedEditor();

    act(() => store.seedQuote('<div class="gmail_quote"><blockquote type="cite"></blockquote></div>'));

    expect(editor.view.dom.querySelectorAll("blockquote")).toHaveLength(1);
    expect(() => editor.state.doc.check()).not.toThrow();
  });
});
