import { expect, test, type Page } from "../fixtures";
import { expectNoAxeViolations, signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// The accessibility matrix (TESTING §12.6; SPEC §15.7, §15.8, §15.9). Every main
// screen is scanned in light and dark at desktop and at the two smaller
// breakpoints, so a violation fails the tier rather than only the unit tests.
type Screen = "sign-in" | "list" | "conversation" | "compose" | "search" | "settings" | "help";
type Width = 1440 | 1280 | 768 | 375;

const screens: readonly Screen[] = ["sign-in", "list", "conversation", "compose", "search", "settings", "help"];
const widths: readonly Width[] = [1440, 1280, 768, 375];

/** open drives the app to one screen. The sign-in screen is reached signed out;
 * every other screen starts from a signed-in shell. */
async function open(page: Page, screen: Screen, velo: Parameters<typeof signIn>[1]): Promise<void> {
  if (screen === "sign-in") {
    await page.goto(velo.url);
    await expect(page.getByRole("heading", { name: strings.signIn.title })).toBeVisible();
    return;
  }

  await signIn(page, velo);

  switch (screen) {
    case "list":
      await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Project kickoff");
      return;
    case "conversation":
      await page.getByText("Project kickoff", { exact: true }).click();
      await expect(page.getByRole("heading", { name: "Project kickoff" })).toBeVisible();
      return;
    case "compose":
      // Below 768 px Compose lives in the drawer, which starts closed.
      if ((page.viewportSize()?.width ?? 0) < 768) {
        await page.locator(".topbar").getByRole("button", { name: strings.shell.menuButton }).click();
      }
      await page.getByRole("button", { name: strings.compose.title }).click();
      const compose = page.locator("section.compose");
      await expect(compose).toBeVisible();
      // The entrance fade blends colours; scan the settled window, not a frame
      // mid-animation.
      await compose.evaluate((el) => Promise.all(el.getAnimations().map((a) => a.finished)));
      return;
    case "search":
      await page.getByRole("searchbox", { name: strings.search.label }).fill("subject:kickoff");
      await page.getByRole("searchbox", { name: strings.search.label }).press("Enter");
      await expect(page).toHaveURL(/\/search\//);
      await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Project kickoff");
      return;
    case "settings":
      await page.getByRole("button", { name: strings.settings.title }).click();
      await expect(page.getByRole("heading", { name: strings.settings.title })).toBeVisible();
      return;
    case "help":
      await page.keyboard.press("?");
      await expect(page.getByRole("dialog", { name: strings.keyboard.helpTitle })).toBeVisible();
      return;
  }
}

test.describe("axe", () => {
  for (const screen of screens) {
    for (const width of widths) {
      test(`${screen} at ${width}px is clean in light and dark`, async ({ page, velo }) => {
        await page.setViewportSize({ width, height: 900 });

        for (const theme of ["light", "dark"] as const) {
          // Start each theme signed out: the first iteration establishes a
          // session, and a reused cookie jar would make the sign-in screen
          // silently land on the list instead.
          await page.context().clearCookies();
          // The session theme defaults to "system", so the OS preference is the
          // one deterministic theme control and it applies to sign-in too.
          await page.emulateMedia({ colorScheme: theme });
          await open(page, screen, velo);
          await expect(page.locator("html")).toHaveAttribute("data-theme", theme);
          await expectNoAxeViolations(page, `${screen} @ ${width}px (${theme})`);
        }
      });
    }
  }

  test("PDF preview overlay is clean at desktop", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo", { exact: true }).click();
    await expect(page.getByRole("heading", { name: "Welcome to Velo" })).toBeVisible();
    await page
      .getByRole("region", { name: strings.message.attachmentsHeading })
      .getByRole("button", { name: strings.message.previewPDF })
      .click();
    await expect(page.getByRole("dialog", { name: strings.message.pdfPreviewLabel })).toBeVisible();
    await expectNoAxeViolations(page, "pdf preview overlay");
  });
});
