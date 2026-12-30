import { expect, test } from "../fixtures";
import { openFolders, signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// List journeys (TESTING §12.6, SPEC §15.3, §19): the inbox list, pagination
// boundaries, and opening a conversation from a row.
test.describe("list", () => {
  test("shows the seeded inbox and opens a conversation", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: "Messages" });
    await expect(grid).toContainText("Welcome to Velo");
    await expect(grid).toContainText("Project kickoff");
    // The snippet, read from the server's copy of the body (SPEC §9.4).
    await expect(grid).toContainText("Hi there, This is Project kickoff.");

    await grid.getByText("Welcome to Velo", { exact: true }).click();
    await expect(page.getByRole("heading", { name: "Welcome to Velo" })).toBeVisible();
    await expect(page.getByRole("button", { name: strings.conversation.back })).toBeVisible();
  });

  test("paginates when more mail than one page exists", async ({ page, velo }) => {
    await page.goto(velo.url);
    await page.getByLabel(strings.signIn.usernameLabel, { exact: true }).fill(velo.username);
    await page.getByLabel(strings.signIn.passwordLabel, { exact: true }).fill("canary-password");
    await page.getByRole("button", { name: strings.signIn.submit }).click();
    await expect(page.getByRole("grid", { name: "Messages" })).toBeVisible();

    // A 25-message page makes the 30-message Bulk folder span two pages, so both
    // boundaries are observable without seeding extra mail.
    await page.getByLabel(strings.settings.title).click();
    await page.getByLabel(strings.settings.pageSizeLabel).selectOption("25");
    await page.getByRole("button", { name: strings.settings.save }).click();
    await expect(page.getByText(strings.settings.saved)).toBeVisible();

    await openFolders(page);
    await page.getByRole("link", { name: "Bulk", exact: true }).click();
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    await expect(grid).toContainText("Bulk message 01");

    const pagination = page.locator(".pagination__range");
    await expect(pagination).toContainText("1–25 of 30");

    const prev = page.getByRole("button", { name: strings.shell.prevPage });
    const next = page.getByRole("button", { name: strings.shell.nextPage });
    await expect(prev).toBeDisabled();
    await expect(next).toBeEnabled();

    await next.click();
    await expect(pagination).toContainText("26–30 of 30");
    await expect(grid).toContainText("Bulk message 30");
    await expect(prev).toBeEnabled();
    await expect(next).toBeDisabled();
  });

  test("folds quoted history inside the body frame and reveals it", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    await grid.getByText("Welcome to Velo", { exact: true }).click();
    await expect(page.getByRole("heading", { name: "Welcome to Velo" })).toBeVisible();

    const frame = page.frameLocator(`iframe[title="${strings.message.iframeTitle}"]`);
    const quote = frame.locator("div.velo-quote").first();
    const toggle = frame.getByRole("button", { name: strings.message.showQuoted });

    // The newest text stays visible, the quoted history is folded (038, §13.2).
    await expect(frame.getByText(/This is Welcome to Velo\./)).toBeVisible();
    await expect(toggle).toBeVisible();
    await expect(quote).toBeHidden();

    await toggle.click();
    await expect(quote).toBeVisible();
    await expect(frame.getByRole("button", { name: strings.message.hideQuoted })).toBeVisible();
  });
});
