import { expect, test } from "../fixtures";
import { advanceBoth, signIn, signInAtEpoch } from "../helpers";
import { strings } from "../../web/src/app/strings";

// Compose journeys (TESTING §12.6, SPEC §12, §18, §19): a new message send with
// its undo window, reply seeding, and an attachment attach. Each runs against
// the real binary and the SMTP sink, so "Message sent." means the outbox armed.
test.describe("compose", () => {
  const recipient = "bob@example.test";

  async function fillNew(page: import("@playwright/test").Page, to: string, subject: string) {
    await page.getByRole("button", { name: strings.compose.title }).click();
    // Scope to the stable section, not the accessible name: the compose window's
    // name becomes the subject once one is typed, so a `region "New Message"`
    // locator would go stale mid-test.
    const compose = page.locator("section.compose");
    // The recipient row is a controlled combobox: type the address as a person
    // would (each keystroke reaches Preact) and commit it with Enter.
    await compose.getByRole("combobox", { name: strings.compose.to }).pressSequentially(to);
    await compose.getByRole("combobox", { name: strings.compose.to }).press("Enter");
    await compose.getByLabel(strings.compose.subject).fill(subject);
    return compose;
  }

  test("sends a new message and arms Undo Send", async ({ page, velo }) => {
    await signIn(page, velo);
    const compose = await fillNew(page, "ann@example.test", "E2E send");

    // A send with an attachment embeds it in the full save before the SMTP
    // submission is armed (SPEC §12.1/§12.4).
    const chooser = page.waitForEvent("filechooser");
    await compose.getByRole("button", { name: strings.compose.attach }).click();
    await (await chooser).setFiles({
      name: "send-me.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("hello attachment"),
    });
    await expect(compose.getByRole("list", { name: strings.compose.attachmentsHeading })).toContainText("send-me.txt");

    // Exact: the attachment row's "Remove attachment: send-me.txt" also
    // contains "send" and would make a substring match ambiguous.
    await compose.getByRole("button", { name: strings.compose.send, exact: true }).click();

    const toast = page.getByRole("status").filter({ hasText: strings.toast.sent });
    await expect(toast).toBeVisible();
    await expect(toast.getByRole("button", { name: strings.toast.undo })).toBeVisible();
    await expect(page.locator("section.compose")).toHaveCount(0);
  });

  test("Undo Send reopens the message with its content", async ({ page, velo }) => {
    await signIn(page, velo);
    const compose = await fillNew(page, "ann@example.test", "Keep this one");

    await compose.getByRole("button", { name: strings.compose.send }).click();
    const toast = page.getByRole("status").filter({ hasText: strings.toast.sent });
    await toast.getByRole("button", { name: strings.toast.undo }).click();

    const reopened = page.getByRole("region", { name: "Keep this one" });
    await expect(reopened).toBeVisible();
    await expect(reopened.getByLabel(strings.compose.subject)).toHaveValue("Keep this one");
  });

  test("reply seeds the recipient and a Re: subject inline", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo").click();
    await page.getByRole("button", { name: strings.compose.reply, exact: true }).click();

    // A reply starts inline under the last message, not docked (038, §15.4).
    const compose = page.locator(".conversation__inline-compose").getByRole("region", { name: /^Re: Welcome to Velo$/ });
    await expect(compose).toBeVisible();
    await expect(compose.getByLabel(strings.compose.subject)).toHaveValue("Re: Welcome to Velo");
  });

  test("forward seeds a Fwd: subject and the forwarded body", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo").click();
    await page.getByRole("button", { name: strings.compose.forward }).click();

    const compose = page.locator(".conversation__inline-compose").getByRole("region", { name: /^Fwd: Welcome to Velo$/ });
    await expect(compose).toBeVisible();
    await expect(compose.getByLabel(strings.compose.subject)).toHaveValue("Fwd: Welcome to Velo");

    // The forwarded block names the original headers and keeps its body.
    const body = compose.getByRole("textbox", { name: strings.compose.body });
    await expect(body).toContainText("---------- Forwarded message ---------");
    await expect(body).toContainText("Subject: Welcome to Velo");
    await expect(body).toContainText("This is Welcome to Velo.");
  });

  test("pops an inline reply out into a docked window with its content", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo").click();
    await page.getByRole("button", { name: strings.compose.reply, exact: true }).click();

    const inline = page.locator(".conversation__inline-compose");
    await expect(inline).toBeVisible();
    const subject = inline.getByLabel(strings.compose.subject);
    await subject.fill("Popped out reply");
    await inline.getByRole("button", { name: strings.compose.popOut }).click();

    // Exactly one docked window, carrying the same content; no inline duplicate.
    const docked = page.locator(".shell > section.compose");
    await expect(docked).toHaveCount(1);
    await expect(page.getByRole("region", { name: "Popped out reply" })).toBeVisible();
    await expect(inline).toHaveCount(0);
  });

  test("keeps two compose windows open and sends both", async ({ page, velo }) => {
    await signIn(page, velo);

    // Two windows stack right-to-left instead of superseding each other.
    await fillNew(page, recipient, "First window");
    await page.getByRole("button", { name: strings.compose.title }).click();
    await expect(page.locator(".shell > section.compose")).toHaveCount(2);

    // Send the newest (leftmost) window; the first stays open.
    // Locate the second window by position: its accessible name becomes the
    // typed subject, so a region-by-name locator would go stale mid-test.
    const second = page.locator(".shell > section.compose").nth(1);
    await second.getByRole("combobox", { name: strings.compose.to }).pressSequentially(recipient);
    await second.getByRole("combobox", { name: strings.compose.to }).press("Enter");
    await second.getByLabel(strings.compose.subject).fill("Second window");
    await second.getByRole("button", { name: strings.compose.send }).click();

    await expect(page.locator(".shell > section.compose")).toHaveCount(1);
    // The first window is still there with its own subject and can send.
    const remaining = page.getByRole("region", { name: "First window" });
    await expect(remaining).toBeVisible();
    await remaining.getByRole("button", { name: strings.compose.send }).click();
    await expect(page.locator(".shell > section.compose")).toHaveCount(0);
  });

  test("autosaves a draft, then reopens it from Drafts", async ({ page, velo }) => {
    await signInAtEpoch(page, velo);

    const compose = await fillNew(page, recipient, "Autosaved draft");
    const body = compose.getByRole("textbox", { name: strings.compose.body });
    await body.click();
    await body.pressSequentially("Autosaved body text");

    // The 2 s debounce is on the page clock; step both clocks so the autosave
    // fires and the worker's sync sees it (SPEC §12.1).
    await advanceBoth(page, velo, "2100ms");

    // Navigate to Drafts while compose is still open: the row proves the
    // autosave reached the server, not just the local store. The nav link's
    // accessible name includes its count span, so match with the folder tree's
    // href rather than an exact name.
    await page.locator('a[href="/drafts"]').click();
    const grid = page.getByRole("grid", { name: strings.shell.listLabel });
    await expect(async () => {
      await page.getByRole("button", { name: strings.shell.refresh }).click();
      await expect(grid).toContainText("Autosaved draft", { timeout: 1_000 });
    }).toPass({ timeout: 30_000 });

    await compose.getByRole("button", { name: strings.compose.close }).click();
    await expect(compose).toHaveCount(0);

    // Nothing below depends on time, and the reopened window needs it to flow:
    // Preact flushes a fresh mount's effects (which lazy-load the editor) on the
    // next animation frame or 100 ms timer, and a paused page clock freezes both.
    await page.clock.resume();

    // Closing full-saves the draft, which supersedes the autosaved copy under a
    // new UID, and the row the grid still shows may point at the deleted copy
    // (a 404 "That draft does not exist."). Refresh and reopen until the row is
    // the live one; the server clock is paused, so no poll refreshes it for us.
    const reopened = page.getByRole("region", { name: "Autosaved draft" });
    await expect(async () => {
      await page.getByRole("button", { name: strings.shell.refresh }).click();
      await grid.getByText("Autosaved draft").click();
      await expect(reopened).toBeVisible({ timeout: 2_000 });
    }).toPass({ timeout: 30_000 });
    await expect(reopened.getByLabel(strings.compose.subject)).toHaveValue("Autosaved draft");
    await expect(reopened.getByRole("textbox", { name: strings.compose.body })).toContainText("Autosaved body text");
  });

  test("attaches a file and shows it in the strip", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("button", { name: strings.compose.title }).click();
    const compose = page.getByRole("region", { name: strings.compose.newMessage });

    const chooser = page.waitForEvent("filechooser");
    await compose.getByRole("button", { name: strings.compose.attach }).click();
    const fileChooser = await chooser;
    await fileChooser.setFiles({
      name: "notes.txt",
      mimeType: "text/plain",
      buffer: Buffer.from("hello attachment"),
    });

    await expect(compose.getByRole("list", { name: strings.compose.attachmentsHeading })).toContainText("notes.txt");
  });

  test("warns when an autosave is too large and leaves the attachment pending", async ({ page, velo }) => {
    await signInAtEpoch(page, velo);
    const compose = await fillNew(page, recipient, "Size gate");

    // Over the 1 MiB draft_autosave_mb gate but under attachment_mb (25 MiB).
    const chooser = page.waitForEvent("filechooser");
    await compose.getByRole("button", { name: strings.compose.attach }).click();
    await (await chooser).setFiles({
      name: "large.bin",
      mimeType: "application/octet-stream",
      buffer: Buffer.alloc(1_500_000, "x"),
    });
    await expect(compose.getByRole("list", { name: strings.compose.attachmentsHeading })).toContainText("large.bin");

    // The attachment's own full save includes it; a later autosave over the gate
    // appends without it and says so (SPEC §12.1).
    const body = compose.getByRole("textbox", { name: strings.compose.body });
    await body.click();
    await body.pressSequentially("text after attaching");
    await advanceBoth(page, velo, "2100ms");

    await expect(compose.getByText(strings.compose.attachmentsPending)).toBeVisible();
    await expect(compose.getByText(strings.compose.attachmentsNotice)).toBeVisible();
  });

  test("a refused send keeps the message recoverable through Open draft", async ({ page, velo }) => {
    // A custom submission endpoint on an allowed port with nothing listening:
    // IMAP signs in, the SMTP dial fails, and the send keeps its draft.
    await page.goto(velo.url);
    await page.getByLabel(strings.signIn.usernameLabel, { exact: true }).fill(velo.username);
    await page.getByLabel(strings.signIn.passwordLabel, { exact: true }).fill("canary-password");
    await page.getByText(strings.signIn.advancedSummary, { exact: true }).click();
    await page.getByLabel(strings.signIn.imapHostLabel).waitFor();
    await page.getByLabel(strings.signIn.smtpHostLabel).fill("localhost");
    await page.getByLabel(strings.signIn.smtpPortLabel).fill("2588");
    await page.getByLabel(strings.signIn.smtpSecurityLabel).selectOption("starttls");
    await page.getByRole("button", { name: strings.signIn.submit }).click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toBeVisible();

    const compose = await fillNew(page, recipient, "Refused send");
    const body = compose.getByRole("textbox", { name: strings.compose.body });
    await body.click();
    await body.pressSequentially("This text must survive the refusal");
    await compose.getByRole("button", { name: strings.compose.send }).click();
    await expect(page.getByRole("status").filter({ hasText: strings.toast.sent })).toBeVisible();

    // The submission leaves the outbox at the deadline; the transport refusal
    // then arrives as a send{failed} alert with the retained draft behind it.
    const alert = page.getByRole("alert").filter({ hasText: "still in Drafts" });
    await expect(async () => {
      await velo.advance("6s");
      await expect(alert).toBeVisible({ timeout: 2_000 });
    }).toPass({ timeout: 30_000 });
    await alert.getByRole("button", { name: strings.toast.openDraft }).click();

    const reopened = page.getByRole("region", { name: "Refused send" });
    await expect(reopened).toBeVisible();
    await expect(reopened.getByLabel(strings.compose.subject)).toHaveValue("Refused send");
    await expect(reopened.getByRole("textbox", { name: strings.compose.body })).toContainText("This text must survive the refusal");
  });

  test("Undo Send past the clock deadline reports the message was already sent", async ({ page, velo }) => {
    await signInAtEpoch(page, velo);
    const compose = await fillNew(page, recipient, "Too late to undo");
    await compose.getByRole("button", { name: strings.compose.send }).click();

    // The toast means the server armed the send and stamped its deadline from
    // the paused server clock. Stepping before that would move the clock first
    // and arm the send a full delay after it, so it would never come due.
    const toast = page.getByRole("status").filter({ hasText: strings.toast.sent });
    await expect(toast).toBeVisible();

    // Step both clocks past the 5 s Undo Send delay. The page clock is paused at
    // 6 s and the sent toast lives 10 s, so the toast is still on screen even
    // though the message was sent.
    await advanceBoth(page, velo, "6s");
    await page.locator('a[href="/sent"]').click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toContainText("Too late to undo", { timeout: 30_000 });

    await expect(toast).toBeVisible();
    await toast.getByRole("button", { name: strings.toast.undo }).click();
    await expect(page.getByRole("alert").filter({ hasText: strings.toast.undoSendFailed })).toBeVisible();
  });

  test("an SMTP-auth refusal offers Update credentials and reaches Settings", async ({ page, velo }) => {
    // Sign in with a wrong separate sending password: IMAP accepts, the SMTP
    // sink refuses, so sending fails with smtp_auth and the toast offers the
    // Settings path to fix it (SPEC §5.6, §18).
    await page.goto(velo.url);
    await page.getByLabel(strings.signIn.usernameLabel, { exact: true }).fill(velo.username);
    await page.getByLabel(strings.signIn.passwordLabel, { exact: true }).fill("canary-password");
    await page.getByText(strings.signIn.advancedSummary, { exact: true }).click();
    await page.getByLabel(strings.signIn.imapHostLabel).waitFor();
    await page.getByLabel(strings.signIn.smtpHostLabel).fill("localhost");
    await page.getByLabel(strings.signIn.smtpPortLabel).fill("2587");
    // The sink's 587 port speaks STARTTLS; leaving the TLS default would point
    // the override at the wrong protocol and fall back to the operator endpoint.
    await page.getByLabel(strings.signIn.smtpSecurityLabel).selectOption("starttls");
    await page.getByLabel(strings.signIn.smtpPasswordLabel).fill("wrong-smtp-password");
    await page.getByRole("button", { name: strings.signIn.submit }).click();
    await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toBeVisible();

    const compose = await fillNew(page, "ann@example.test", "Will be refused");
    await compose.getByRole("button", { name: strings.compose.send }).click();

    // The submission only leaves the outbox at the end of the Undo Send window.
    // The server clock is paused under the e2etest tag, so step it past the
    // default five seconds; the failure event then arrives over the stream.
    // Nudge again on each retry: the send is armed just after the first advance,
    // so its deadline can be a little later than the first step.
    await expect(async () => {
      await velo.advance("6s");
      await expect(page.getByRole("alert").filter({ hasText: strings.toast.sendBlocked })).toBeVisible({ timeout: 2_000 });
    }).toPass({ timeout: 20_000 });
    const alert = page.getByRole("alert").filter({ hasText: strings.toast.sendBlocked });
    await alert.getByRole("button", { name: strings.toast.updateCredentials }).click();
    await expect(page.getByRole("heading", { name: strings.settings.sendingPasswordHeading })).toBeVisible();
  });

  test("previews a PDF in a plain frame under the response sandbox CSP", async ({ page, velo }) => {
    await signIn(page, velo);
    await page.getByRole("grid", { name: strings.shell.listLabel }).getByText("Welcome to Velo").click();
    await expect(page.getByRole("heading", { name: "Welcome to Velo" })).toBeVisible();

    const attachments = page.getByRole("region", { name: strings.message.attachmentsHeading });
    await attachments.getByRole("button", { name: strings.message.previewPDF }).click();

    const dialog = page.getByRole("dialog", { name: strings.message.pdfPreviewLabel });
    const frame = dialog.locator("iframe");
    // Chromium refuses its PDF viewer inside a sandbox-attribute frame, so the
    // overlay is a plain iframe and the part response's CSP is the sandbox.
    await expect(frame).toHaveAttribute("src", /\/parts\/[^?]+\?preview=1$/);
    await expect(frame).not.toHaveAttribute("sandbox");

    // The response really is the sandbox: application/pdf inline with the
    // sandbox CSP and nosniff (038, §13.5).
    const res = await page.request.get(await frame.getAttribute("src").then((s) => new URL(s ?? "", velo.url).toString()));
    expect(res.status()).toBe(200);
    expect(res.headers()["content-type"]).toContain("application/pdf");
    expect(res.headers()["content-disposition"]).toContain("inline");
    expect(res.headers()["content-security-policy"]).toContain("sandbox");
    expect(res.headers()["x-content-type-options"]).toBe("nosniff");
  });
});
