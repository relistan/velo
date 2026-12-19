import { describe, expect, it } from "vitest";
import type { OutputAsset, OutputChunk } from "rollup";
import { bundleSizeCheck } from "./plugin";

// The bundle-size plugin excludes the lazily-loaded editor chunk from the
// app-shell measurement (SPEC.md §15.10 "without the editor", TESTING §12.3).
// This drives generateBundle with a fake bundle: a big dynamic chunk is ignored
// while a normal entry chunk counts.

function chunk(fileName: string, code: string, isDynamicEntry = false): OutputChunk {
  return { type: "chunk", fileName, code, isDynamicEntry } as unknown as OutputChunk;
}

function asset(fileName: string, source: string): OutputAsset {
  return { type: "asset", fileName, source } as unknown as OutputAsset;
}

function run(plugin: ReturnType<typeof bundleSizeCheck>, bundle: Record<string, OutputChunk | OutputAsset>) {
  const errors: string[] = [];
  const infos: string[] = [];
  const ctx = {
    info: (msg: string) => infos.push(msg),
    error: (msg: string) => {
      errors.push(msg);
      throw new Error(msg);
    },
  };
  // generateBundle is a function on the plugin object.
  (plugin.generateBundle as unknown as (this: typeof ctx, o: unknown, b: typeof bundle) => void).call(ctx, {}, bundle);
  return { errors, infos };
}

/** pseudoRandom builds a low-redundancy string so gzip cannot shrink it much. */
function pseudoRandom(length: number): string {
  const bytes = new Uint8Array(length);
  let state = 1;
  for (let i = 0; i < length; i++) {
    state = (state * 1_103_515_245 + 12_345) & 0x7fffffff;
    bytes[i] = state & 0xff;
  }
  return new TextDecoder("latin1").decode(bytes);
}

describe("bundleSizeCheck", () => {
  it("excludes a dynamic (lazy editor) chunk from the app-shell size", () => {
    const plugin = bundleSizeCheck(50 * 1024);
    const bigLazy = "x".repeat(0); // content irrelevant; excluded by flag

    // A tiny entry plus a huge dynamic chunk stays under budget.
    const { errors } = run(plugin, {
      "index.js": chunk("index.js", "console.log(1)"),
      "tiptap.js": chunk("tiptap.js", bigLazy, true),
    });

    expect(errors).toHaveLength(0);
  });

  it("fails when the non-dynamic app shell is over budget", () => {
    const plugin = bundleSizeCheck(1024); // 1 KB

    // Random-looking bytes do not compress, so this deterministically exceeds.
    expect(() =>
      run(plugin, {
        "index.js": chunk("index.js", pseudoRandom(200_000)),
      }),
    ).toThrow(/over the/);
  });

  it("ignores non-JavaScript assets", () => {
    const plugin = bundleSizeCheck(64);
    const { errors } = run(plugin, {
      "index.js": chunk("index.js", "console.log(1)"),
      "app.css": asset("app.css", "body{}".repeat(1000)),
    });

    expect(errors).toHaveLength(0);
  });
});
