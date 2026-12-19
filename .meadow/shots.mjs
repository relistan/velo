// Screenshots of the running preview (and of the Meadow mockups for reference).
// Usage: node .meadow/shots.mjs <preview-base-url> <out-dir>
import { createRequire } from "node:module";
import { mkdirSync, rmSync } from "node:fs";
import { resolve } from "node:path";
import { pathToFileURL } from "node:url";

const require = createRequire(import.meta.url);
const { chromium } = require("../e2e/node_modules/playwright");

const [base, outDir] = process.argv.slice(2);
rmSync(outDir, { recursive: true, force: true });
mkdirSync(outDir, { recursive: true });

const browser = await chromium.launch();
const made = [];
const layout = [];

async function shot(name, { width, height = 900, scheme = "light" }, steps) {
  const ctx = await browser.newContext({ viewport: { width, height }, colorScheme: scheme, deviceScaleFactor: 1 });
  const page = await ctx.newPage();
  const errors = [];
  page.on("pageerror", (e) => errors.push(String(e)));
  await page.goto(`${base}/preview.html`);
  await page.getByRole("grid").first().waitFor({ timeout: 15000 });
  if (steps) await steps(page);
  await page.waitForTimeout(250);
  if (name.startsWith("inbox-")) {
    // Objective alignment numbers: the search box should start on the sheet's
    // left edge (the main pane), and the nav column should be as wide as the
    // brand block above it.
    layout.push(
      await page.evaluate(
        ([n]) => {
          const left = (sel) => document.querySelector(sel)?.getBoundingClientRect().left ?? null;
          const width = (sel) => document.querySelector(sel)?.getBoundingClientRect().width ?? null;
          return {
            shot: n,
            searchLeft: left(".searchbar"),
            mainLeft: left(".shell__main"),
            navWidth: width(".nav"),
            brandWidth: width(".topbar__brand"),
            scrollsWholePage: document.documentElement.scrollHeight > window.innerHeight + 1,
          };
        },
        [name],
      ),
    );
  }
  await page.screenshot({ path: `${outDir}/${name}.png` });
  made.push(`${name}.png${errors.length ? "  (page errors: " + errors.join("; ") + ")" : ""}`);
  await ctx.close();
}

const openThread = async (page) => {
  await page.getByText("Quarterly planning notes").first().click();
  await page.getByRole("heading", { level: 1 }).waitFor({ timeout: 15000 });
  await page.waitForTimeout(600);
};

for (const scheme of ["light", "dark"]) {
  for (const width of [1440, 1280, 1000, 768, 375]) {
    await shot(`inbox-${width}-${scheme}`, { width, scheme });
  }
  await shot(`selection-1440-${scheme}`, { width: 1440, scheme }, async (page) => {
    const boxes = page.getByRole("checkbox", { name: /^Select (?!all)/ });
    await boxes.nth(2).check();
    await boxes.nth(3).check();
  });
  await shot(`message-1440-${scheme}`, { width: 1440, scheme }, openThread);
  await shot(`compose-1440-${scheme}`, { width: 1440, scheme }, async (page) => {
    await page.getByRole("button", { name: "Compose" }).first().click();
    await page.getByRole("region", { name: /New Message|Compose/i }).first().waitFor({ timeout: 10000 }).catch(() => {});
  });
}
await shot("message-375-light", { width: 375 }, openThread);
await shot("compose-375-light", { width: 375 }, async (page) => {
  await page.getByRole("button", { name: "Compose" }).first().click().catch(() => {});
});
await shot("reply-1440-light", { width: 1440 }, async (page) => {
  await openThread(page);
  await page.getByRole("button", { name: "Reply", exact: true }).first().click();
  await page.waitForTimeout(500);
});

// Reference: the approved mockups, at the same 1280 width.
for (const name of ["meadow", "meadow-message", "meadow-compose", "meadow-reply"]) {
  const ctx = await browser.newContext({ viewport: { width: 1320, height: 1000 } });
  const page = await ctx.newPage();
  await page.goto(pathToFileURL(resolve(`docs/design/meadow/${name}.html`)).href);
  await page.waitForTimeout(300);
  await page.locator(".stage-wrap").screenshot({ path: `${outDir}/ref-${name}.png` });
  made.push(`ref-${name}.png`);
  await ctx.close();
}

await browser.close();
const { writeFileSync } = await import("node:fs");
writeFileSync(`${outDir}/layout.json`, JSON.stringify(layout, null, 2) + "\n");
made.push("layout.json");
console.log(made.join("\n"));
