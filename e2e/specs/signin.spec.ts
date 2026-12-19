import { expect, password, test } from "../fixtures";
import { signIn } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Sign-in journeys (TESTING §12.6, SPEC §5.1, §19): default server, a custom
// server entered through Advanced, and a wrong password. Each test has its own
// seeded account and server from the fixture.
test.describe("sign in", () => {
  test("signs in against the default server", async ({ page, velo }) => {
    await signIn(page, velo);
    await expect(page.getByRole("grid", { name: "Messages" })).toContainText("Welcome to Velo");
    await expect(page.getByRole("navigation", { name: strings.shell.navLabel })).toBeVisible();
  });

  test("signs in against a custom server via Advanced", async ({ page, velo }) => {
    await page.goto(velo.url);
    await page.getByLabel(strings.signIn.usernameLabel, { exact: true }).fill(velo.username);
    await page.getByLabel(strings.signIn.passwordLabel, { exact: true }).fill(password);
    await page.getByText(strings.signIn.advancedSummary, { exact: true }).click();
    await page.getByLabel(strings.signIn.imapHostLabel).fill("localhost");
    await page.getByLabel(strings.signIn.imapPortLabel).fill("1993");
    await page.getByLabel(strings.signIn.smtpHostLabel).fill("localhost");
    await page.getByLabel(strings.signIn.smtpPortLabel).fill("2587");
    await page.getByRole("button", { name: strings.signIn.submit }).click();
    await expect(page.getByRole("grid", { name: "Messages" })).toBeVisible();
  });

  test("shows the server's refusal for a wrong password", async ({ page, velo }) => {
    await page.goto(velo.url);
    await page.getByLabel(strings.signIn.usernameLabel, { exact: true }).fill(velo.username);
    await page.getByLabel(strings.signIn.passwordLabel, { exact: true }).fill("not-the-password");
    await page.getByRole("button", { name: strings.signIn.submit }).click();
    await expect(page.getByRole("alert")).not.toBeEmpty();
    await expect(page.getByRole("button", { name: strings.signIn.submit })).toBeVisible();
  });
});

