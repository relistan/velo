import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../testing/renderApp";
import { FakeApi } from "../testing/FakeApi";
import { FakeSystemTheme } from "../testing/FakeSystemTheme";
import { strings } from "./strings";
import type { SessionResponse } from "./api/types";

// The theme painted on the document root (033, SPEC §15.7, plan §3.1/§6). The
// resolver is unit-tested in design/theme.test.ts; this proves the *wiring*: the
// app root sets the concrete `data-theme` and `color-scheme` on
// document.documentElement, follows the session setting, re-resolves when the OS
// preference changes under "system", and restores the root on unmount so no test
// themes another (TESTING §12.2).

function session(theme: SessionResponse["settings"]["theme"]): SessionResponse {
  return {
    user: { id: 42, username: "me@example.test" },
    settings: {
      signature: "",
      senderName: "",
      senderAddress: "",
      conversationView: true,
      density: "default",
      pageSize: 50,
      undoSendSeconds: 5,
      images: "ask",
      theme,
      shortcuts: true,
    },
    smtpCredentialsSet: false,
    smtpPasswordSet: false,
  };
}

const folders = { folders: [], delim: "/" };

/** signedIn renders the shell for a session with the given theme setting. */
function signedIn(theme: SessionResponse["settings"]["theme"], systemTheme: FakeSystemTheme) {
  const api = new FakeApi()
    .onSession(session(theme))
    .onFolders(folders)
    .onThreads("inbox", { total: 0, items: [] });
  return renderApp({ api, signedIn: true, systemTheme });
}

describe("theme on the document root (033)", () => {
  it("follows the OS preference when the setting is system, both ways", async () => {
    const systemTheme = new FakeSystemTheme(true);
    signedIn("system", systemTheme);

    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));
    expect(document.documentElement.style.colorScheme).toBe("dark");

    // Flipping the OS preference re-resolves the root.
    systemTheme.set(false);
    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("light"));
    expect(document.documentElement.style.colorScheme).toBe("light");
  });

  it("ignores the OS preference for an explicit setting", async () => {
    const systemTheme = new FakeSystemTheme(false);
    signedIn("dark", systemTheme);

    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));

    // The OS says light, but the explicit dark setting wins.
    systemTheme.set(true);
    expect(document.documentElement.getAttribute("data-theme")).toBe("dark");
  });

  it("defaults to system before the session loads, so the first paint is themed", async () => {
    const systemTheme = new FakeSystemTheme(true);
    // Signed out: the sign-in screen is up and there is no session setting yet.
    renderApp({ signedIn: false, systemTheme });

    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));
  });

  it("themes the root while the session probe is in flight (033 B3)", async () => {
    const systemTheme = new FakeSystemTheme(true);
    // Hold GET /api/session open: this is the app's `probing` state, the normal
    // signed-in first load and the window right after sign-in. A dark-mode user
    // must never see the light :root palette here.
    let release: (() => void) | undefined;
    const gate = new Promise<void>((resolve) => {
      release = resolve;
    });
    class HeldSessionApi extends FakeApi {
      override async session(): Promise<SessionResponse> {
        await gate;
        return super.session();
      }
    }
    const api = new HeldSessionApi().onSession(session("system")).onFolders(folders).onThreads("inbox", { total: 0, items: [] });

    renderApp({ api, signedIn: true, systemTheme });

    // The probe has not resolved, yet the root is already dark.
    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));
    expect(document.documentElement.style.colorScheme).toBe("dark");

    release?.();
    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));
  });

  it("resets the root attribute on unmount, so one test cannot theme another", async () => {
    const systemTheme = new FakeSystemTheme(true);
    const { unmount } = signedIn("system", systemTheme);
    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));

    unmount();
    expect(document.documentElement.getAttribute("data-theme")).toBeNull();
    expect(document.documentElement.style.colorScheme).toBe("");
  });

  it("keeps the shell's own scoped theme and density in step with the root", async () => {
    const user = userEvent.setup({ delay: null });
    const systemTheme = new FakeSystemTheme(false);
    const api = new FakeApi()
      .onSession(session("system"))
      .onFolders(folders)
      .onThreads("inbox", { total: 0, items: [] });
    renderApp({ api, signedIn: true, systemTheme, path: "/settings/general" });

    const themeSelect = (await screen.findByLabelText(strings.settings.themeLabel)) as HTMLSelectElement;
    await user.selectOptions(themeSelect, "dark");
    await user.click(screen.getByRole("button", { name: strings.settings.save }));

    // The page (root) and the shell both move to dark: 031's "body stays light
    // in dark mode" gap closes (plan §3.1).
    await waitFor(() => expect(document.documentElement.getAttribute("data-theme")).toBe("dark"));
    const shell = document.querySelector(".shell") as HTMLElement;
    expect(shell.getAttribute("data-theme")).toBe("dark");
  });
});
