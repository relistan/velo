import { expect, test } from "../fixtures";
import { signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Search journeys (TESTING §12.6, SPEC §11.2/§11.3, §19): an operator query
// typed in the bar, the advanced form building a query, and the "Searching
// older mail…" notice clearing when the server pass merges its hits.
test.describe("search", () => {
  test("filters the inbox with an operator query", async ({ page, velo }) => {
    await signIn(page, velo);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });

    await page.getByRole("searchbox", { name: strings.search.label }).fill("subject:kickoff");
    await page.getByRole("searchbox", { name: strings.search.label }).press("Enter");

    await expect(page).toHaveURL(/\/search\//);
    await expect(grid).toContainText("Project kickoff");
    await expect(grid).not.toContainText("Lunch on Friday");
  });

  test("builds a query from the advanced form", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("button", { name: strings.search.advancedToggle }).click();

    const form = page.getByRole("group", { name: strings.search.formLegend });
    await form.getByLabel(strings.search.hasWords).fill("Welcome");
    await form.getByRole("button", { name: strings.search.submit }).click();

    await expect(page).toHaveURL(/\/search\//);
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Welcome to Velo");
  });

  test("merges a server pass and clears the older-mail notice", async ({ page, velo }) => {
    await signIn(page, velo);
    // A text query with a sound server plan answers from the cache at once and
    // says `searching` while the pass runs, which is what drives the SPA's
    // "Searching older mail…" notice (SPEC §11.2, §14.3).
    await page.getByRole("searchbox", { name: strings.search.label }).fill("Bulk");
    await page.getByRole("searchbox", { name: strings.search.label }).press("Enter");

    const notice = page.getByText(strings.search.searching);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });

    await expect(notice).toBeVisible();
    await expect(grid).toContainText("Bulk message");

    // The server pass merges its hits and publishes search_more, which drops the
    // notice while the results stay (SPEC §11.2). The SPA's own notice deadline
    // is 30 s, so requiring the notice to go well before it proves the merge, not
    // the deadline, cleared it.
    await expect(notice).toHaveCount(0, { timeout: 10_000 });
    await expect(grid).toContainText("Bulk message");
  });

  test("clears the older-mail notice when a repeated query has nothing left to merge", async ({ page, velo }) => {
    await signIn(page, velo);
    const box = page.getByRole("searchbox", { name: strings.search.label });
    const notice = page.getByText(strings.search.searching);
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });

    await box.fill("Bulk");
    await box.press("Enter");
    await expect(notice).toBeVisible();
    await expect(notice).toHaveCount(0, { timeout: 10_000 });

    // The first pass cached the text of every hit, so a reload's pass has nothing
    // to merge. It still finishes its scope, which ends the notice well before
    // the SPA's 30 s deadline (SPEC §11.2).
    await page.reload();
    await expect(grid).toContainText("Bulk message");
    await expect(notice).toHaveCount(0, { timeout: 10_000 });
    await expect(grid).toContainText("Bulk message");
  });
});
