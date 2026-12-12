import { describe, expect, it } from "vitest";
import { FakeApi, fakeMessages } from "./FakeApi";

// FakeApi is production-grade test infrastructure (TESTING.md §5.2): its own
// behavior — scenarios, recording, the hold hook, per-domain discovery — is
// covered so a test relying on it can trust it.

describe("FakeApi sign-in", () => {
  it("records each call and returns a user echoing the username", async () => {
    const api = new FakeApi();
    const res = await api.signIn({ username: "ann", password: "pw", remember: false });

    expect(res.user.username).toBe("ann");
    expect(api.signInCalls()).toHaveLength(1);
  });

  it("throws the scenario's envelope with the fake's own message copy", async () => {
    const api = new FakeApi().onSignInScenario("wrong_credentials");

    await expect(api.signIn({ username: "ann", password: "pw", remember: false })).rejects.toEqual({
      status: 401,
      code: "invalid_credentials",
      message: fakeMessages.wrongCredentials,
    });
  });

  it("only fails custom_servers_disabled when a servers block is present", async () => {
    const api = new FakeApi().onSignInScenario("custom_servers_disabled");

    await expect(
      api.signIn({
        username: "ann",
        password: "pw",
        remember: false,
        servers: { imap: { host: "h", port: 993, security: "tls" } },
      }),
    ).rejects.toMatchObject({ code: "custom_servers_disabled" });

    await expect(api.signIn({ username: "ann", password: "pw", remember: false })).resolves.toBeTruthy();
  });

  it("holds a request open until released", async () => {
    const api = new FakeApi().hold();
    let settled = false;
    const pending = api.signIn({ username: "ann", password: "pw", remember: false }).then(() => {
      settled = true;
    });

    await Promise.resolve();
    expect(settled).toBe(false);
    expect(api.isHeld).toBe(true);

    api.release();
    await pending;
    expect(settled).toBe(true);
  });
});

describe("FakeApi discover", () => {
  it("returns the scripted answer for a known domain and nulls otherwise", async () => {
    const api = new FakeApi().onDiscover("example.com", {
      imap: { host: "imaps.example.com", port: 993, security: "tls" },
      smtp: null,
    });

    const known = await api.discover("ann" + "@" + "example.com");
    expect(known.imap?.host).toBe("imaps.example.com");

    const unknown = await api.discover("ann" + "@" + "other.example");
    expect(unknown).toEqual({ imap: null, smtp: null });
    expect(api.discoverCalls()).toHaveLength(2);
  });
});
