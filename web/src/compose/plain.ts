// Plain-text compose helpers (037 B3'). The plain editor loads and writes the
// same line carriage as the rich editor, so a reopened draft displays verbatim
// and its next full save derives the same text/plain through HTMLToText.

/** escapeHTML escapes the five HTML-significant characters. */
export function escapeHTML(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/"/g, "&#34;")
    .replace(/'/g, "&#39;");
}

/** plainCarriage wraps plain text in one <div> per line. */
export function plainCarriage(text: string): string {
  if (text === "") {
    return "";
  }

  return text
    .split(/\r\n|\r|\n/)
    .map((line) => `<div>${line === "" ? "<br>" : escapeHTML(line)}</div>`)
    .join("");
}

// Bare lines of text and breaks: what the plain editor writes, and how the rich
// editor serialises unformatted text. Their whitespace is the user's own. The
// single <p> is the form drafts saved before lines became <div>s.
const carriage = /^(?:<p>(?:[^<\r\n]|<br>)*<\/p>|(?:<div>(?:[^<\r\n]|<br>)*<\/div>)+)$/;

/**
 * plainText renders the body HTML as the textarea's text. The carriage is read
 * back verbatim; any other HTML is laid out as the server's HTMLToText does.
 * DOMParser yields an inert document, so hostile markup never runs or loads.
 */
export function plainText(value: string): string {
  const body = new DOMParser().parseFromString(`<body>${value}`, "text/html").body;

  if (carriage.test(value)) {
    return Array.from(body.children, lineText).join("\n");
  }

  if (tooDeep(body)) {
    return flatText(body);
  }

  const lines: Line[] = [];
  layOut(body, 0, lines);

  return joinLines(lines);
}

/** lineText reads one carriage block; a <br> that ends it draws no line (lines.ts). */
function lineText(block: Element): string {
  const nodes = Array.from(block.childNodes);
  if (nodes[nodes.length - 1]?.nodeName === "BR") {
    nodes.pop();
  }

  return nodes.map((n) => (n.nodeName === "BR" ? "\n" : n.textContent)).join("");
}

interface Line {
  readonly text: string;
  readonly depth: number;
  /** hard marks a blank line a <br> drew, which is never collapsed. */
  hard?: boolean;
}

// The tag, class and link-scheme sets mirror internal/compose/plaintext.go and
// html2text, which derive the sent text/plain.
const blockTags = new Set(
  ("div p h1 h2 h3 h4 h5 h6 ul ol li table tbody thead tfoot tr td th " +
    "caption blockquote pre hr center dl dd dt").split(" "),
);
const skipTags = new Set(["script", "style", "title", "noscript", "template"]);
const quoteClasses = [
  "gmail_quote", "gmail_quote_container", "gmail_extra", "yahoo_quoted",
  "zmail_extra", "moz-cite-prefix", "protonmail_quote", "outlook_quote",
];
const linkSchemes = new Set(["http", "https", "mailto", "tel", "sms"]);
const maxQuoteDepth = 10;
// The server's parser gives up at the same nesting (plaintext.go fallbackText).
const maxNesting = 512;

/** tooDeep reports nesting that would overflow the recursive layout. */
function tooDeep(root: Node): boolean {
  const stack: [Node, number][] = [[root, 0]];

  for (let next = stack.pop(); next !== undefined; next = stack.pop()) {
    const [node, depth] = next;
    if (depth > maxNesting) {
      return true;
    }

    for (let child = node.firstChild; child !== null; child = child.nextSibling) {
      stack.push([child, depth + 1]);
    }
  }

  return false;
}

/** flatText keeps the text and line boundaries of markup too deep to lay out. */
function flatText(root: Node): string {
  // A null marks the end of a block.
  const stack: (Node | null)[] = [root];
  let text = "";

  for (let node = stack.pop(); node !== undefined; node = stack.pop()) {
    if (node === null) {
      text += "\n";
      continue;
    }

    const name = node.nodeName.toLowerCase();

    if (node.nodeType === Node.TEXT_NODE) {
      text += node.textContent ?? "";
    } else if (!skipTags.has(name)) {
      if (name === "br" || blockTags.has(name)) {
        text += "\n";
      }

      if (blockTags.has(name)) {
        stack.push(null);
      }

      for (let child = node.lastChild; child !== null; child = child.previousSibling) {
        stack.push(child);
      }
    }
  }

  return text.replace(/\n{3,}/g, "\n\n").trim();
}

/** layOut appends the lines of parent's children at one quote depth. */
function layOut(parent: Node, depth: number, lines: Line[]): void {
  let run = "";

  // A break ends the line before it, or draws a blank line when there is none;
  // a run's last break adds nothing.
  const flush = (): void => {
    const segments = run.split("\n");

    segments.forEach((segment, i) => {
      const text = segment.replace(/\s+/g, " ").trim();
      if (text !== "") {
        lines.push({ text, depth });
      } else if (i + 1 < segments.length) {
        lines.push({ text: "", depth, hard: true });
      }
    });

    run = "";
  };

  const visit = (node: Node): void => {
    if (node.nodeType === Node.TEXT_NODE) {
      run += (node.textContent ?? "").replace(/\s+/g, " ");
      return;
    }

    if (node.nodeType !== Node.ELEMENT_NODE) {
      return;
    }

    const el = node as Element;
    const tag = el.localName;

    if (skipTags.has(tag)) {
      return;
    }

    if (tag === "br") {
      run += "\n";
    } else if (blockTags.has(tag)) {
      flush();
      layOutBlock(el, depth, lines);
    } else {
      el.childNodes.forEach(visit);
      run += linkSuffix(el);
    }
  };

  parent.childNodes.forEach(visit);
  flush();
}

/** layOutBlock lays out one block element. */
function layOutBlock(el: Element, depth: number, lines: Line[]): void {
  const tag = el.localName;
  const quoted = quoteClasses.some((c) => el.classList.contains(c));

  // A quote is set off from the unquoted text before it.
  const last = lines[lines.length - 1];
  if ((tag === "blockquote" || quoted) && last !== undefined && last.text !== "" && last.depth === 0) {
    lines.push({ text: "", depth: 0 });
  }

  const start = lines.length;

  if (tag === "blockquote" || (tag === "div" && quoted)) {
    // A quote wrapper around a blockquote must not count twice.
    const wrapper = tag === "div" &&
      el.querySelector(["blockquote", ...quoteClasses.map((c) => `.${c}`)].join(",")) !== null;
    layOut(el, wrapper ? depth : Math.min(depth + 1, maxQuoteDepth), lines);
    trimBlank(lines, start);
  } else if (tag === "pre") {
    const text = preText(el).replace(/\r\n?/g, "\n").replace(/\n+$/, "");
    if (text !== "") {
      for (const line of text.split("\n")) {
        lines.push({ text: line, depth });
      }
    }
  } else if (tag === "hr") {
    lines.push({ text: "---", depth });
  } else if (tag === "ul" || tag === "ol") {
    layOutList(el, depth, lines);
  } else if (tag === "table") {
    layOutTable(el, depth, lines);
  } else {
    layOut(el, depth, lines);

    if (/^(p|h[1-6])$/.test(tag)) {
      lines.push({ text: "", depth });
    }
  }
}

/** layOutList marks each item and indents its continuation lines. */
function layOutList(list: Element, depth: number, lines: Line[]): void {
  // A nested list follows its parent item's text without a gap.
  if (list.parentElement?.localName === "li") {
    while (lines[lines.length - 1]?.text === "") {
      lines.pop();
    }
  }

  const items = Array.from(list.children).filter((c) => c.localName === "li");

  items.forEach((item, i) => {
    const own: Line[] = [];
    layOut(item, depth, own);

    while (own[own.length - 1]?.text === "") {
      own.pop();
    }

    const marker = list.localName === "ol" ? `${i + 1}. ` : "- ";
    own.forEach((line, n) => {
      const prefix = n === 0 ? marker : line.text === "" ? "" : "  ";
      lines.push({ text: prefix + line.text, depth: line.depth });
    });
  });
}

/** layOutTable puts each row on one line, its cells joined by spaces. */
function layOutTable(table: Element, depth: number, lines: Line[]): void {
  for (const child of Array.from(table.children)) {
    if (child.localName === "caption") {
      layOut(child, depth, lines);
      continue;
    }

    const rows = child.localName === "tr" ? [child] : Array.from(child.children).filter((c) => c.localName === "tr");

    for (const row of rows) {
      const cells: Line[] = [];
      for (const cell of Array.from(row.children)) {
        layOut(cell, depth, cells);
      }

      lines.push({ text: cells.map((c) => c.text).join(" ").replace(/\s+/g, " ").trim(), depth });
    }
  }
}

/** preText gathers preformatted text verbatim, keeping breaks and link targets. */
function preText(node: Node): string {
  if (node.nodeType === Node.TEXT_NODE) {
    return node.textContent ?? "";
  }

  if (node.nodeType !== Node.ELEMENT_NODE) {
    return "";
  }

  const el = node as Element;

  if (skipTags.has(el.localName)) {
    return "";
  }

  if (el.localName === "br") {
    return "\n";
  }

  return Array.from(el.childNodes, preText).join("") + linkSuffix(el);
}

/** linkSuffix is the ` <url>` that follows a link's text (SPEC §12.2). */
function linkSuffix(el: Element): string {
  if (el.localName !== "a") {
    return "";
  }

  const href = (el.getAttribute("href") ?? "").trim().replace(/[\p{Cc}\p{Cf}]/gu, "");
  const scheme = /^([a-z][a-z0-9+.-]*):/i.exec(href)?.[1];

  if (href === "" || (scheme !== undefined && !linkSchemes.has(scheme.toLowerCase()))) {
    return "";
  }

  return ` <${href}>`;
}

/** trimBlank drops the blank lines at both edges of lines[start:]. */
function trimBlank(lines: Line[], start: number): void {
  while (lines.length > start && lines[lines.length - 1]?.text === "") {
    lines.pop();
  }

  while (lines.length > start && lines[start]?.text === "") {
    lines.splice(start, 1);
  }
}

/** joinLines collapses undrawn blank runs and applies the `> ` quote markers. */
function joinLines(lines: Line[]): string {
  const out: Line[] = [];

  for (const line of lines) {
    const prev = out[out.length - 1];
    // A paragraph's own gap absorbs the first drawn blank line.
    if (line.text === "" && prev?.text === "" && prev.depth === line.depth && !(line.hard && prev.hard)) {
      prev.hard ||= line.hard === true;
      continue;
    }

    out.push({ ...line });
  }

  const first = out.findIndex((line) => line.text !== "");
  if (first < 0) {
    return "";
  }

  trimBlank(out, first);

  const text = out
    .slice(first)
    .map((line) => {
      const markers = "> ".repeat(line.depth);

      return line.text === "" ? markers.trimEnd() : markers + line.text;
    })
    .join("\n");

  // Leading blanks become one line to type on and one of separation.
  return first > 0 ? `\n\n${text}` : text;
}

/**
 * quotedText is plainText for a body that had a quote appended: text typed
 * before the quote keeps its own spacing, as it did in the textarea.
 */
export function quotedText(value: string, seeded: { readonly before: string; readonly quote: string } | null): string {
  if (seeded === null || value !== seeded.before + seeded.quote || !carriage.test(seeded.before)) {
    return plainText(value);
  }

  return `${plainText(seeded.before)}\n\n${plainText(seeded.quote).replace(/^\n+/, "")}`;
}

/** carriageParseOptions keeps plain-editor spacing, which the HTML parser would otherwise collapse. */
export function carriageParseOptions(html: string): { preserveWhitespace?: "full" } {
  return carriage.test(html) ? { preserveWhitespace: "full" } : {};
}
