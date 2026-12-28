import { readdirSync, readFileSync } from "node:fs";
import { dirname, join } from "node:path";
import { fileURLToPath } from "node:url";
import { expect, test } from "../fixtures";
import { advanceBoth, signInAtEpoch } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Enter starts the next line, in the editor, in a reopened draft and in the
// message that is sent (SPEC §15.5). Only a real browser can measure the lines.
const sink = join(dirname(fileURLToPath(import.meta.url)), "..", "..", "deploy", ".sink");

function sentMessage(subject: string): string {
  for (const name of readdirSync(sink).filter((n) => n.endsWith(".eml"))) {
    const raw = readFileSync(join(sink, name), "utf8").replace(/\r\n/g, "\n");
    if (raw.includes(`Subject: ${subject}\n`)) {
      // Undo quoted-printable's soft breaks and escapes; the test text is ASCII.
      return raw.replace(/=\n/g, "").replace(/=([0-9A-F]{2})/g, (_, hex: string) => String.fromCharCode(parseInt(hex, 16)));
    }
  }

  return "";
}

// gaps are the distances between the tops of successive lines, in line heights.
function gaps(body: import("@playwright/test").Locator): Promise<number[]> {
  return body.evaluate((el) => {
    const height = parseFloat(getComputedStyle(el).lineHeight);
    const tops = [...el.children].map((child) => child.getBoundingClientRect().top);

    return tops.slice(1).map((top, i) => Math.round(((top - tops[i]!) / height) * 10) / 10);
  });
}

test("one Enter is one line, through the draft and the sent message", async ({ page, velo }) => {
  await signInAtEpoch(page, velo);
  await page.clock.resume();
  const subject = `Lines ${velo.username}`;

  await page.getByRole("button", { name: strings.compose.title }).click();
  const compose = page.locator("section.compose");
  const to = compose.getByRole("combobox", { name: strings.compose.to });
  await to.pressSequentially("ann@example.test");
  await to.press("Enter");
  await compose.getByLabel(strings.compose.subject).fill(subject);

  const body = compose.getByRole("textbox", { name: strings.compose.body });
  await body.click();
  await body.pressSequentially("one");
  await body.press("Enter");
  await body.pressSequentially("two");
  await body.press("Enter");
  await body.press("Enter");
  await body.pressSequentially("four");
  expect(await gaps(body)).toEqual([1, 1, 1]);

  await compose.getByRole("button", { name: strings.compose.close }).click();
  await expect(compose).toHaveCount(0);

  await page.locator('a[href="/drafts"]').click();
  const reopened = page.locator("section.compose");
  await expect(async () => {
    await page.getByRole("button", { name: strings.shell.refresh }).click();
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText(subject).click();
    await expect(reopened).toBeVisible({ timeout: 2_000 });
  }).toPass({ timeout: 30_000 });

  const reopenedBody = reopened.getByRole("textbox", { name: strings.compose.body });
  await expect(reopenedBody).toContainText("four");
  expect(await gaps(reopenedBody)).toEqual([1, 1, 1]);

  await reopened.getByRole("button", { name: strings.compose.send, exact: true }).click();
  await expect(page.getByRole("status").filter({ hasText: strings.toast.sent })).toBeVisible();
  await expect(async () => {
    await advanceBoth(page, velo, "6s");
    expect(sentMessage(subject)).not.toBe("");
  }).toPass({ timeout: 30_000 });

  const sent = sentMessage(subject);
  expect(sent).toContain("one\ntwo\n\nfour\n");
  expect(sent).toContain("<div>one</div><div>two</div><div><br></div><div>four</div>");
});
