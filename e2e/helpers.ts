import AxeBuilder from "@axe-core/playwright";
import { type Page, expect } from "@playwright/test";
import { epoch, password, type Velo } from "./fixtures";
import { strings } from "../web/src/app/strings";

// Shared e2e helpers (TESTING §12.6, SPEC §19): one sign-in path, one clock
// alignment, one canary/route guard and one axe call, so every spec drives the
// real SPA the same way and a copy change touches one place.

/** signIn signs in through the real form on the default operator server. */
export async function signIn(page: Page, velo: Velo, username = velo.username): Promise<void> {
  await page.goto(velo.url);
  await page.getByRole("heading", { name: strings.signIn.title }).waitFor();
  await page.getByLabel(strings.signIn.usernameLabel, { exact: true }).fill(username);
  await page.getByLabel(strings.signIn.passwordLabel, { exact: true }).fill(password);
  await page.getByRole("button", { name: strings.signIn.submit }).click();
  await expect(page.getByRole("grid", { name: strings.shell.listLabel })).toBeVisible();
}

/** openFolders expands the Folders section when it is collapsed. */
export async function openFolders(page: Page): Promise<void> {
  const nav = page.getByRole("navigation", { name: strings.shell.navLabel });
  const toggle = nav.getByRole("button", { name: strings.shell.foldersHeading });
  if ((await toggle.getAttribute("aria-expanded")) === "false") {
    await toggle.click();
  }

  await expect(toggle).toHaveAttribute("aria-expanded", "true");
}

/**
 * clockLeadMs is how far before epoch the page clock starts before load. It must
 * outlast the load and sign-in that run on the live clock: pauseAt cannot move
 * backwards, so a slow sign-in on a busy machine would otherwise fail with
 * "Cannot fast-forward to the past".
 */
const clockLeadMs = 10_000;

/**
 * startClock pins page.clock to the same instant the server clock starts at, so
 * autosave/toast deadlines and Undo Send agree. The clock starts clockLeadMs
 * earlier and runs naturally through load, because a clock paused before the
 * first navigation also freezes requestAnimationFrame and Playwright's stability
 * polling would never settle a click; pauseOnceLoaded then stops it on epoch.
 */
export async function startClock(page: Page): Promise<void> {
  await page.clock.install({ time: new Date(epoch.getTime() - clockLeadMs) });
}

/** pauseOnceLoaded freezes the page clock on epoch after the SPA has loaded. */
export async function pauseOnceLoaded(page: Page): Promise<void> {
  await page.clock.pauseAt(epoch);
}

/** signInAtEpoch loads and signs in with the page clock running, then pauses it. */
export async function signInAtEpoch(page: Page, velo: Velo): Promise<void> {
  await startClock(page);
  await signIn(page, velo);
  await pauseOnceLoaded(page);
}

/**
 * durationMillis converts a Go duration ("2100ms", "1m30s") to milliseconds.
 * page.clock.runFor only accepts a number or "mm:ss"/"hh:mm:ss", so the Go
 * string the server control pipe takes cannot be passed through unchanged.
 */
export function durationMillis(duration: string): number {
  const units: Record<string, number> = {
    ns: 1e-6,
    us: 1e-3,
    "µs": 1e-3,
    ms: 1,
    s: 1_000,
    m: 60_000,
    h: 3_600_000,
  };
  const pattern = /(\d+(?:\.\d+)?)(ns|us|µs|ms|s|m|h)/g;
  let total = 0;
  let consumed = 0;
  for (const match of duration.matchAll(pattern)) {
    total += Number(match[1]) * units[match[2]!]!;
    consumed += match[0].length;
  }
  if (consumed !== duration.length || consumed === 0) {
    throw new Error(`not a Go duration: ${duration}`);
  }
  return Math.round(total);
}

/** advanceBoth steps the server and page clocks by the same duration. */
export async function advanceBoth(page: Page, velo: Velo, duration: string): Promise<void> {
  await velo.advance(duration);
  await page.clock.runFor(durationMillis(duration));
}

/** installCanary installs the pre-load canary and rejects every remote request. */
export async function installCanary(page: Page, origin: string): Promise<void> {
  const allowed = new URL(origin).origin;
  await page.route("**/*", async (route) => {
    const request = route.request();
    const url = new URL(request.url());
    if (url.origin !== allowed) {
      await route.abort();
      throw new Error(`remote request escaped the sandbox: ${request.url()}`);
    }
    await route.continue();
  });

  await page.addInitScript(() => {
    (window as unknown as { __veloCanary: boolean }).__veloCanary = true;
  });
}

/** expectCanaryIntact proves no message set the pre-load canary global. */
export async function expectCanaryIntact(page: Page): Promise<void> {
  expect(await page.evaluate(() => (window as unknown as { __veloCanary?: boolean }).__veloCanary)).toBe(true);
  const frames = page.frames();
  for (const frame of frames) {
    // An attacker script would try to clear or overwrite the global; a
    // script-less frame simply never sees it.
    const value = await frame.evaluate(() => (window as unknown as { __veloCanary?: boolean }).__veloCanary).catch(() => undefined);
    if (value !== undefined) {
      expect(value).toBe(true);
    }
  }
}

/** axe runs the accessibility scan and fails with node details. */
export async function expectNoAxeViolations(page: Page, context?: string): Promise<void> {
  const results = await new AxeBuilder({ page }).withTags(["wcag2a", "wcag2aa", "wcag21a", "wcag21aa", "wcag22aa"]).analyze();
  const violations = results.violations.map((v) => ({
    id: v.id,
    impact: v.impact,
    help: v.help,
    nodes: v.nodes.map((n) => n.target.join(" ")),
  }));
  expect(violations, context ?? "axe violations").toEqual([]);
}
