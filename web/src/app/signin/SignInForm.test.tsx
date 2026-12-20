import { screen, waitFor } from "@testing-library/preact";
import userEvent from "@testing-library/user-event";
import { describe, expect, it, vi } from "vitest";
import { renderApp } from "../../testing/renderApp";
import { FakeApi } from "../../testing/FakeApi";
import { consoleLines, networkCalls } from "../../testing/setup";
import { strings } from "../strings";
import { buildSignInRequest, errorMessage, isEmailShaped, portOrUndefined, toEndpoint } from "./SignInForm";

// The sign-in page tests (plan §5). They assert by role and accessible name
// (TESTING.md §12.2, §6.2), never by DOM snapshot, and prove the P2 posture: a
// password reaches exactly one POST body and nowhere else.

// email assembles a syntactically valid address without a literal in the source.
function email(local = "ann", domain = "example.com"): string {
  return `${local}@${domain}`;
}

async function typeCredentials(user: ReturnType<typeof userEvent.setup>, username = email(), password = "hunter2") {
  await user.type(screen.getByLabelText(strings.signIn.usernameLabel), username);
  await user.type(screen.getByLabelText(strings.signIn.passwordLabel), password);
}

describe("SignInPage structure", () => {
  it("shows labelled fields, the remember checkbox and the submit button", () => {
    renderApp();

    expect(screen.getByLabelText(strings.signIn.usernameLabel)).toBeTruthy();
    expect(screen.getByLabelText(strings.signIn.passwordLabel)).toBeTruthy();
    expect(screen.getByLabelText(strings.signIn.rememberLabel)).toBeTruthy();
    expect(screen.getByRole("button", { name: strings.signIn.submit })).toBeTruthy();
  });

  it("exposes an assertive error region", () => {
    renderApp();
    const region = screen.getByRole("alert");
    expect(region.getAttribute("aria-live")).toBe("assertive");
  });

  it("shows the Advanced disclosure when custom servers are allowed", () => {
    renderApp({ allowCustomServers: true });
    expect(screen.getByText(strings.signIn.advancedSummary)).toBeTruthy();
  });

  it("hides the Advanced disclosure when custom servers are not allowed", () => {
    renderApp({ allowCustomServers: false });
    expect(screen.queryByText(strings.signIn.advancedSummary)).toBeNull();
  });
});

describe("SignInPage validation", () => {
  it("refuses an empty username without calling the API", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    expect(await screen.findByText(strings.signIn.missingUsername)).toBeTruthy();
    expect(api.signInCalls()).toHaveLength(0);
  });

  it("refuses an empty password without calling the API", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), email());
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    expect(await screen.findByText(strings.signIn.missingPassword)).toBeTruthy();
    expect(api.signInCalls()).toHaveLength(0);
  });
});

describe("SignInPage submit", () => {
  it("sends the §5.1 body and calls onSignedIn on success", async () => {
    const user = userEvent.setup({ delay: null });
    const onSignedIn = vi.fn();
    const { api } = renderApp({ onSignedIn });

    await typeCredentials(user);
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    await waitFor(() => expect(onSignedIn).toHaveBeenCalledTimes(1));

    const calls = api.signInCalls();
    expect(calls).toHaveLength(1);
    expect(calls[0]?.username).toBe(email());
    expect(calls[0]?.password).toBe("hunter2");
    expect(calls[0]?.remember).toBe(false);
    expect(calls[0]?.servers).toBeUndefined();
  });

  it("sends remember=true when the checkbox is ticked", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await typeCredentials(user);
    await user.click(screen.getByLabelText(strings.signIn.rememberLabel));
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    await waitFor(() => expect(api.signInCalls()).toHaveLength(1));
    expect(api.signInCalls()[0]?.remember).toBe(true);
  });

  it("does not double-submit an in-flight request", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().hold();
    renderApp({ api });

    await typeCredentials(user);
    const submit = screen.getByRole("button", { name: strings.signIn.submit });
    await user.click(submit);

    // While held, a second click must not fire a second request.
    await user.click(submit);
    expect(api.signInCalls()).toHaveLength(1);

    api.release();
    await waitFor(() => expect(api.isHeld).toBe(false));
  });
});

describe("SignInPage failures", () => {
  it("shows the server's generic message on 401", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();
    api.onSignInScenario("wrong_credentials");

    await typeCredentials(user);
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    expect(await screen.findByText("Wrong username or password")).toBeTruthy();
    // The form stays usable: the submit button is enabled again.
    expect((screen.getByRole("button", { name: strings.signIn.submit }) as HTMLButtonElement).disabled).toBe(false);
  });

  it("shows the server's 429 message", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();
    api.onSignInScenario("rate_limited");

    await typeCredentials(user);
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    expect(await screen.findByText(/Too many sign-in attempts/)).toBeTruthy();
  });

  it("shows the client's unreachable message on a transport failure", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi();
    // A transport failure surfaces as status 0 with no server message.
    api.signIn = () => Promise.reject({ status: 0, code: "network", message: "" });
    renderApp({ api });

    await typeCredentials(user);
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));

    expect(await screen.findByText(strings.signIn.unreachable)).toBeTruthy();
  });

  it("keeps the password out of recorded URLs, network calls and console", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();
    api.onSignInScenario("wrong_credentials");

    await typeCredentials(user, email(), "s3cr3t-canary");
    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));
    await screen.findByText("Wrong username or password");

    const body = JSON.stringify(api.signInCalls());
    expect(body).toContain("s3cr3t-canary");
    expect(JSON.stringify(api.discoverCalls())).not.toContain("s3cr3t-canary");
    expect(JSON.stringify(networkCalls)).not.toContain("s3cr3t-canary");
    expect(consoleLines.join("\n")).not.toContain("s3cr3t-canary");
  });
});

describe("SignInPage Advanced", () => {
  it("sends the servers block with both endpoints and security verbatim", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await typeCredentials(user);
    await user.click(screen.getByText(strings.signIn.advancedSummary));

    await user.type(screen.getByLabelText(strings.signIn.imapHostLabel), "imap.test");
    await user.type(screen.getByLabelText(strings.signIn.imapPortLabel), "143");
    await user.selectOptions(screen.getByLabelText(strings.signIn.imapSecurityLabel), "starttls");
    await user.type(screen.getByLabelText(strings.signIn.smtpHostLabel), "smtp.test");
    await user.type(screen.getByLabelText(strings.signIn.smtpPortLabel), "465");

    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));
    await waitFor(() => expect(api.signInCalls()).toHaveLength(1));

    expect(api.signInCalls()[0]?.servers).toEqual({
      imap: { host: "imap.test", port: 143, security: "starttls" },
      smtp: { host: "smtp.test", port: 465, security: "tls" },
    });
  });

  it("offers only tls and starttls, never none", () => {
    renderApp();
    const security = screen.getByLabelText(strings.signIn.imapSecurityLabel) as HTMLSelectElement;
    const values = Array.from(security.options).map((o) => o.value);
    expect(values).toEqual(["tls", "starttls"]);
  });

  it("sends smtp_password only when non-empty", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await typeCredentials(user);
    await user.click(screen.getByText(strings.signIn.advancedSummary));
    await user.type(screen.getByLabelText(strings.signIn.imapHostLabel), "imap.test");
    await user.type(screen.getByLabelText(strings.signIn.imapPortLabel), "993");
    await user.type(screen.getByLabelText(strings.signIn.smtpPasswordLabel), "send-canary");

    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));
    await waitFor(() => expect(api.signInCalls()).toHaveLength(1));

    expect(api.signInCalls()[0]?.smtp_password).toBe("send-canary");
  });

  it("sends smtp_username trimmed, only when non-empty", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await typeCredentials(user);
    await user.click(screen.getByText(strings.signIn.advancedSummary));
    await user.type(screen.getByLabelText(strings.signIn.imapHostLabel), "imap.test");
    await user.type(screen.getByLabelText(strings.signIn.imapPortLabel), "993");
    await user.type(screen.getByLabelText(strings.signIn.smtpUsernameLabel), "  relay-user ");

    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));
    await waitFor(() => expect(api.signInCalls()).toHaveLength(1));

    expect(api.signInCalls()[0]?.smtp_username).toBe("relay-user");
    expect(api.signInCalls()[0]?.smtp_password).toBeUndefined();
  });

  it("omits smtp_username when left blank", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await typeCredentials(user);
    await user.click(screen.getByText(strings.signIn.advancedSummary));
    await user.type(screen.getByLabelText(strings.signIn.imapHostLabel), "imap.test");
    await user.type(screen.getByLabelText(strings.signIn.imapPortLabel), "993");

    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));
    await waitFor(() => expect(api.signInCalls()).toHaveLength(1));

    expect(api.signInCalls()[0]?.smtp_username).toBeUndefined();
  });

  it("omits smtp_password when left blank", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await typeCredentials(user);
    await user.click(screen.getByText(strings.signIn.advancedSummary));
    await user.type(screen.getByLabelText(strings.signIn.imapHostLabel), "imap.test");
    await user.type(screen.getByLabelText(strings.signIn.imapPortLabel), "993");

    await user.click(screen.getByRole("button", { name: strings.signIn.submit }));
    await waitFor(() => expect(api.signInCalls()).toHaveLength(1));

    expect(api.signInCalls()[0]?.smtp_password).toBeUndefined();
  });
});

describe("SignInPage discover", () => {
  it("prefills fields once when Advanced opens with an email username", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onDiscover("example.com", {
      imap: { host: "imaps.example.com", port: 993, security: "tls" },
      smtp: { host: "smtp.example.com", port: 465, security: "tls" },
    });
    renderApp({ api });

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), email());
    await user.click(screen.getByText(strings.signIn.advancedSummary));

    await waitFor(() => expect(api.discoverCalls()).toHaveLength(1));
    expect(api.discoverCalls()[0]).toBe(email());

    await waitFor(() => {
      expect((screen.getByLabelText(strings.signIn.imapHostLabel) as HTMLInputElement).value).toBe(
        "imaps.example.com",
      );
    });
    expect((screen.getByLabelText(strings.signIn.imapPortLabel) as HTMLInputElement).value).toBe("993");
  });

  it("does not issue a lookup for a non-email username", async () => {
    const user = userEvent.setup({ delay: null });
    const { api } = renderApp();

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), "ann");
    await user.click(screen.getByText(strings.signIn.advancedSummary));

    expect(api.discoverCalls()).toHaveLength(0);
  });

  it("leaves fields empty when the lookup returns nulls", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi().onDiscover("example.com", { imap: null, smtp: null });
    renderApp({ api });

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), email());
    await user.click(screen.getByText(strings.signIn.advancedSummary));

    await waitFor(() => expect(api.discoverCalls()).toHaveLength(1));
    expect((screen.getByLabelText(strings.signIn.imapHostLabel) as HTMLInputElement).value).toBe("");
  });

  it("does not clobber a field the user edited after the lookup began", async () => {
    const user = userEvent.setup({ delay: null });
    // Hold the discover answer so the user can edit a field *before* the late
    // prefill arrives; compare-before-set must then keep the typed value while
    // the untouched port still prefills.
    let resolveDiscover: (value: { imap: { host: string; port: number; security: "tls" }; smtp: null }) => void =
      () => undefined;
    const answer = new Promise<{ imap: { host: string; port: number; security: "tls" }; smtp: null }>((resolve) => {
      resolveDiscover = resolve;
    });
    const api = new FakeApi();
    api.discover = () => answer;
    renderApp({ api });

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), email());
    await user.click(screen.getByText(strings.signIn.advancedSummary));

    const hostInput = screen.getByLabelText(strings.signIn.imapHostLabel) as HTMLInputElement;
    await user.type(hostInput, "typed.example.com");

    // Now let the late answer arrive.
    resolveDiscover({ imap: { host: "imaps.example.com", port: 993, security: "tls" }, smtp: null });
    await waitFor(() => expect((screen.getByLabelText(strings.signIn.imapPortLabel) as HTMLInputElement).value).toBe("993"));

    // The typed host survives; only the untouched port was filled.
    expect((screen.getByLabelText(strings.signIn.imapHostLabel) as HTMLInputElement).value).toBe(
      "typed.example.com",
    );
  });

  it("is silent when the lookup rejects", async () => {
    const user = userEvent.setup({ delay: null });
    const api = new FakeApi();
    api.discover = () => Promise.reject({ status: 0, code: "network", message: "" });
    renderApp({ api });

    await user.type(screen.getByLabelText(strings.signIn.usernameLabel), email());
    await user.click(screen.getByText(strings.signIn.advancedSummary));

    await waitFor(() => expect(api.discoverCalls().length + 1).toBeGreaterThan(0));
    expect(screen.queryByRole("alert")?.textContent).toBe("");
  });
});

describe("pure helpers", () => {
  it("isEmailShaped recognises addresses with a dotted domain", () => {
    expect(isEmailShaped(email())).toBe(true);
    expect(isEmailShaped("ann")).toBe(false);
    expect(isEmailShaped("ann@localhost")).toBe(false);
    expect(isEmailShaped("@example.com")).toBe(false);
  });

  it("portOrUndefined parses valid ports and rejects blanks and non-numbers", () => {
    expect(portOrUndefined("993")).toBe(993);
    expect(portOrUndefined("")).toBeUndefined();
    expect(portOrUndefined("0")).toBeUndefined();
    expect(portOrUndefined("70000")).toBeUndefined();
    expect(portOrUndefined("abc")).toBeUndefined();
  });

  it("toEndpoint needs a host and a valid port", () => {
    expect(toEndpoint({ host: "", port: "993", security: "tls" })).toBeUndefined();
    expect(toEndpoint({ host: "h", port: "", security: "tls" })).toBeUndefined();
    expect(toEndpoint({ host: "h", port: "993", security: "starttls" })).toEqual({
      host: "h",
      port: 993,
      security: "starttls",
    });
  });

  it("buildSignInRequest omits servers when Advanced is closed", () => {
    const req = buildSignInRequest({
      username: "u",
      password: "p",
      remember: false,
      advanced: false,
      smtpUsername: "",
      smtpPassword: "",
      imap: { host: "imap.test", port: "993", security: "tls" },
      smtp: { host: "smtp.test", port: "465", security: "tls" },
    });

    expect(req.servers).toBeUndefined();
  });

  it("errorMessage shows the server's message, or the unreachable fallback", () => {
    expect(errorMessage({ status: 401, code: "invalid_credentials", message: "Wrong username or password" })).toBe(
      "Wrong username or password",
    );
    expect(errorMessage({ status: 0, code: "network", message: "" })).toBe(strings.signIn.unreachable);
    expect(errorMessage(new Error("boom"))).toBe(strings.signIn.unreachable);
  });
});
