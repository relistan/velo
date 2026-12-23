// Signs in to a running Velo seeded by readmeshot and writes the README
// screenshots: the inbox, then the first message open for reading.
// Usage: node shoot.mjs <base-url> <username> <password> <inbox.png> <message.png>
import { createRequire } from "node:module";

// Playwright is installed with the e2e tier, not at the repo root.
const require = createRequire(new URL("../../e2e/package.json", import.meta.url));
const { chromium } = require("@playwright/test");

const [url, username, password, inboxOut, messageOut] = process.argv.slice(2);
if (!messageOut) {
  console.error("usage: node shoot.mjs <base-url> <username> <password> <inbox.png> <message.png>");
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
async function anonymize() {
  await page.evaluate((name) => {
    const walker = document.createTreeWalker(document.body, NodeFilter.SHOW_TEXT);
    for (let node = walker.nextNode(); node; node = walker.nextNode()) {
      if (node.nodeValue?.includes(name)) node.nodeValue = node.nodeValue.replace(name, "me@example.com");
    }
  }, username);
  await page.mouse.move(0, 0);
  await page.waitForTimeout(2500);
}

await anonymize();
await page.screenshot({ path: inboxOut });

await page.setViewportSize({ width: 1440, height: 720 });
await page.getByText("Draft agenda for Thursday").first().click();
await page.getByRole("heading", { name: /Draft agenda for Thursday/ }).waitFor();
// Opening the message toasts "Marked as read"; keep it out of the shot.
await page.getByRole("button", { name: /dismiss|close/i }).first().click().catch(() => {});
await anonymize();
await page.screenshot({ path: messageOut });
await browser.close();
