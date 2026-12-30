import { expect, test, type Page } from "../fixtures";
import { openFolders, signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Responsive journeys (TESTING §12.6; SPEC §15.9). CSS-first layout is asserted
// by the browser at the three breakpoints: just below 1280 px collapses to the
// icon rail, below 768 px is a single column with a drawer and a full-screen
// compose, and hover row actions move into the selection toolbar.
async function width(page: Page, px: number): Promise<void> {
  await page.setViewportSize({ width: px, height: 900 });
}

test.describe("responsive layout", () => {
  test("collapses to the icon rail just below 1280 px", async ({ page, velo }) => {
    await signIn(page, velo);
    await width(page, 1279);

    const nav = page.getByRole("navigation", { name: strings.shell.navLabel });
    await expect(nav).toBeVisible();
    const box = await nav.boundingBox();
    expect(box?.width ?? 0).toBeLessThanOrEqual(80);

    // Every view stays reachable by accessible name even though the label is
    // clipped to the rail, so the glyph never stands alone.
    for (const view of ["inbox", "starred", "sent", "drafts", "all", "spam", "trash"] as const) {
      await expect(nav.getByRole("link", { name: strings.shell.views[view] })).toBeVisible();
    }
    // The folder tree is not part of the rail (it would be unfocusable noise).
    await expect(nav.getByRole("link", { name: "Bulk", exact: true })).toHaveCount(0);
  });

  test("expands the rail to reveal labels and the folder tree", async ({ page, velo }) => {
    await signIn(page, velo);
    await width(page, 1000);

    const nav = page.getByRole("navigation", { name: strings.shell.navLabel });
    const menu = page.locator(".topbar").getByRole("button", { name: strings.shell.menuButton });
    await expect(menu).toHaveAttribute("aria-expanded", "false");
    await menu.click();

    await expect(menu).toHaveAttribute("aria-expanded", "true");
    const box = await nav.boundingBox();
    expect(box?.width ?? 0).toBeGreaterThanOrEqual(160);
    // The Folders section starts collapsed; open it to reveal the tree.
    await openFolders(page);
    await expect(nav.getByRole("link", { name: "Bulk", exact: true })).toBeVisible();
  });

  test("is single column with a drawer below 768 px", async ({ page, velo }) => {
    // Resize before the app loads: the viewport seam reads matchMedia once at
    // startup and follows it on change, so the initial breakpoint must be right.
    await width(page, 375);
    await signIn(page, velo);

    const nav = page.getByRole("navigation", { name: strings.shell.navLabel });
    // The drawer starts closed: it is not merely off-screen, it leaves the
    // accessibility tree (so it reads as hidden, not as a distant target).
    await expect(nav).toBeHidden();

    const menu = page.locator(".topbar").getByRole("button", { name: strings.shell.menuButton });
    await menu.click();
    await expect(nav).toBeVisible();
    await expect(page.getByRole("button", { name: strings.shell.drawerClose })).toBeVisible();
    // The first Esc leaves the focused search field (the dispatcher's field
    // rule); a second page-level Esc then closes the drawer, as a keyboard user
    // moving out of the field expects.
    await page.keyboard.press("Escape");
    await page.keyboard.press("Escape");
    await expect(nav).toBeHidden();

    // The list alone takes the full width: no navigation column beside it.
    const main = page.locator("#velo-main");
    const mainBox = await main.boundingBox();
    expect(mainBox?.width ?? 0).toBeGreaterThanOrEqual(370);

    // Row hover actions are hidden; the selection toolbar carries them.
    const row = page.getByRole("row").filter({ hasText: "Project kickoff" });
    await row.hover();
    await expect(row.getByRole("button", { name: strings.actions.archive })).toHaveCount(0);
    const toolbar = page.getByRole("toolbar", { name: strings.shell.listLabel });
    await expect(toolbar.getByRole("group", { name: strings.actions.toolbarLabel })).toBeVisible();
    await expect(toolbar.getByRole("button", { name: strings.actions.archive })).toBeVisible();
  });

  test("opens compose full-screen below 768 px", async ({ page, velo }) => {
    await width(page, 375);
    await signIn(page, velo);
    // Below 768 px the Compose button lives in the navigation drawer, so open
    // the drawer first (the top-bar menu button is the only always-visible one).
    await page.locator(".topbar").getByRole("button", { name: strings.shell.menuButton }).click();
    await page
      .getByRole("navigation", { name: strings.shell.navLabel })
      .getByRole("button", { name: strings.compose.title })
      .click();

    const compose = page.locator("section.compose");
    await expect(compose).toBeVisible();
    // The entrance animation translates the window up 12px; wait for it to end
    // so the box reflects the settled layout, not a mid-animation transform.
    await compose.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
    const box = await compose.boundingBox();
    const viewport = page.viewportSize();
    expect(Math.round(box?.x ?? -1)).toBe(0);
    expect(Math.round(box?.y ?? -1)).toBe(0);
    expect(Math.round(box?.width ?? 0)).toBe(viewport?.width ?? 0);
    expect(Math.round(box?.height ?? 0)).toBe(viewport?.height ?? 0);
    // The docked rounded top is gone.
    const radius = await compose.evaluate((el) => getComputedStyle(el).borderTopLeftRadius);
    expect(radius).toBe("0px");
  });

  test("opens a conversation single-column below 768 px", async ({ page, velo }) => {
    await width(page, 375);
    await signIn(page, velo);
    await page.getByText("Project kickoff", { exact: true }).click();

    const heading = page.getByRole("heading", { name: "Project kickoff" });
    await expect(heading).toBeVisible();
    await expect(page.locator("article.conversation")).toBeVisible();
    // The list is gone; the conversation takes the whole main column.
    await expect(page.locator("#velo-main table.list")).toHaveCount(0);
    const main = await page.locator("#velo-main").boundingBox();
    expect(main?.width ?? 0).toBeGreaterThanOrEqual(370);
  });
});
