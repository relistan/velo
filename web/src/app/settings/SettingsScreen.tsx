import type { JSX } from "preact";
import { useEffect, useRef, useState } from "preact/hooks";
import { Icon } from "../../design/IconSprite";
import type { ApiClient, SessionResponse, SettingsPatch, SettingsSummary } from "../api/types";
import type { ApiError } from "../api/types";
import { strings } from "../strings";
import { useDeps } from "../deps";
import type { SettingsTab } from "../router/routes";
import type { ShellStore } from "../shell/store";
import "./settings.css";

// The settings screen (031, SPEC §15.2). It is a shell screen, not a list: it
// renders a section nav and the active tab, and it owns the general form and the
// account maintenance actions. It reads the session signal the shell holds, so a
// saved setting is reflected everywhere immediately (no second source of truth).
export interface SettingsScreenProps {
  readonly store: ShellStore;
  readonly session: SessionResponse;
  readonly api: ApiClient;
}

export function SettingsScreen({ store, session, api }: SettingsScreenProps): JSX.Element {
  const tab: SettingsTab = store.route.value.tab ?? "general";

  return (
    <div class="settings">
      <h1 class="settings__title">{strings.settings.title}</h1>
      <nav class="settings__nav" aria-label={strings.settings.navLabel}>
        <SettingsTabLink store={store} tab="general" current={tab} label={strings.settings.generalTab} />
        <SettingsTabLink store={store} tab="accounts" current={tab} label={strings.settings.accountsTab} />
      </nav>
      <div class="settings__panel">
        {tab === "accounts" ? (
          <AccountsPanel store={store} session={session} api={api} />
        ) : (
          <GeneralPanel store={store} session={session} api={api} />
        )}
      </div>
    </div>
  );
}

/** SettingsTabLink is one section link that navigates by route. */
function SettingsTabLink(props: {
  store: ShellStore;
  tab: SettingsTab;
  current: SettingsTab;
  label: string;
}): JSX.Element {
  return (
    <button
      type="button"
      class={`settings__tab${props.tab === props.current ? " settings__tab--current" : ""}`}
      aria-current={props.tab === props.current ? "page" : undefined}
      onClick={() => void props.store.showRoute({ view: "settings", tab: props.tab, page: 1 })}
    >
      {props.label}
    </button>
  );
}

/** GeneralPanel is the preferences form (031, plan §1). */
function GeneralPanel({ store, session, api }: SettingsScreenProps): JSX.Element {
  return <SettingsForm store={store} session={session} api={api} />;
}

/** AccountsPanel is account maintenance: sign out everywhere and clear cache. */
function AccountsPanel({ store, session, api }: SettingsScreenProps): JSX.Element {
  // Destructive actions confirm through the injected seam, never window.confirm
  // (031 review B1, TESTING §4.5/§12.5).
  const { confirm } = useDeps();
  const [smtpSet, setSMTPSet] = useState(session.smtpCredentialsSet);
  // Whether the separate login is stored for the account as well as this session
  // (SPEC §5.6). Undefined is unknown, which shows no note.
  const [roaming, setRoaming] = useState(session.smtpRoaming);
  // The login the server holds, as against the (possibly edited) field value.
  const [savedUsername, setSavedUsername] = useState(session.smtpUsername ?? "");
  const [smtpUsername, setSMTPUsername] = useState(session.smtpUsername ?? "");
  const [smtpPassword, setSMTPPassword] = useState("");
  // A separate sending password is saved. The server never returns it, so the
  // field shows a locked mask until the user chooses Change (velo-bf4).
  const [passwordSaved, setPasswordSaved] = useState(session.smtpPasswordSet);
  const [changing, setChanging] = useState(false);
  const [busy, setBusy] = useState(false);
  // The address mail is sent as. It is a setting, not a credential, so it saves
  // through PATCH /api/settings on its own button (SPEC §5.6, §12.2).
  const [savedAddress, setSavedAddress] = useState(session.settings.senderAddress);
  const [senderAddress, setSenderAddress] = useState(session.settings.senderAddress);
  const passwordRef = useRef<HTMLInputElement>(null);
  const locked = passwordSaved && !changing;

  const runAccountAction = async (
    action: () => Promise<void>,
    done: string,
    failed: string,
  ): Promise<void> => {
    setBusy(true);
    try {
      await action();
      store.showToast(done);
    } catch (err) {
      store.showToast((err as Partial<ApiError>).message || failed, { tone: "error" });
    } finally {
      setBusy(false);
    }
  };

  const typedPassword = locked ? "" : smtpPassword;
  const username = smtpUsername.trim();

  // With a password saved, a blank entry means "keep it": the field is omitted
  // from the PUT, never sent as "" (which would drop the saved password). With
  // none saved, a blank one is sent as "" like any replace (SPEC §5.6, velo-bf4).
  const passwordToSend: string | null = passwordSaved && typedPassword.trim() === "" ? null : typedPassword;

  // The server rejects a body with neither field, so the save button stays off
  // until one is filled in. With a password saved there is also nothing to save
  // while the login is as stored and no new password is typed (SPEC §5.6).
  const nothingToSave = passwordSaved
    ? passwordToSend === null && username === savedUsername
    : username === "" && typedPassword.trim() === "";

  // Mirror what the server now holds into the shell's session signal, so leaving
  // and returning to this tab shows the same state rather than the load-time one.
  const syncSession = (login: string, hasPassword: boolean, stored?: boolean): void => {
    const { smtpUsername: _previous, smtpRoaming: _roaming, ...rest } = session;
    store.setSession({
      ...rest,
      smtpCredentialsSet: login !== "" || hasPassword,
      smtpPasswordSet: hasPassword,
      ...(login !== "" && { smtpUsername: login }),
      ...(stored !== undefined && { smtpRoaming: stored }),
    });
  };

  // After a save the server decides whether the credentials could be stored for
  // the account, so ask it. A failed read leaves the answer unknown, never wrong.
  const readRoaming = async (): Promise<boolean | undefined> => {
    try {
      return (await api.session()).smtpRoaming;
    } catch {
      return undefined;
    }
  };

  const setPassword = (): void => {
    if (nothingToSave) {
      return;
    }

    void runAccountAction(
      async () => {
        await api.setSMTPCredentials(username, passwordToSend);
        const hasPassword = passwordSaved ? true : typedPassword.trim() !== "";
        setSMTPSet(username !== "" || hasPassword);
        setSavedUsername(username);
        setPasswordSaved(hasPassword);
        setSMTPPassword("");
        setChanging(false);
        const stored = await readRoaming();
        setRoaming(stored);
        syncSession(username, hasPassword, stored);
      },
      strings.settings.saved,
      strings.settings.sendingPasswordFailed,
    );
  };

  const clearPassword = (): void => {
    void runAccountAction(
      async () => {
        await api.clearSMTPCredentials();
        setSMTPSet(false);
        setSMTPUsername("");
        setSavedUsername("");
        setPasswordSaved(false);
        setSMTPPassword("");
        setChanging(false);
        setRoaming(undefined);
        syncSession("", false);
      },
      strings.settings.sendingPasswordCleared,
      strings.settings.sendingPasswordFailed,
    );
  };

  // Remove drops only the saved password: the saved login stays, through the same
  // PUT replace the form uses, or DELETE when there is no login to keep.
  const removePassword = (): void => {
    void runAccountAction(
      async () => {
        if (savedUsername === "") {
          await api.clearSMTPCredentials();
        } else {
          await api.setSMTPCredentials(savedUsername, "");
        }

        setSMTPSet(savedUsername !== "");
        setPasswordSaved(false);
        setSMTPPassword("");
        setChanging(false);
        const stored = await readRoaming();
        setRoaming(stored);
        syncSession(savedUsername, false, stored);
      },
      strings.settings.sendingPasswordRemoved,
      strings.settings.sendingPasswordFailed,
    );
  };

  const address = senderAddress.trim();

  const saveAddress = (): void => {
    if (address === savedAddress) {
      return;
    }

    void runAccountAction(
      async () => {
        const saved = await api.patchSettings({ senderAddress: address });
        setSavedAddress(saved.senderAddress);
        setSenderAddress(saved.senderAddress);
        store.setSession({ ...session, settings: saved });
      },
      address === "" ? strings.settings.sendingAddressCleared : strings.settings.sendingAddressSaved,
      strings.settings.sendingAddressFailed,
    );
  };

  const startChange = (): void => {
    setSMTPPassword("");
    setChanging(true);
  };

  // The input is still disabled in the render that starts a change, so focus it
  // once that render has enabled it.
  useEffect(() => {
    if (changing) {
      passwordRef.current?.focus();
    }
  }, [changing]);

  const cancelChange = (): void => {
    setSMTPPassword("");
    setChanging(false);
  };

  return (
    <div class="settings__accounts">
      <section class="settings__section" aria-labelledby="settings-sending">
        <h2 id="settings-sending" class="settings__heading">
          {strings.settings.sendingPasswordHeading}
        </h2>
        <p class="settings__hint">{strings.settings.sendingPasswordHint}</p>
        {smtpSet ? (
          <p class="settings__status">{strings.settings.sendingPasswordSet}</p>
        ) : null}
        {smtpSet && roaming === false ? (
          <p class="settings__hint">{strings.settings.sendingPasswordLocalOnly}</p>
        ) : null}
        <label class="settings__field">
          <span class="settings__label">{strings.settings.sendingUsernameLabel}</span>
          <input
            type="text"
            class="settings__input"
            value={smtpUsername}
            autoComplete="off"
            onInput={(e) => setSMTPUsername((e.target as HTMLInputElement).value)}
          />
        </label>
        <div class="settings__field">
          <label class="settings__label" for="settings-sending-password">
            {strings.settings.sendingPasswordLabel}
          </label>
          <div class="settings__secret">
            {locked ? (
              <span class="settings__secret-icon">
                <Icon name="lock" size={16} />
              </span>
            ) : null}
            <input
              id="settings-sending-password"
              ref={passwordRef}
              type="password"
              class={`settings__input settings__secret-input${locked ? " settings__secret-input--locked" : ""}`}
              value={locked ? strings.settings.sendingPasswordMask : smtpPassword}
              disabled={locked}
              autoComplete={locked ? "off" : "new-password"}
              aria-describedby={locked ? "settings-sending-password-saved" : undefined}
              onInput={(e) => setSMTPPassword((e.target as HTMLInputElement).value)}
            />
            {passwordSaved ? (
              <div class="settings__secret-actions">
                {locked ? (
                  <>
                    <button
                      type="button"
                      class="settings__button"
                      aria-label={strings.settings.changeSendingPasswordAria}
                      disabled={busy}
                      onClick={startChange}
                    >
                      {strings.settings.changeSendingPassword}
                    </button>
                    <button
                      type="button"
                      class="settings__button"
                      aria-label={strings.settings.removeSendingPasswordAria}
                      disabled={busy}
                      onClick={removePassword}
                    >
                      {strings.settings.removeSendingPassword}
                    </button>
                  </>
                ) : (
                  <button type="button" class="settings__button" disabled={busy} onClick={cancelChange}>
                    {strings.settings.cancelChangeSendingPassword}
                  </button>
                )}
              </div>
            ) : null}
          </div>
          {locked ? (
            <span id="settings-sending-password-saved" class="settings__hint">
              {strings.settings.sendingPasswordSaved}
            </span>
          ) : null}
        </div>
        <div class="settings__buttons">
          <button
            type="button"
            class="settings__button"
            disabled={busy || nothingToSave}
            onClick={setPassword}
          >
            {strings.settings.setSendingPassword}
          </button>
          {smtpSet ? (
            <button type="button" class="settings__button" disabled={busy} onClick={clearPassword}>
              {strings.settings.clearSendingPassword}
            </button>
          ) : null}
        </div>
        <div class="settings__field">
          <label class="settings__label" for="settings-sending-address">
            {strings.settings.sendingAddressLabel}
          </label>
          <input
            id="settings-sending-address"
            type="email"
            class="settings__input"
            value={senderAddress}
            autoComplete="off"
            aria-describedby="settings-sending-address-hint"
            placeholder={session.user.username}
            onInput={(e) => setSenderAddress((e.target as HTMLInputElement).value)}
          />
          <span id="settings-sending-address-hint" class="settings__hint">
            {strings.settings.sendingAddressHint}
          </span>
        </div>
        <div class="settings__buttons">
          <button
            type="button"
            class="settings__button"
            disabled={busy || address === savedAddress}
            onClick={saveAddress}
          >
            {strings.settings.saveSendingAddress}
          </button>
        </div>
      </section>

      <section class="settings__section" aria-labelledby="settings-signout">
        <h2 id="settings-signout" class="settings__heading">
          {strings.settings.signOutHeading}
        </h2>
        <button
          type="button"
          class="settings__button"
          disabled={busy}
          onClick={() => {
            if (!confirm(strings.settings.signOutOthersConfirm)) {
              return;
            }

            void runAccountAction(
              () => api.signOut(true),
              strings.settings.signOutOthersDone,
              strings.settings.signOutOthersFailed,
            );
          }}
        >
          {strings.settings.signOutOthers}
        </button>
      </section>

      <section class="settings__section" aria-labelledby="settings-cache">
        <h2 id="settings-cache" class="settings__heading">
          {strings.settings.clearCacheHeading}
        </h2>
        <p class="settings__hint">{strings.settings.clearCacheHint}</p>
        <button
          type="button"
          class="settings__button"
          disabled={busy}
          onClick={() => {
            if (!confirm(strings.settings.clearCacheConfirm)) {
              return;
            }

            void runAccountAction(
              () => api.clearCache(),
              strings.settings.clearCacheDone,
              strings.settings.clearCacheFailed,
            );
          }}
        >
          {strings.settings.clearCache}
        </button>
      </section>
    </div>
  );
}

/** SettingsForm is the preferences form, bound to the session settings. */
export function SettingsForm({ store, session, api }: SettingsScreenProps): JSX.Element {
  const [form, setForm] = useState<SettingsSummary>(session.settings);
  const [busy, setBusy] = useState(false);
  const [notice, setNotice] = useState<string | null>(null);

  const update = <K extends keyof SettingsSummary>(key: K, value: SettingsSummary[K]): void => {
    setForm((prev) => ({ ...prev, [key]: value }));
  };

  const save = async (): Promise<void> => {
    setBusy(true);
    setNotice(null);

    const patch: SettingsPatch = {
      signature: form.signature,
      senderName: form.senderName,
      conversationView: form.conversationView,
      density: form.density,
      pageSize: form.pageSize,
      undoSendSeconds: form.undoSendSeconds,
      images: form.images,
      theme: form.theme,
      shortcuts: form.shortcuts,
    };

    try {
      const saved = await api.patchSettings(patch);
      // Update the shell's session signal from the server's truth, so every
      // consumer (page size, conversation view, theme) reads one value.
      store.setSession({ ...session, settings: saved });
      setForm(saved);
      setNotice(strings.settings.saved);
    } catch (err) {
      setNotice((err as Partial<ApiError>).message || strings.settings.saveFailed);
    } finally {
      setBusy(false);
    }
  };

  return (
    <form
      class="settings__form"
      onSubmit={(e) => {
        e.preventDefault();
        void save();
      }}
    >
      <label class="settings__field">
        <span class="settings__label">{strings.settings.senderNameLabel}</span>
        <input
          type="text"
          class="settings__input"
          value={form.senderName}
          onInput={(e) => update("senderName", (e.target as HTMLInputElement).value)}
        />
      </label>

      <label class="settings__field">
        <span class="settings__label">{strings.settings.signatureLabel}</span>
        <textarea
          class="settings__input settings__textarea"
          aria-label={strings.settings.signatureLabel}
          value={form.signature}
          onInput={(e) => update("signature", (e.target as HTMLTextAreaElement).value)}
        />
        <span class="settings__hint">{strings.settings.signatureHint}</span>
      </label>

      <label class="settings__field settings__field--row">
        <input
          type="checkbox"
          checked={form.conversationView}
          onChange={(e) => update("conversationView", (e.target as HTMLInputElement).checked)}
        />
        <span class="settings__label">{strings.settings.conversationViewLabel}</span>
      </label>

      <label class="settings__field settings__field--row">
        <input
          type="checkbox"
          checked={form.shortcuts}
          onChange={(e) => update("shortcuts", (e.target as HTMLInputElement).checked)}
        />
        <span class="settings__label">{strings.settings.shortcutsLabel}</span>
      </label>

      <label class="settings__field">
        <span class="settings__label">{strings.settings.densityLabel}</span>
        <select
          class="settings__input"
          value={form.density}
          onChange={(e) => update("density", (e.target as HTMLSelectElement).value as SettingsSummary["density"])}
        >
          <option value="default">{strings.settings.densityDefault}</option>
          <option value="comfortable">{strings.settings.densityComfortable}</option>
          <option value="compact">{strings.settings.densityCompact}</option>
        </select>
      </label>

      <label class="settings__field">
        <span class="settings__label">{strings.settings.pageSizeLabel}</span>
        <select
          class="settings__input"
          value={String(form.pageSize)}
          onChange={(e) => update("pageSize", Number((e.target as HTMLSelectElement).value))}
        >
          <option value="25">25</option>
          <option value="50">50</option>
          <option value="100">100</option>
        </select>
      </label>

      <label class="settings__field">
        <span class="settings__label">{strings.settings.undoSendLabel}</span>
        <select
          class="settings__input"
          value={String(form.undoSendSeconds)}
          onChange={(e) => update("undoSendSeconds", Number((e.target as HTMLSelectElement).value))}
        >
          <option value="5">{strings.settings.seconds.replace("{n}", "5")}</option>
          <option value="10">{strings.settings.seconds.replace("{n}", "10")}</option>
          <option value="20">{strings.settings.seconds.replace("{n}", "20")}</option>
          <option value="30">{strings.settings.seconds.replace("{n}", "30")}</option>
        </select>
      </label>

      <label class="settings__field">
        <span class="settings__label">{strings.settings.imagesLabel}</span>
        <select
          class="settings__input"
          value={form.images}
          onChange={(e) => update("images", (e.target as HTMLSelectElement).value as SettingsSummary["images"])}
        >
          <option value="ask">{strings.settings.imagesAsk}</option>
          <option value="always">{strings.settings.imagesAlways}</option>
        </select>
      </label>

      <label class="settings__field">
        <span class="settings__label">{strings.settings.themeLabel}</span>
        <select
          class="settings__input"
          value={form.theme}
          onChange={(e) => update("theme", (e.target as HTMLSelectElement).value as SettingsSummary["theme"])}
        >
          <option value="system">{strings.settings.themeSystem}</option>
          <option value="light">{strings.settings.themeLight}</option>
          <option value="dark">{strings.settings.themeDark}</option>
        </select>
      </label>

      <div class="settings__buttons">
        <button type="submit" class="settings__button settings__button--primary" disabled={busy}>
          {busy ? strings.settings.saving : strings.settings.save}
        </button>
      </div>

      {notice !== null ? (
        <p class="settings__notice" role="status">
          {notice}
        </p>
      ) : null}
    </form>
  );
}
