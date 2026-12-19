import { describe, expect, it } from "vitest";

// The token-system test (033, SPEC.md §15.7/§15.8, plan §6). It imports the real
// stylesheets as text through Vite (`?raw`), so the palette it checks is the
// palette the app ships: a colour cannot regress to a failing contrast silently.
//
// Two things are proven here:
// - the theme contract: both themes define every semantic token, and the app
//   never references a token that is not defined;
// - WCAG AA contrast for text, muted text, borders, accent and the semantic
//   colours, measured in *both* themes.

const sheets = import.meta.glob(["../**/*.css", "./**/*.css"], {
  query: "?raw",
  import: "default",
  eager: true,
}) as Record<string, string>;

/**
 * sheet returns a stylesheet by suffix. Glob keys are relative to the importing
 * file, so a key for `design/tokens.css` reads `./tokens.css` from here; the
 * suffix match keeps this independent of the exact key form.
 */
function sheet(suffix: string): string {
  const key = Object.keys(sheets).find((k) => k.endsWith(suffix));
  return key === undefined ? "" : (sheets[key] ?? "");
}

const tokensCss = sheet("design/tokens.css") !== "" ? sheet("design/tokens.css") : sheet("tokens.css");

/** A parsed custom-property map for one selector block. */
type Variables = ReadonlyMap<string, string>;

interface Block {
  readonly selector: string;
  readonly body: string;
}

/** splitBlocks returns each top-level `selector { body }` of a stylesheet. */
function splitBlocks(css: string): Block[] {
  const withoutComments = css.replace(/\/\*[\s\S]*?\*\//g, "");
  const blocks: Block[] = [];
  let depth = 0;
  let start = 0;
  let selectorStart = 0;

  for (let i = 0; i < withoutComments.length; i++) {
    const ch = withoutComments[i];
    if (ch === "{") {
      if (depth === 0) {
        start = i + 1;
        selectorStart = selectorStartOf(withoutComments, i);
      }

      depth++;
    } else if (ch === "}") {
      depth--;
      if (depth === 0) {
        blocks.push({
          selector: withoutComments.slice(selectorStart, i).split("{")[0]!.trim(),
          body: withoutComments.slice(start, i),
        });
      }
    }
  }

  return blocks;
}

/** selectorStartOf finds where the selector before a `{` begins. */
function selectorStartOf(css: string, openBrace: number): number {
  let i = openBrace - 1;
  while (i >= 0 && css[i] !== "}" && css[i] !== "{" && css[i] !== ";") {
    i--;
  }

  return i + 1;
}

/** declarations parses `--name: value;` pairs out of a block body. */
function declarations(body: string): Map<string, string> {
  const vars = new Map<string, string>();
  for (const decl of body.split(";")) {
    const colon = decl.indexOf(":");
    if (colon === -1) {
      continue;
    }

    const name = decl.slice(0, colon).trim();
    if (name.startsWith("--")) {
      vars.set(name, decl.slice(colon + 1).trim());
    }
  }

  return vars;
}

/** properties parses every `name: value;` declaration in a rule body. */
function properties(body: string): Map<string, string> {
  const props = new Map<string, string>();
  for (const decl of body.split(";")) {
    const colon = decl.indexOf(":");
    if (colon !== -1) {
      props.set(decl.slice(0, colon).trim(), decl.slice(colon + 1).trim());
    }
  }

  return props;
}

/** rulesIn returns every innermost CSS rule, including rules inside @media. */
function rulesIn(css: string): Block[] {
  const withoutComments = css.replace(/\/\*[\s\S]*?\*\//g, "");
  return [...withoutComments.matchAll(/([^{}]+)\{([^{}]*)\}/g)].map((match) => ({
    selector: match[1]!.trim(),
    body: match[2]!,
  }));
}

/** variablesFor returns the custom properties a selector matches, in order. */
function variablesFor(css: string, selectorMatches: (selector: string) => boolean): Variables {
  const vars = new Map<string, string>();
  for (const block of splitBlocks(css)) {
    // A block can carry a selector list ("html, :root" or ":root,\n[data-theme=\"light\"]").
    const selectors = block.selector.split(",").map((s) => s.trim());
    if (selectors.some(selectorMatches)) {
      for (const [name, value] of declarations(block.body)) {
        vars.set(name, value);
      }
    }
  }

  return vars;
}

const lightVars = variablesFor(tokensCss, (s) => s === ":root" || s === '[data-theme="light"]');
const darkVars = variablesFor(tokensCss, (s) => s === '[data-theme="dark"]');

/** resolve follows a `var(--x)` chain to a literal value. */
function resolve(vars: Variables, value: string, seen = new Set<string>()): string {
  const match = /^var\((--[a-z0-9-]+)\)$/.exec(value.trim());
  if (match === null) {
    return value.trim();
  }

  const name = match[1]!;
  if (seen.has(name)) {
    return value.trim();
  }

  seen.add(name);
  const next = vars.get(name);
  return next === undefined ? value.trim() : resolve(vars, next, seen);
}

/** parseHex turns #rgb/#rrggbb into an [r,g,b] triple, or null for a non-hex. */
function parseHex(value: string): [number, number, number] | null {
  const match = /^#([0-9a-fA-F]{3}|[0-9a-fA-F]{6})$/.exec(value.trim());
  if (match === null) {
    return null;
  }

  const hex = match[1]!;
  const full = hex.length === 3 ? hex.split("").map((c) => c + c).join("") : hex;
  return [
    parseInt(full.slice(0, 2), 16),
    parseInt(full.slice(2, 4), 16),
    parseInt(full.slice(4, 6), 16),
  ];
}

/** relativeLuminance is WCAG 2.x's formula over a colour. */
function relativeLuminance([r, g, b]: [number, number, number]): number {
  const channel = (c: number): number => {
    const s = c / 255;
    return s <= 0.03928 ? s / 12.92 : ((s + 0.055) / 1.055) ** 2.4;
  };

  return 0.2126 * channel(r) + 0.7152 * channel(g) + 0.0722 * channel(b);
}

/** contrastRatio is (L1 + 0.05) / (L2 + 0.05) for the lighter and darker colour. */
function contrastRatio(a: string, b: string): number {
  const ca = parseHex(a);
  const cb = parseHex(b);
  if (ca === null || cb === null) {
    throw new Error(`not a hex colour: ${a} / ${b}`);
  }

  const la = relativeLuminance(ca);
  const lb = relativeLuminance(cb);
  const [hi, lo] = la > lb ? [la, lb] : [lb, la];
  return (hi + 0.05) / (lo + 0.05);
}

/** colour reads a semantic token as a hex value in the given theme. */
function colour(vars: Variables, token: string): string {
  const raw = vars.get(token);
  if (raw === undefined) {
    throw new Error(`token ${token} is not defined`);
  }

  const value = resolve(vars, raw);
  if (parseHex(value) === null) {
    throw new Error(`token ${token} does not resolve to a hex colour (got ${value})`);
  }

  return value;
}

const semanticTokens = [
  "--color-bg",
  "--color-surface",
  "--color-surface-muted",
  "--color-text",
  "--color-text-soft",
  "--color-text-muted",
  "--color-hover",
  "--color-border",
  "--color-divider",
  "--color-accent",
  "--color-accent-text",
  "--color-accent-strong",
  "--color-accent-muted",
  "--color-accent-fill",
  "--color-accent-fill-text",
  "--color-sand",
  "--color-sand-text",
  "--color-peach",
  "--color-orange",
  "--color-star",
  "--color-danger",
  "--color-danger-bg",
  "--color-warning",
  "--color-warning-bg",
  "--color-link",
  "--color-paper",
  "--color-on-scrim",
  "--color-chip-bg",
  "--color-chip-text",
  "--avatar-1-bg",
  "--avatar-1-ink",
  "--avatar-2-bg",
  "--avatar-2-ink",
  "--avatar-3-bg",
  "--avatar-3-ink",
  "--avatar-4-bg",
  "--avatar-4-ink",
  "--avatar-5-bg",
  "--avatar-5-ink",
] as const;

describe("tokens: both themes define the palette", () => {
  for (const token of semanticTokens) {
    it(`defines ${token} in light and dark`, () => {
      expect(lightVars.has(token), `light ${token}`).toBe(true);
      expect(darkVars.has(token), `dark ${token}`).toBe(true);
      expect(colour(lightVars, token)).toBeTruthy();
      expect(colour(darkVars, token)).toBeTruthy();
    });
  }

  it("declares color-scheme per theme so native controls follow", () => {
    expect(/\[data-theme="light"\][\s\S]*?color-scheme:\s*light/.test(tokensCss)).toBe(true);
    expect(/\[data-theme="dark"\][\s\S]*?color-scheme:\s*dark/.test(tokensCss)).toBe(true);
  });

  it("maps the light and dark semantic colours onto a neutral ramp", () => {
    expect(lightVars.get("--color-surface")).toBe("var(--neutral-0)");
    expect(lightVars.get("--color-text")).toBe("var(--neutral-900)");
    expect(darkVars.get("--color-surface")).toBe("var(--neutral-50)");
    expect(darkVars.get("--color-text")).toBe("var(--neutral-900)");
  });

  it("defines the Meadow shape, nav width and rounded font stack", () => {
    expect(lightVars.get("--radius-xl")).toBe("24px");
    expect(lightVars.get("--nav-w")).toBe("236px");
    expect(lightVars.get("--font-ui")?.startsWith("ui-rounded,")).toBe(true);
  });
});

describe("tokens: WCAG AA contrast in both themes", () => {
  interface Check {
    readonly fg: string;
    readonly bg: string;
    readonly min: number;
    readonly why: string;
  }

  const checks: readonly Check[] = [
    { fg: "--color-text", bg: "--color-bg", min: 4.5, why: "body text on the page" },
    { fg: "--color-text", bg: "--color-surface", min: 4.5, why: "text on a card" },
    { fg: "--color-text", bg: "--color-surface-muted", min: 4.5, why: "text on a muted surface" },
    { fg: "--color-text", bg: "--color-hover", min: 4.5, why: "text on a hovered row" },
    { fg: "--color-text-muted", bg: "--color-bg", min: 4.5, why: "muted text on the page" },
    { fg: "--color-text-muted", bg: "--color-surface", min: 4.5, why: "muted text on a card" },
    { fg: "--color-text-muted", bg: "--color-surface-muted", min: 4.5, why: "muted text on a muted surface" },
    { fg: "--color-text-muted", bg: "--color-hover", min: 4.5, why: "muted text on a hovered row" },
    { fg: "--color-text-muted", bg: "--color-accent-muted", min: 4.5, why: "muted text in a selected row" },
    { fg: "--color-text-muted", bg: "--color-sand", min: 4.5, why: "muted text on a sand chip" },
    { fg: "--color-text-soft", bg: "--color-bg", min: 4.5, why: "soft text on the page" },
    { fg: "--color-text-soft", bg: "--color-surface", min: 4.5, why: "soft text on a card" },
    { fg: "--color-text-soft", bg: "--color-surface-muted", min: 4.5, why: "soft text on a muted surface" },
    { fg: "--color-text-soft", bg: "--color-hover", min: 4.5, why: "soft text on a hovered row" },
    { fg: "--color-text-soft", bg: "--color-accent-muted", min: 4.5, why: "soft text in a selected row" },
    { fg: "--color-border", bg: "--color-surface", min: 3, why: "a border on a card (non-text 3:1)" },
    { fg: "--color-border", bg: "--color-bg", min: 3, why: "a border on the page (non-text 3:1)" },
    { fg: "--color-accent-text", bg: "--color-accent", min: 4.5, why: "a primary button or selection toolbar label" },
    { fg: "--color-accent-fill-text", bg: "--color-accent-fill", min: 4.5, why: "white text on the selection fill" },
    { fg: "--color-accent-text", bg: "--color-accent-strong", min: 4.5, why: "the compose title bar's label" },
    { fg: "--color-accent", bg: "--color-surface", min: 4.5, why: "a link or accent text" },
    { fg: "--color-accent", bg: "--color-bg", min: 4.5, why: "accent text on the page" },
    { fg: "--color-accent-strong", bg: "--color-accent-muted", min: 4.5, why: "a current nav link" },
    { fg: "--color-accent-strong", bg: "--color-surface", min: 4.5, why: "strong accent text on a card" },
    { fg: "--color-accent-strong", bg: "--color-bg", min: 4.5, why: "strong accent text on the page" },
    { fg: "--color-accent-strong", bg: "--color-peach", min: 4.5, why: "a reply button's label" },
    { fg: "--color-sand-text", bg: "--color-sand", min: 4.5, why: "sand text on sand" },
    { fg: "--color-sand-text", bg: "--color-peach", min: 4.5, why: "sand text on a hovered chip" },
    { fg: "--color-orange", bg: "--color-surface", min: 3, why: "the attachment paperclip (non-text 3:1)" },
    { fg: "--color-orange", bg: "--color-bg", min: 3, why: "the attachment paperclip on the page" },
    { fg: "--color-orange", bg: "--color-hover", min: 3, why: "the attachment paperclip on a hovered row" },
    { fg: "--color-star", bg: "--color-surface", min: 3, why: "a starred row's star (non-text 3:1)" },
    { fg: "--color-star", bg: "--color-bg", min: 3, why: "a starred row's star on the page (non-text 3:1)" },
    { fg: "--color-star", bg: "--color-hover", min: 3, why: "a starred row's star on a hovered row (non-text 3:1)" },
    { fg: "--color-danger", bg: "--color-danger-bg", min: 4.5, why: "an error message" },
    { fg: "--color-danger", bg: "--color-surface", min: 4.5, why: "danger text on a card" },
    { fg: "--color-warning", bg: "--color-warning-bg", min: 4.5, why: "a warning message" },
    { fg: "--color-link", bg: "--color-surface", min: 4.5, why: "a link on a card" },
    // The folder chip's actual foreground/background pairing (033 B1). The old
    // pairing (--color-text on --color-border) failed AA, so the chip has its
    // own pair; this check would catch a regression in either theme.
    { fg: "--color-chip-text", bg: "--color-chip-bg", min: 4.5, why: "a folder chip's label" },
    { fg: "--avatar-1-ink", bg: "--avatar-1-bg", min: 4.5, why: "avatar tone 1 initials" },
    { fg: "--avatar-2-ink", bg: "--avatar-2-bg", min: 4.5, why: "avatar tone 2 initials" },
    { fg: "--avatar-3-ink", bg: "--avatar-3-bg", min: 4.5, why: "avatar tone 3 initials" },
    { fg: "--avatar-4-ink", bg: "--avatar-4-bg", min: 4.5, why: "avatar tone 4 initials" },
    { fg: "--avatar-5-ink", bg: "--avatar-5-bg", min: 4.5, why: "avatar tone 5 initials" },
  ];

  for (const [theme, vars] of [
    ["light", lightVars],
    ["dark", darkVars],
  ] as const) {
    for (const check of checks) {
      it(`${theme}: ${check.why} meets ${check.min}:1`, () => {
        const ratio = contrastRatio(colour(vars, check.fg), colour(vars, check.bg));
        expect(ratio, `${check.fg} on ${check.bg} = ${ratio.toFixed(2)}:1`).toBeGreaterThanOrEqual(check.min);
      });
    }
  }
});

describe("tokens: density sets row geometry only", () => {
  const densityBlocks = splitBlocks(tokensCss).filter((b) => b.selector.includes("data-density"));

  it("defines the compact, comfortable and default blocks", () => {
    const selectors = densityBlocks.map((b) => b.selector);
    expect(selectors.some((s) => s.includes('"compact"'))).toBe(true);
    expect(selectors.some((s) => s.includes('"comfortable"'))).toBe(true);
    expect(selectors.some((s) => s.includes('"default"'))).toBe(true);
  });

  it("changes row height and padding, never the global space scale (SPEC §15.7)", () => {
    const rowTokens = ["--row-height", "--row-padding-y", "--row-padding-x"];
    for (const block of densityBlocks) {
      const vars = declarations(block.body);
      for (const name of vars.keys()) {
        expect(rowTokens, `density block ${block.selector} sets ${name}`).toContain(name);
      }
    }

    const compact = variablesFor(tokensCss, (s) => s === '[data-density="compact"]');
    const comfortable = variablesFor(tokensCss, (s) => s === '[data-density="comfortable"]');
    // SPEC §15.7: Default 40 px, Comfortable 48 px, Compact 32 px.
    expect(compact.get("--row-height")).toBe("32px");
    expect(comfortable.get("--row-height")).toBe("48px");
    expect(variablesFor(tokensCss, (s) => s === ":root").get("--row-height")).toBe("40px");
  });

  it("no longer rescales --space-1..3 (the 031 stand-in that violated §15.7)", () => {
    for (const block of densityBlocks) {
      const vars = declarations(block.body);
      expect(vars.has("--space-1")).toBe(false);
      expect(vars.has("--space-2")).toBe(false);
      expect(vars.has("--space-3")).toBe(false);
    }
  });
});

describe("tokens: shipped rail and row layout rules", () => {
  const shellCss = sheet("app/shell/shell.css");

  function ruleWith(selector: string): Block | undefined {
    return rulesIn(shellCss).find((rule) => rule.selector.split(",").map((s) => s.trim()).includes(selector));
  }

  it("clips the Compose launcher's text in the icon rail (033 B6, SPEC §15.9)", () => {
    // The launcher's text is a separate class from the role labels, so it needs
    // its own rail rule; otherwise it overflows the 72 px nav into the list.
    const railLabel = ruleWith(".nav:not(.nav--drawer) .nav__compose-label");
    expect(railLabel, "rail Compose label rule").toBeTruthy();
    const props = properties(railLabel!.body);
    expect(props.get("position")).toBe("absolute");
    expect(props.get("clip")).toBe("rect(0, 0, 0, 0)");
    expect(props.get("overflow")).toBe("hidden");
    expect(props.get("white-space")).toBe("nowrap");
  });

  it("restores the Compose launcher's text when the rail expands (033 B6)", () => {
    const expandedLabel = ruleWith(".nav--expanded:not(.nav--drawer) .nav__compose-label");
    expect(expandedLabel, "expanded Compose label rule").toBeTruthy();
    const props = properties(expandedLabel!.body);
    expect(props.get("position")).toBe("static");
    expect(props.get("clip")).toBe("auto");
    expect(props.get("white-space")).toBe("normal");
  });

  it("sizes the one-line grid rows from the density token, not min-height", () => {
    // The list rows are a one-line grid at wide widths (two lines below 768 px),
    // so the default 50 px height is the shared --row-height token plus the
    // 10 px a single line needs, set with `height`.
    const row = ruleWith(".row");
    expect(row, ".row geometry rule").toBeTruthy();
    const props = properties(row!.body);
    expect(props.get("height")).toBe("calc(var(--row-height) + 10px)");
    expect(props.has("min-height")).toBe(false);
  });

  it("gives a fixed-width sender column and a flexible subject column (velo-zjd)", () => {
    const row = ruleWith(".row");
    const props = properties(row!.body);
    const columns = (props.get("grid-template-columns") ?? "").split(/\s+/);
    expect(columns).toContain("var(--list-sender-w)");
    expect(columns[columns.length - 1]).toBe("auto");
    // The sender width is a viewport-scaled clamp, never a per-row width.
    expect(variablesFor(tokensCss, (s) => s === ":root").get("--list-sender-w")).toMatch(/^clamp\(/);
  });

  it("keeps the left sheet gutter when the navigation is fully collapsed (velo-d1z)", () => {
    const collapsed = ruleWith(".shell:has(.nav--collapsed) .shell__main");
    expect(collapsed, "collapsed-nav sheet gutter rule").toBeTruthy();
    expect(properties(collapsed!.body).get("margin-left")).toBe("var(--sheet-gutter)");
    // The same token drives the right/bottom gutter, so both sides stay equal.
    const main = ruleWith(".shell__main");
    expect(properties(main!.body).get("margin")).toBe("0 var(--sheet-gutter) var(--sheet-gutter) 0");
    expect(variablesFor(tokensCss, (s) => s === ":root").get("--sheet-gutter")).toBe("14px");
  });
});

describe("tokens: every referenced custom property is defined", () => {
  /** definedNames collects each custom property a stylesheet declares. */
  function definedIn(css: string): Set<string> {
    const names = new Set<string>();
    for (const block of splitBlocks(css)) {
      for (const name of declarations(block.body).keys()) {
        names.add(name);
      }
    }

    return names;
  }

  /** referencedNames collects each `var(--x` a stylesheet reads. */
  function referencedIn(css: string): Set<string> {
    const names = new Set<string>();
    for (const match of css.matchAll(/var\(\s*(--[a-z0-9-]+)/g)) {
      names.add(match[1]!);
    }

    return names;
  }

  // The whole app's CSS, plus the tokens, is the definition universe. A token
  // used anywhere must be declared somewhere.
  const defined = new Set<string>();
  for (const [path, css] of Object.entries(sheets)) {
    void path;
    for (const name of definedIn(css)) {
      defined.add(name);
    }
  }

  it("no stylesheet references an undefined custom property", () => {
    const undefinedRefs: string[] = [];
    for (const [path, css] of Object.entries(sheets)) {
      for (const name of referencedIn(css)) {
        if (!defined.has(name)) {
          undefinedRefs.push(`${path}: ${name}`);
        }
      }
    }

    expect(undefinedRefs).toEqual([]);
  });

  it("the compose window reads the shared token names (its dark-mode leak)", () => {
    const compose = sheet("compose/compose.css");
    // The stray names that only worked by fallback hex are gone.
    expect(referencedIn(compose).has("--surface")).toBe(false);
    expect(referencedIn(compose).has("--text")).toBe(false);
    expect(referencedIn(compose).has("--border")).toBe(false);
    expect(referencedIn(compose).has("--accent")).toBe(false);
    expect(referencedIn(compose).has("--danger")).toBe(false);
    expect(referencedIn(compose).has("--color-surface")).toBe(true);
    expect(referencedIn(compose).has("--color-accent")).toBe(true);
  });

  it("the inline reply is not pinned to the docked window's fixed height (velo-ql7)", () => {
    // The docked window sizes from the remembered width/height; an inline reply
    // must keep sizing to its content or the reply card overflows the thread.
    const compose = sheet("compose/compose.css");
    const inline = rulesIn(compose).find((rule) => rule.selector === ".compose.compose--inline");
    expect(inline, ".compose.compose--inline rule").toBeTruthy();
    const props = properties(inline!.body);
    expect(props.get("height")).toBe("auto");
    expect(props.get("width")).toBe("auto");
  });
});
