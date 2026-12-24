import { expect, test } from "../fixtures";
import { openFolders, signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Action journeys (TESTING §12.6, SPEC §15.2/§15.4, §8.4): archive with Undo,
// star, and a select-all delete. Each runs against real server-held mail, so a
// toast means the worker accepted the action, not a fake.
test.describe("actions", () => {
  test("archives a conversation and Undo restores it", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    const row = grid.getByRole("row").filter({ hasText: "Project kickoff" });
    await row.hover();
    await row.getByRole("button", { name: strings.actions.archive }).click();

    const toast = page.getByRole("status").filter({ hasText: strings.actions.archived });
    await expect(toast).toBeVisible();
    await expect(grid).not.toContainText("Project kickoff");

    await toast.getByRole("button", { name: strings.toast.undo }).click();
    await expect(grid).toContainText("Project kickoff");
  });

  test("stars a conversation from the row and persists after refresh", async ({ page, velo }) => {
    await signIn(page, velo);
    const row = page.getByRole("row").filter({ hasText: "Lunch on Friday" });
    await row.getByRole("button", { name: strings.shell.starRow }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.actions.starred })).toBeVisible();
    await expect(row.getByRole("button", { name: strings.shell.unstarRow })).toHaveAttribute("aria-pressed", "true");

    await page.locator('a[href="/starred"]').click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Lunch on Friday");
  });

  test("shows a star and unstar in Starred at once, in this tab and another", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    // Visit Starred first, so this tab holds a cached, empty copy of it.
    await page.locator('a[href="/starred"]').click();
    await expect(page.getByText(strings.shell.empty)).toBeVisible();

    const other = await page.context().newPage();
    await other.goto(`${velo.url}/starred`);
    await expect(other.getByText(strings.shell.empty)).toBeVisible();

    await page.locator('a[href="/inbox"]').click();
    const row = grid.getByRole("row").filter({ hasText: "Lunch on Friday" });
    await row.getByRole("button", { name: strings.shell.starRow }).click();
    await page.locator('a[href="/starred"]').click();
    await expect(grid).toContainText("Lunch on Friday");
    await expect(other.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Lunch on Friday");

    await row.getByRole("button", { name: strings.shell.unstarRow }).click();
    await expect(page.getByText(strings.shell.empty)).toBeVisible();
    await expect(other.getByText(strings.shell.empty)).toBeVisible();
  });

  test("select-all then delete moves the selection to Trash", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    await expect(grid).toContainText("Welcome to Velo");

    const toolbar = page.getByRole("toolbar", { name: strings.shell.listLabel });
    await toolbar.getByRole("button", { name: strings.shell.selectLabel }).click();
    await page.getByRole("menuitem", { name: strings.shell.selectAll }).click();
    await expect(toolbar.getByText(strings.shell.selectionCount.replace("{count}", "3"))).toBeVisible();

    await toolbar.getByRole("button", { name: strings.actions.delete }).click();
    await expect(page.getByRole("status").filter({ hasText: strings.actions.deleted })).toBeVisible();
    // Everything on the page was deleted, so the list shows its empty state.
    await expect(page.getByText(strings.shell.empty)).toBeVisible();

    // The role-view Trash link (href /trash) is distinct from any custom folder
    // named Trash (href /folder/Trash); target the role view.
    await page.locator('a[href="/trash"]').click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Welcome to Velo");
  });

  test("deletes one conversation from its hover control", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    const row = grid.getByRole("row").filter({ hasText: "Project kickoff" });
    await row.hover();
    await row.getByRole("button", { name: strings.actions.delete }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.actions.deleted })).toBeVisible();
    await expect(grid).not.toContainText("Project kickoff");
    // The rest of the inbox is untouched.
    await expect(grid).toContainText("Welcome to Velo");

    await page.locator('a[href="/trash"]').click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Project kickoff");
  });

  test("files one conversation in Spam through the Move to picker", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    const row = grid.getByRole("row").filter({ hasText: "Lunch on Friday" });
    await row.getByRole("checkbox").check();

    // There is no Report spam control (velo-qu8): Spam is reached by moving. The
    // picker lists folders by their server name, which for the Spam role is Junk.
    const toolbar = page.getByRole("toolbar", { name: strings.shell.listLabel });
    await expect(toolbar.getByRole("button", { name: /spam/i })).toHaveCount(0);
    await toolbar.getByRole("button", { name: strings.actions.moveTo }).click();
    const picker = page.getByRole("dialog", { name: strings.keyboard.folderPickerTitle });
    await picker.getByRole("button", { name: "Junk", exact: true }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.actions.moved })).toBeVisible();
    await expect(grid).not.toContainText("Lunch on Friday");

    await page.locator('a[href="/spam"]').click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Lunch on Friday");
  });

  test("moves one conversation to a folder through the picker", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    const row = grid.getByRole("row").filter({ hasText: "Project kickoff" });
    await row.getByRole("checkbox").check();

    const toolbar = page.getByRole("toolbar", { name: strings.shell.listLabel });
    await toolbar.getByRole("button", { name: strings.actions.moveTo }).click();
    const picker = page.getByRole("dialog", { name: strings.keyboard.folderPickerTitle });
    await picker.getByRole("button", { name: "Bulk", exact: true }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.actions.moved })).toBeVisible();
    await expect(grid).not.toContainText("Project kickoff");

    await openFolders(page);
    await page.getByRole("link", { name: "Bulk", exact: true }).click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Project kickoff");
  });

  test("Undo after the server deadline reports that the action cannot be undone", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    const row = grid.getByRole("row").filter({ hasText: "Project kickoff" });
    await row.hover();
    await row.getByRole("button", { name: strings.actions.archive }).click();

    const toast = page.getByRole("status").filter({ hasText: strings.actions.archived });
    await expect(toast).toBeVisible();
    await expect(grid).not.toContainText("Project kickoff");

    // Step the server past the 30 s action-undo window. The page clock is not
    // advanced, so the toast is still on screen to click.
    await velo.advance("31s");
    await toast.getByRole("button", { name: strings.toast.undo }).click();

    await expect(page.getByRole("alert").filter({ hasText: "That action can't be undone." })).toBeVisible();
    // The archive stands: the row is still out of the inbox.
    await expect(grid).not.toContainText("Project kickoff");
  });
});
