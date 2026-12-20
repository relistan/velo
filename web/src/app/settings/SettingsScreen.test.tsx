import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { FakeConfirm } from "../../testing/FakeConfirm";
import { strings } from "../strings";
import type { SessionResponse } from "../api/types";

// The settings screen (031, SPEC §15.2, §5.5, §5.6, §9.5, §14.2). Every test
// drives its own FakeApi/FakeNavigation and queries by role and accessible name
// (TESTING §12.2). Saving PATCHes and updates the session signal; the theme and
// density apply to the shell root; account actions confirm before they call.

const baseSettings: SessionResponse["settings"] = {
  signature: "",
  senderName: "",
  conversationView: true,
  density: "default",
  pageSize: 50,
  undoSendSeconds: 5,
  images: "ask",
  theme: "system",
  shortcuts: true,
};

const session: SessionResponse = {
  user: { id: 42, username: "[REDACTED_EMAIL]" },
  settings: baseSettings,
  smtpCredentialsSet: false,
};

const folders = { folders: [], delim: "/" };

function settingsApp(api: FakeApi, path = "/settings/general", confirm?: FakeConfirm) {
  return renderApp({ api, signedIn: true, path, confirm });
}

describe("settings routes", () => {
  it("renders the general tab by default and switches tabs", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    const { navigation } = settingsApp(api);

    expect(await screen.findByRole("heading", { name: strings.settings.title, level: 1 })).toBeTruthy();
    // The general form renders the current sender name field.
    expect(screen.getByLabelText(strings.settings.senderNameLabel)).toBeTruthy();

    await user.click(screen.getByRole("button", { name: strings.settings.accountsTab }));
    await waitFor(() => expect(navigation.path()).toBe("/settings/accounts"));
    expect(await screen.findByRole("heading", { name: strings.settings.clearCacheHeading })).toBeTruthy();
  });
});

describe("settings form", () => {
  it("renders the current session settings and saves with a PATCH", async () => {
    const user = userEvent.setup({ delay: null });
    const seeded: SessionResponse = {
      ...session,
      settings: { ...baseSettings, senderName: "Ann Lee", signature: "-- sig", theme: "dark" },
    };
    const api = new FakeApi().onSession(seeded).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api);

    const sender = (await screen.findByLabelText(strings.settings.senderNameLabel)) as HTMLInputElement;
    expect(sender.value).toBe("Ann Lee");
    expect((screen.getByLabelText(strings.settings.signatureLabel) as HTMLTextAreaElement).value).toBe("-- sig");

    await user.clear(sender);
    await user.type(sender, "Ann B. Lee");
    await user.click(screen.getByRole("button", { name: strings.settings.save }));

    await waitFor(() => expect(api.settingsPatches().length).toBe(1));
    expect(api.settingsPatches()[0]?.senderName).toBe("Ann B. Lee");
    // The save echoes the server truth into the form (the notice appears).
    expect(await screen.findByText(strings.settings.saved)).toBeTruthy();
  });

  it("surfaces a blocked save's server message", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi()
      .onSession(session)
      .onFolders(folders)
      .onThreads("inbox", { total: 0, items: [] })
      .onSettingsError({ status: 400, code: "invalid_request", message: "That isn't allowed." });
    settingsApp(api);

    await screen.findByLabelText(strings.settings.senderNameLabel);
    await user.click(screen.getByRole("button", { name: strings.settings.save }));

    expect(await screen.findByText("That isn't allowed.")).toBeTruthy();
  });

  it("applies the theme and density to the shell root", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api);

    const themeSelect = (await screen.findByLabelText(strings.settings.themeLabel)) as HTMLSelectElement;
    await user.selectOptions(themeSelect, "dark");
    const densitySelect = screen.getByLabelText(strings.settings.densityLabel) as HTMLSelectElement;
    await user.selectOptions(densitySelect, "compact");

    await user.click(screen.getByRole("button", { name: strings.settings.save }));

    await waitFor(() => {
      const root = document.querySelector(".shell") as HTMLElement;
      expect(root.getAttribute("data-theme")).toBe("dark");
      expect(root.getAttribute("data-density")).toBe("compact");
    });
  });
});

describe("settings account actions", () => {
  // Confirmation goes through the injected Deps confirm seam (031 review B1),
  // so both branches are scripted with FakeConfirm and no global is mutated.
  it("signs out everywhere else after a confirmation", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(true);
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts", confirm);

    await user.click(await screen.findByRole("button", { name: strings.settings.signOutOthers }));

    await waitFor(() => expect(api.calls.some((c) => c.kind === "signOut")).toBe(true));
    const signOutCall = api.calls.find((c) => c.kind === "signOut");
    expect(signOutCall).toMatchObject({ kind: "signOut", others: true });
    expect(confirm.messages()).toEqual([strings.settings.signOutOthersConfirm]);
  });

  it("does not sign out everywhere when the confirmation is dismissed", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(false);
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts", confirm);

    await user.click(await screen.findByRole("button", { name: strings.settings.signOutOthers }));

    // The prompt was asked and refused: no request was made.
    expect(confirm.messages()).toEqual([strings.settings.signOutOthersConfirm]);
    expect(api.calls.some((c) => c.kind === "signOut")).toBe(false);
  });

  it("clears the cache after a confirmation", async () => {
    const user = userEvent.setup({ delay: null });
    const confirm = new FakeConfirm(true);
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts", confirm);

    await user.click(await screen.findByRole("button", { name: strings.settings.clearCache }));

    await waitFor(() => expect(api.calls.some((c) => c.kind === "clearCache")).toBe(true));
    expect(confirm.messages()).toEqual([strings.settings.clearCacheConfirm]);
  });

  it("sets and clears the separate sending password", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts");

    const pw = (await screen.findByLabelText(strings.settings.sendingPasswordLabel)) as HTMLInputElement;
    await user.type(pw, "smtp-secret");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));

    await waitFor(() => expect(api.calls.some((c) => c.kind === "setSMTPCredentials")).toBe(true));
    // Once set, the clear button appears; clearing calls the endpoint.
    const clear = await screen.findByRole("button", { name: strings.settings.clearSendingPassword });
    await user.click(clear);

    await waitFor(() => expect(api.calls.some((c) => c.kind === "clearSMTPCredentials")).toBe(true));
  });

  it("saves a separate sending username with the password", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts");

    await user.type(await screen.findByLabelText(strings.settings.sendingUsernameLabel), "relay-user");
    await user.type(screen.getByLabelText(strings.settings.sendingPasswordLabel), "relay-pass");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));

    await waitFor(() =>
      expect(api.calls).toContainEqual({
        kind: "setSMTPCredentials",
        username: "relay-user",
        password: "relay-pass",
      }),
    );
  });

  it("allows a username alone and pre-fills the stored one", async () => {
    const user = userEvent.setup({ delay: null });
    const withUsername = { ...session, smtpCredentialsSet: true, smtpUsername: "relay-user" };
    const api = new FakeApi().onSession(withUsername).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts");

    const field = (await screen.findByLabelText(strings.settings.sendingUsernameLabel)) as HTMLInputElement;
    expect(field.value).toBe("relay-user");

    await user.clear(field);
    await user.type(field, "other-user");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));

    await waitFor(() =>
      expect(api.calls).toContainEqual({ kind: "setSMTPCredentials", username: "other-user", password: "" }),
    );
  });

  it("disables save while both sending fields are blank", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(session).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts");

    const save = await screen.findByRole("button", { name: strings.settings.setSendingPassword });
    expect((save as HTMLButtonElement).disabled).toBe(true);

    await user.click(save);
    expect(api.calls.some((c) => c.kind === "setSMTPCredentials")).toBe(false);

    // Whitespace alone still counts as blank.
    await user.type(screen.getByLabelText(strings.settings.sendingUsernameLabel), "   ");
    expect((save as HTMLButtonElement).disabled).toBe(true);

    // Either field enables it.
    await user.type(screen.getByLabelText(strings.settings.sendingPasswordLabel), "x");
    expect((save as HTMLButtonElement).disabled).toBe(false);
  });
});
