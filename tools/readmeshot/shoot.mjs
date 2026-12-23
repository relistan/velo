// Signs in to a running Velo seeded by readmeshot and writes the README
// screenshot. Usage: node shoot.mjs <base-url> <username> <password> <out.png>
import { createRequire } from "node:module";

// Playwright is installed with the e2e tier, not at the repo root.
const require = createRequire(new URL("../../e2e/package.json", import.meta.url));
const { chromium } = require("@playwright/test");

const [url, username, password, out] = process.argv.slice(2);
if (!out) {
  console.error("usage: node shoot.mjs <base-url> <username> <password> <out.png>");
  process.exit(2);
}

const browser = await chromium.launch();
const page = await browser.newPage({ viewport: { width: 1440, height: 740 }, deviceScaleFactor: 2 });

await page.goto(url);
await page.getByLabel("Email", { exact: false }).first().fill(username);
await page.getByLabel("Password", { exact: false }).first().fill(password);
await page.getByRole("button", { name: /sign in/i }).click();
await page.getByRole("grid").waitFor();
await page.getByText("Draft agenda for Thursday").first().waitFor();
// The harness account name is not meant to be seen; show an example address.
await page.evaluate((name) => {
  const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
  for (let node = walker.nextNode(); node; node = walker.nextNode()) {
    if (node.nodeValue?.includes(name)) node.nodeValue = node.nodeValue.replace(name, "me@example.com");
  }
}, username);
await page.mouse.move(0, 0);
await page.waitForTimeout(2500);
await page.screenshot({ path: out });
await browser.close();
