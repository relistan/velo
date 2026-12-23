import { expect, test } from "../fixtures";
import { signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Keyboard journeys (TESTING §12.6, SPEC §15.6, §15.8, §19): the help dialog
// lists the shortcut table, a shortcut acts with focus moving to the result,
// and typing in a field suppresses the single-key shortcuts.
test.describe("keyboard", () => {
  test("opens the shortcut help with ? and lists the table", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.keyboard.press("?");
    const dialog = page.getByRole("dialog", { name: strings.keyboard.helpTitle });
    await expect(dialog).toBeVisible();
    // The table is rendered from the one key map as a definition list: every
    // binding is a paired key/label row, and representative pairs are concrete.
    const rows = dialog.locator(".shortcut-row");
    await expect(rows).not.toHaveCount(0);
    await expect(dialog.locator("kbd").filter({ hasText: /^c$/ })).toHaveCount(1);
    await expect(dialog.locator("kbd").filter({ hasText: /^e, y$/ })).toHaveCount(1);
    // "Archive" is also a prefix of "Archive and go newer/older", so match the
    // label cell exactly to pick the plain Archive row.
    const archiveRow = dialog.locator(".shortcut-row").filter({
      has: page.locator(".shortcut-row__label").getByText(strings.keyboard.labels.archive, { exact: true }),
    });
    await expect(archiveRow).toHaveCount(1);
    await expect(archiveRow).toContainText("e, y");
  });

  test("moves through the help dialog by keyboard and closes it with Esc", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    // A keyboard user opens help from the list without touching the pointer.
    await grid.getByRole("row").first().focus();
    await page.keyboard.press("?");

    const dialog = page.getByRole("dialog", { name: strings.keyboard.helpTitle });
    await expect(dialog).toBeVisible();
    // Focus starts inside the dialog and Tab keeps it there. It moves in an
    // effect that runs after the dialog has painted, so wait for it.
    await expect(dialog.getByRole("button", { name: strings.keyboard.helpClose })).toBeFocused();
    await page.keyboard.press("Tab");
    await page.keyboard.press("Tab");
    expect(await dialog.evaluate((el) => el.contains(document.activeElement))).toBe(true);

    // Esc closes the dialog through the dispatcher and focus returns to the list.
    await page.keyboard.press("Escape");
    await expect(dialog).toHaveCount(0);
    const focused = await page.evaluate(() => document.activeElement?.getAttribute("role") ?? "");
    expect(focused).toBe("row");
  });

  test("`c` opens the compose window", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.keyboard.press("c");
    const compose = page.getByRole("region", { name: strings.compose.newMessage });
    await expect(compose).toBeVisible();
    await compose.getByRole("button", { name: strings.compose.close }).click();
    await expect(compose).toHaveCount(0);
  });

  test("opens the selected row with o and moves focus to the heading", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    // Focus the first row, then open it.
    await grid.getByRole("row").first().focus();
    await page.keyboard.press("o");
    const heading = page.getByRole("heading", { name: "Welcome to Velo" });
    await expect(heading).toBeVisible();
    await expect(heading).toBeFocused();
  });

  test("suppresses single-key shortcuts while typing in the search field", async ({ page, velo }) => {
    await signIn(page, velo);
    const search = page.getByRole("searchbox", { name: strings.search.label });
    await search.click();
    await search.pressSequentially("cecil");
    // The literal text is in the field and no compose window opened.
    await expect(search).toHaveValue("cecil");
    await expect(page.getByRole("region", { name: strings.compose.newMessage })).toHaveCount(0);
  });
});
