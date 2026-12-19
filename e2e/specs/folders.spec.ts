import { expect, test } from "../fixtures";
import { openFolders, signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Folder-management journeys (TESTING §12.6, SPEC §8.2, §19): create, rename,
// delete an empty folder, and the count-naming confirmation before a
// non-empty folder's mail is deleted. The delete journey proves nothing is
// deleted before the confirmation is accepted.
test.describe("folders", () => {
  async function openFolderActions(page: import("@playwright/test").Page) {
    await page.getByRole("button", { name: strings.shell.foldersActions }).click();
    return page.getByRole("menu", { name: strings.shell.foldersActions });
  }

  test("creates a folder and shows it in the navigation", async ({ page, velo }) => {
    await signIn(page, velo);
    const menu = await openFolderActions(page);
    await menu.getByRole("menuitem", { name: strings.shell.newFolder }).click();

    const dialog = page.getByRole("dialog", { name: strings.shell.foldersActions });
    await dialog.getByRole("textbox").fill("Projects");
    await dialog.getByRole("button", { name: strings.shell.newFolder }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.shell.folderCreated })).toBeVisible();
    await openFolders(page);
    await expect(page.getByRole("link", { name: "Projects", exact: true })).toBeVisible();
  });

  test("renames the open folder", async ({ page, velo }) => {
    await signIn(page, velo);
    // Open the seeded Bulk folder so the rename/delete actions target it.
    await openFolders(page);
    await page.getByRole("link", { name: "Bulk", exact: true }).click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Bulk message 01");

    const menu = await openFolderActions(page);
    await menu.getByRole("menuitem", { name: strings.shell.renameFolder }).click();
    const dialog = page.getByRole("dialog", { name: strings.shell.foldersActions });
    await dialog.getByRole("textbox").fill("Bulk mail");
    await dialog.getByRole("button", { name: strings.shell.renameFolder }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.shell.folderRenamed })).toBeVisible();
    await expect(page.getByRole("link", { name: "Bulk mail", exact: true })).toBeVisible();
  });

  test("deletes an empty folder", async ({ page, velo }) => {
    await signIn(page, velo);
    const menu = await openFolderActions(page);
    await menu.getByRole("menuitem", { name: strings.shell.newFolder }).click();
    const create = page.getByRole("dialog", { name: strings.shell.foldersActions });
    await create.getByRole("textbox").fill("Scratch");
    await create.getByRole("button", { name: strings.shell.newFolder }).click();
    await openFolders(page);
    await page.getByRole("link", { name: "Scratch", exact: true }).click();

    const deleteMenu = await openFolderActions(page);
    await deleteMenu.getByRole("menuitem", { name: strings.shell.deleteFolder }).click();
    const confirm = page.getByRole("dialog", { name: strings.shell.foldersActions });
    await expect(confirm).toContainText(strings.shell.deleteFolderPrompt);
    await confirm.getByRole("button", { name: strings.shell.deleteFolder }).click();

    await expect(page.getByRole("status").filter({ hasText: strings.shell.folderDeleted })).toBeVisible();
    await openFolders(page);
    await expect(page.getByRole("link", { name: "Scratch", exact: true })).toHaveCount(0);
  });

  test("names the count and deletes nothing before a non-empty folder is confirmed", async ({ page, velo }) => {
    await signIn(page, velo);
    // Bulk carries 30 seeded messages.
    await openFolders(page);
    await page.getByRole("link", { name: "Bulk", exact: true }).click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Bulk message 01");

    // The count confirmation is the browser's blocking confirm (the store's
    // injected confirm seam). Capture its message, then dismiss it: the folder
    // and its mail must survive an unconfirmed delete (SPEC §8.2).
    let prompt = "";
    page.once("dialog", (dialog) => {
      prompt = dialog.message();
      void dialog.dismiss();
    });

    const menu = await openFolderActions(page);
    await menu.getByRole("menuitem", { name: strings.shell.deleteFolder }).click();
    const dialog = page.getByRole("dialog", { name: strings.shell.foldersActions });
    await dialog.getByRole("button", { name: strings.shell.deleteFolder }).click();

    await expect.poll(() => prompt).toBe(strings.shell.deleteFolderNonEmptyConfirm.replace("{count}", "30"));

    // Nothing was deleted: the folder and its mail are still there.
    await openFolders(page);
    await page.getByRole("link", { name: "Bulk", exact: true }).click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Bulk message 01");
  });
});
