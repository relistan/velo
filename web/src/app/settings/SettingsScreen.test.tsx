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
  senderAddress: "",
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
  smtpPasswordSet: false,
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

// A saved separate sending password (velo-bf4): the server never returns it, so
// the field is a locked, masked placeholder with a lock icon rather than an empty
// box, and a Change/Remove pair edits it.
describe("saved sending password", () => {
  const saved: SessionResponse = { ...session, smtpCredentialsSet: true, smtpPasswordSet: true };

  function accountsApp(initial: SessionResponse) {
    const api = new FakeApi().onSession(initial).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    return { ...settingsApp(api, "/settings/accounts"), api };
  }

  const passwordField = async () =>
    (await screen.findByLabelText(strings.settings.sendingPasswordLabel)) as HTMLInputElement;

  it("leaves the field enterable, with no lock or actions, when no password is saved", async () => {
    accountsApp(session);

    const field = await passwordField();
    expect(field.disabled).toBe(false);
    expect(field.value).toBe("");
    expect(screen.queryByText(strings.settings.sendingPasswordSaved)).toBeNull();
    expect(screen.queryByRole("button", { name: strings.settings.changeSendingPasswordAria })).toBeNull();
    expect(screen.queryByRole("button", { name: strings.settings.removeSendingPasswordAria })).toBeNull();
  });

  it("leaves the field enterable when only a sending username is saved", async () => {
    accountsApp({ ...session, smtpCredentialsSet: true, smtpUsername: "relay-user" });

    const field = await passwordField();
    expect(field.disabled).toBe(false);
    expect(field.value).toBe("");
    expect(screen.queryByText(strings.settings.sendingPasswordSaved)).toBeNull();
  });

  it("shows a disabled, masked field with a lock and an accessible description when saved", async () => {
    accountsApp(saved);

    const field = await passwordField();
    expect(field.disabled).toBe(true);
    expect(field.value).toBe(strings.settings.sendingPasswordMask);
    expect(field.getAttribute("type")).toBe("password");
    expect(field.getAttribute("autocomplete")).toBe("off");

    // The description is the visible "saved" text, wired to the field.
    const note = screen.getByText(strings.settings.sendingPasswordSaved);
    expect(field.getAttribute("aria-describedby")).toBe(note.id);

    // The lock is decorative: the description and buttons carry the meaning.
    const lock = document.querySelector(".settings__secret svg");
    expect(lock).not.toBeNull();
    expect(lock?.getAttribute("aria-hidden")).toBe("true");

    expect(screen.getByRole("button", { name: strings.settings.changeSendingPasswordAria })).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.settings.removeSendingPasswordAria })).toBeTruthy();
  });

  it("Change enables an empty field and Cancel restores the locked one without a request", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp(saved);

    await user.click(await screen.findByRole("button", { name: strings.settings.changeSendingPasswordAria }));

    const field = await passwordField();
    expect(field.disabled).toBe(false);
    expect(field.value).toBe("");
    expect(document.activeElement).toBe(field);
    expect(screen.queryByRole("button", { name: strings.settings.changeSendingPasswordAria })).toBeNull();

    await user.type(field, "half-typed");
    await user.click(screen.getByRole("button", { name: strings.settings.cancelChangeSendingPassword }));

    const locked = await passwordField();
    expect(locked.disabled).toBe(true);
    expect(locked.value).toBe(strings.settings.sendingPasswordMask);
    expect(api.calls.some((c) => c.kind === "setSMTPCredentials")).toBe(false);

    // Changing again starts from empty: the cancelled text is gone.
    await user.click(screen.getByRole("button", { name: strings.settings.changeSendingPasswordAria }));
    expect((await passwordField()).value).toBe("");
  });

  it("saves a changed password, then locks the field again", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp(saved);

    await user.click(await screen.findByRole("button", { name: strings.settings.changeSendingPasswordAria }));
    await user.type(await passwordField(), "fresh-secret");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));

    await waitFor(() =>
      expect(api.calls).toContainEqual({ kind: "setSMTPCredentials", username: "", password: "fresh-secret" }),
    );

    await waitFor(async () => expect((await passwordField()).disabled).toBe(true));
    expect((await passwordField()).value).toBe(strings.settings.sendingPasswordMask);
  });

  it("keeps the saved password when only the username changes", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp({ ...saved, smtpUsername: "relay-user" });

    const save = await screen.findByRole("button", { name: strings.settings.setSendingPassword });
    // Nothing is edited yet, so there is nothing to save.
    expect((save as HTMLButtonElement).disabled).toBe(true);

    const username = screen.getByLabelText(strings.settings.sendingUsernameLabel);
    await user.clear(username);
    await user.type(username, "other-user");
    await user.click(save);

    // A null password omits the field, so the server keeps the saved one.
    await waitFor(() =>
      expect(api.calls).toContainEqual({ kind: "setSMTPCredentials", username: "other-user", password: null }),
    );
    expect((await passwordField()).disabled).toBe(true);
  });

  it("keeps the saved password when Change is opened but nothing is typed", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp({ ...saved, smtpUsername: "relay-user" });

    await user.click(await screen.findByRole("button", { name: strings.settings.changeSendingPasswordAria }));
    const username = screen.getByLabelText(strings.settings.sendingUsernameLabel);
    await user.clear(username);
    await user.type(username, "other-user");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));

    // A blank entry never replaces the saved password with an empty one.
    await waitFor(() =>
      expect(api.calls).toContainEqual({ kind: "setSMTPCredentials", username: "other-user", password: null }),
    );
  });

  it("Remove drops only the password and keeps the saved username", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp({ ...saved, smtpUsername: "relay-user" });

    await user.click(await screen.findByRole("button", { name: strings.settings.removeSendingPasswordAria }));

    await waitFor(() =>
      expect(api.calls).toContainEqual({ kind: "setSMTPCredentials", username: "relay-user", password: "" }),
    );
    expect(api.calls.some((c) => c.kind === "clearSMTPCredentials")).toBe(false);

    await waitFor(async () => expect((await passwordField()).disabled).toBe(false));
    expect((await passwordField()).value).toBe("");
    expect((screen.getByLabelText(strings.settings.sendingUsernameLabel) as HTMLInputElement).value).toBe("relay-user");
    expect(screen.queryByText(strings.settings.sendingPasswordSaved)).toBeNull();
  });

  it("Remove clears the credentials when there is no saved username", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp(saved);

    await user.click(await screen.findByRole("button", { name: strings.settings.removeSendingPasswordAria }));

    await waitFor(() => expect(api.calls).toContainEqual({ kind: "clearSMTPCredentials" }));
    await waitFor(async () => expect((await passwordField()).disabled).toBe(false));
  });

  it("stays locked after leaving and returning to the Accounts tab", async () => {
    const user = userEvent.setup({ delay: null });
    accountsApp(session);

    await user.type(await passwordField(), "new-secret");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));
    await waitFor(async () => expect((await passwordField()).disabled).toBe(true));

    await user.click(screen.getByRole("button", { name: strings.settings.generalTab }));
    await screen.findByLabelText(strings.settings.senderNameLabel);
    await user.click(screen.getByRole("button", { name: strings.settings.accountsTab }));

    const field = await passwordField();
    expect(field.disabled).toBe(true);
    expect(field.value).toBe(strings.settings.sendingPasswordMask);
  });
});

// The sending address (SPEC §5.6, §12.2): the address mail is sent as, for relays
// such as Amazon SES that authorize a specific identity rather than the login. It
// sits with the sending login but is a setting, so it saves through PATCH
// /api/settings on its own button.
describe("sending address", () => {
  const withAddress: SessionResponse = {
    ...session,
    settings: { ...baseSettings, senderAddress: "ann@relay.example.test" },
  };

  function accountsApp(initial: SessionResponse, configure: (api: FakeApi) => FakeApi = (api) => api) {
    const api = configure(new FakeApi().onSession(initial).onFolders(folders).onThreads("inbox", { total: 0, items: [] }));
    return { ...settingsApp(api, "/settings/accounts"), api };
  }

  const addressField = async () => (await screen.findByLabelText(strings.settings.sendingAddressLabel)) as HTMLInputElement;
  const saveButton = () => screen.getByRole("button", { name: strings.settings.saveSendingAddress }) as HTMLButtonElement;

  it("is blank by default, describes itself and keeps Save off until it changes", async () => {
    const user = userEvent.setup({ delay: null });
    accountsApp(session);

    const field = await addressField();
    expect(field.value).toBe("");
    expect(field.getAttribute("aria-describedby")).toBeTruthy();
    expect(screen.getByText(strings.settings.sendingAddressHint)).toBeTruthy();
    expect(saveButton().disabled).toBe(true);

    // Whitespace alone is still "no change".
    await user.type(field, "   ");
    expect(saveButton().disabled).toBe(true);

    await user.type(field, "ann@relay.example.test");
    expect(saveButton().disabled).toBe(false);
  });

  it("pre-fills the stored address", async () => {
    accountsApp(withAddress);

    expect((await addressField()).value).toBe("ann@relay.example.test");
    expect(saveButton().disabled).toBe(true);
  });

  it("saves the trimmed address with a PATCH that carries nothing else", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp(session);

    await user.type(await addressField(), "  ann@relay.example.test ");
    await user.click(saveButton());

    await waitFor(() => expect(api.settingsPatches()).toEqual([{ senderAddress: "ann@relay.example.test" }]));
    expect(await screen.findByText(strings.settings.sendingAddressSaved)).toBeTruthy();
    // The saved value is now the baseline, so there is nothing left to save.
    await waitFor(() => expect(saveButton().disabled).toBe(true));
    expect((await addressField()).value).toBe("ann@relay.example.test");
    // Saving the address never touches the sending login.
    expect(api.calls.some((c) => c.kind === "setSMTPCredentials")).toBe(false);
  });

  it("clears the address so sending falls back to the sign-in username", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp(withAddress);

    await user.clear(await addressField());
    await user.click(saveButton());

    await waitFor(() => expect(api.settingsPatches()).toEqual([{ senderAddress: "" }]));
    expect(await screen.findByText(strings.settings.sendingAddressCleared)).toBeTruthy();
  });

  it("shows the server's message and keeps what was typed when the address is refused", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = accountsApp(session, (fake) =>
      fake.onSettingsError({
        status: 400,
        code: "invalid_request",
        message: "That sending address isn't a valid email address.",
      }),
    );

    await user.type(await addressField(), "not an address");
    await user.click(saveButton());

    expect(await screen.findByText("That sending address isn't a valid email address.")).toBeTruthy();
    expect(api.settingsPatches()).toEqual([{ senderAddress: "not an address" }]);
    expect((await addressField()).value).toBe("not an address");
    expect(saveButton().disabled).toBe(false);
  });

  it("is still saved after leaving and returning to the Accounts tab", async () => {
    const user = userEvent.setup({ delay: null });
    accountsApp(session);

    await user.type(await addressField(), "ann@relay.example.test");
    await user.click(saveButton());
    await waitFor(() => expect(saveButton().disabled).toBe(true));

    await user.click(screen.getByRole("button", { name: strings.settings.generalTab }));
    await screen.findByLabelText(strings.settings.senderNameLabel);
    await user.click(screen.getByRole("button", { name: strings.settings.accountsTab }));

    expect((await addressField()).value).toBe("ann@relay.example.test");
  });

  it("is left alone by a save on the General tab", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onSession(withAddress).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api);

    await screen.findByLabelText(strings.settings.senderNameLabel);
    await user.click(screen.getByRole("button", { name: strings.settings.save }));

    await waitFor(() => expect(api.settingsPatches().length).toBe(1));
    expect(Object.keys(api.settingsPatches()[0] ?? {})).not.toContain("senderAddress");
  });
});

// Roaming of the separate sending login (SPEC §5.6): the server stores it for the
// account when it can, and Settings says so when it could not.
describe("sending login roaming note", () => {
  const withLogin: SessionResponse = { ...session, smtpCredentialsSet: true, smtpUsername: "relay-user" };

  function accountsApp(answer: SessionResponse) {
    const api = new FakeApi().onSession(answer).onFolders(folders).onThreads("inbox", { total: 0, items: [] });
    settingsApp(api, "/settings/accounts");

    return api;
  }

  it("says the login applies to this browser only when it is not stored", async () => {
    accountsApp({ ...withLogin, smtpRoaming: false });

    expect(await screen.findByText(strings.settings.sendingPasswordLocalOnly)).toBeTruthy();
  });

  it("shows no note when the login is stored or the server does not say", async () => {
    accountsApp({ ...withLogin, smtpRoaming: true });
    await screen.findByText(strings.settings.sendingPasswordSet);

    expect(screen.queryByText(strings.settings.sendingPasswordLocalOnly)).toBeNull();
  });

  it("shows no note when there is no separate login to store", async () => {
    accountsApp({ ...session, smtpRoaming: false });
    await screen.findByLabelText(strings.settings.sendingUsernameLabel);

    expect(screen.queryByText(strings.settings.sendingPasswordLocalOnly)).toBeNull();
  });

  it("re-reads the answer after a save", async () => {
    const user = userEvent.setup({ delay: null });
    const api = accountsApp({ ...session, smtpRoaming: false });

    await user.type(await screen.findByLabelText(strings.settings.sendingUsernameLabel), "relay-user");
    await user.click(screen.getByRole("button", { name: strings.settings.setSendingPassword }));

    expect(await screen.findByText(strings.settings.sendingPasswordLocalOnly)).toBeTruthy();
    // One read at load and one after the save.
    await waitFor(() => expect(api.sessionCalls()).toBeGreaterThanOrEqual(2));
  });
});
