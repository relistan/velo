import { expect, test } from "../fixtures";
import { signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Touch on an iPad-sized screen (SPEC §15.3, §15.9). Chromium's emulation sends
// the same touch pointer and emulated mouse events as iOS, but does not have
// Safari's rule of swallowing a click whose mouseover revealed content, so this
// asserts the condition that rule depends on: a tap leaves the row unhovered.
test.use({ hasTouch: true, viewport: { width: 1024, height: 1366 } });

test.describe("touch", () => {
  test("selects and opens a row with one tap each, without hovering it", async ({ page, velo }) => {
    await signIn(page, velo);
    const row = page.getByRole("row").filter({ hasText: "Project kickoff" });

    await row.getByRole("checkbox").tap();
    await expect(row).toHaveAttribute("aria-selected", "true");
    await expect(row).not.toHaveClass(/row--hover/);

    await row.getByRole("gridcell").filter({ hasText: "Project kickoff" }).tap();
    await expect(page.getByRole("heading", { name: "Project kickoff" })).toBeVisible();
  });
});
