import { expect, test } from "../fixtures";
import { signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Starting a reply brings the inline compose on screen with focus in it (SPEC
// §15.4). Only a real browser lays the page out and scrolls it.
test.describe("reply focus", () => {
  // Short enough that the composer starts below the fold.
  test.use({ viewport: { width: 1280, height: 520 } });

  const starts = [
    { name: "the Reply button", button: strings.compose.reply, key: "", to: false },
    { name: "the r shortcut", button: "", key: "r", to: false },
    { name: "the Reply all button", button: strings.compose.replyAll, key: "", to: false },
    { name: "the a shortcut", button: "", key: "a", to: false },
    { name: "the Forward button", button: strings.compose.forward, key: "", to: true },
    { name: "the f shortcut", button: "", key: "f", to: true },
  ];

  for (const start of starts) {
    test(`${start.name} scrolls to the compose and focuses it`, async ({ page, velo }) => {
      await signIn(page, velo);
      await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo", { exact: true }).click();
      await expect(page.getByRole("heading", { level: 1, name: "Welcome to Velo" })).toBeFocused();

      if (start.button !== "") {
        await page.getByRole("button", { name: start.button, exact: true }).click();
      } else {
        await page.keyboard.press(start.key);
      }

      const compose = page.locator(".conversation__inline-compose section.compose");
      const body = compose.getByRole("textbox", { name: strings.compose.body });
      await expect(body).toContainText("This is Welcome to Velo.");
      const target = start.to ? compose.getByRole("combobox", { name: strings.compose.to }) : body;
      await expect(target).toBeFocused();
      await expect(target).toBeInViewport();
      await expect(compose.getByRole("heading", { level: 2 })).toBeInViewport();
      // Only the conversation pane scrolls; the shell around it stays put.
      await expect(page.getByRole("banner")).toBeInViewport({ ratio: 1 });

      if (!start.to) {
        await page.keyboard.type("Thanks");
        await expect(body.locator("> div").first()).toHaveText("Thanks");
        await expect(body.getByText("Thanks")).toBeInViewport();
      }
    });
  }

  test("returning to an open reply moves neither scroll nor focus", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo", { exact: true }).click();
    const heading = page.getByRole("heading", { level: 1, name: "Welcome to Velo" });
    await expect(heading).toBeFocused();
    await page.getByRole("button", { name: strings.compose.reply, exact: true }).click();

    const body = page.locator(".conversation__inline-compose").getByRole("textbox", { name: strings.compose.body });
    await expect(body).toBeFocused();

    await page.goBack();
    await expect(body).toHaveCount(0);
    await page.goForward();

    await expect(body).toContainText("This is Welcome to Velo.");
    await expect(heading).toBeFocused();
    await expect(heading).toBeInViewport();
  });
});
