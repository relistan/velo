import { defineConfig } from "vite";
import preact from "@preact/preset-vite";
import { bundleSizeCheck } from "./tools/bundle-size/plugin";

// The SPA build (SPEC.md §15.1, §15.10). The bundle-size check runs as a build
// hook so `make web` and `make lint` both fail when the app-shell JavaScript
// exceeds the 150 KB gzipped budget (TESTING.md §10).
export default defineConfig({
  plugins: [preact(), bundleSizeCheck()],
  build: {
    outDir: "dist",
    emptyOutDir: true,
    sourcemap: false,
  },
});
