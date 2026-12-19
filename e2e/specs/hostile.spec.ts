import { expect, test } from "../fixtures";
import { expectCanaryIntact, installCanary, openFolders, signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Hostile-mail journeys (TESTING §6.4, §12.6; SPEC §13, §19, P3). Every message
// in the hand-written corpus is seeded into the Hostile folder by tools/e2eseed
// (one shared loader, so the unit and e2e tiers see the same bytes). Opening
// each one proves the pieces the unit tier cannot: the browser runs no sender
// script, the frame carries no `allow-scripts`, and nothing leaves for a remote
// origin while images are hidden.
test.describe("hostile mail", () => {
  test("every corpus message is script-less and makes no remote request", async ({ page, velo }) => {
    await installCanary(page, velo.url);
    await signIn(page, velo);

    const hostile = velo.seed.hostile.flatMap((group) => group.subjects);
    expect(hostile.length).toBeGreaterThan(0);
    expect(hostile.every((subject) => subject.startsWith("Hostile: "))).toBe(true);

    await openFolders(page);
    await page.getByRole("link", { name: "Hostile", exact: true }).click();
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    await expect(grid).toContainText(hostile[0] ?? "");

    for (const subject of hostile) {
      await grid.getByText(subject, { exact: true }).click();
      await expect(page.getByRole("heading", { name: subject })).toBeVisible();

      const frame = page.frameLocator(`iframe[title="${strings.message.iframeTitle}"]`);
      // The body document is ready when the server marker is present.
      await expect(frame.locator("body[data-velo-message]")).toBeVisible();

      // The browser enforces the sandbox: no frame carries allow-scripts, so no
      // sender script (canary or otherwise) can reach the page.
      const sandboxes = await page.locator("iframe").evaluateAll((frames) =>
        frames.map((el) => el.getAttribute("sandbox") ?? ""),
      );
      expect(sandboxes.length).toBeGreaterThan(0);
      for (const sandbox of sandboxes) {
        expect(sandbox).not.toContain("allow-scripts");
      }

      await expectCanaryIntact(page);

      await page.getByRole("button", { name: strings.conversation.back }).click();
      await expect(grid).toBeVisible();
    }
  });
});
