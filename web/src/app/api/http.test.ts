import { describe, expect, it } from "vitest";
import { HttpApiClient, type FetchFn } from "./http";
import type { ApiError } from "./types";

// The HTTP client is the only module allowed to touch the network (plan §2.2).
// Its tests give it a fake fetch rather than the global, so the setup's network
// guard stays intact and no real request is made.

// jsonResponse builds a Response-like object for the fake fetch.
function jsonResponse(status: number, body: unknown): Response {
  return {
    ok: status >= 200 && status < 300,
    status,
    text: () => Promise.resolve(body === null ? "" : JSON.stringify(body)),
  } as Response;
}

// capture records the request a fake fetch saw.
interface Captured {
  url?: string;
  init?: RequestInit;
}

function fakeFetch(response: Response, captured: Captured): FetchFn {
  return (url, init) => {
    captured.url = url;
    captured.init = init;
    return Promise.resolve(response);
  };
}

describe("HttpApiClient.signIn", () => {
  it("POSTs the body with the X-Velo header and parses the response", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, { user: { id: 7, username: "ann" } }), captured));

    const result = await client.signIn({ username: "ann", password: "pw", remember: false });

    expect(result.user.id).toBe(7);
    expect(captured.url).toBe("/api/session");
    expect(captured.init?.method).toBe("POST");
    expect(new Headers(captured.init?.headers).get("X-Velo")).toBe("1");
  });

  it("never puts a credential in the request URL", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, { user: { id: 1, username: "ann" } }), captured));

    await client.signIn({ username: "ann", password: "s3cr3t-canary", remember: false });

    expect(captured.url).not.toContain("s3cr3t-canary");
    expect(captured.url).toBe("/api/session");
  });

  it("rejects with an ApiError built from the §14.1 envelope", async () => {
    const captured: Captured = {};
    const body = { error: { code: "invalid_credentials", message: "Wrong username or password" } };
    const client = new HttpApiClient("", fakeFetch(jsonResponse(401, body), captured));

    await expect(client.signIn({ username: "ann", password: "x", remember: false })).rejects.toEqual({
      status: 401,
      code: "invalid_credentials",
      message: "Wrong username or password",
    } satisfies ApiError);
  });

  it("rejects with status 0 on a transport failure", async () => {
    const client = new HttpApiClient("", () => Promise.reject(new Error("offline")));

    await expect(client.signIn({ username: "ann", password: "x", remember: false })).rejects.toMatchObject({
      status: 0,
      code: "network",
    });
  });
});

describe("HttpApiClient.setSMTPCredentials", () => {
  it("PUTs the separate sending username and password", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(204, null), captured));

    await client.setSMTPCredentials("relay-user", "relay-pass");

    expect(captured.url).toBe("/api/smtp_credentials");
    expect(captured.init?.method).toBe("PUT");
    expect(JSON.parse(String(captured.init?.body))).toEqual({ username: "relay-user", password: "relay-pass" });
  });

  it("omits the password key to keep the saved one", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(204, null), captured));

    await client.setSMTPCredentials("relay-user", null);

    expect(captured.init?.method).toBe("PUT");
    expect(JSON.parse(String(captured.init?.body))).toEqual({ username: "relay-user" });
  });

  it("sends an empty password as-is, which drops the saved one", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(204, null), captured));

    await client.setSMTPCredentials("relay-user", "");

    expect(JSON.parse(String(captured.init?.body))).toEqual({ username: "relay-user", password: "" });
  });
});

describe("HttpApiClient.discover", () => {
  it("GETs the email in the query string and parses the answer", async () => {
    const captured: Captured = {};
    const body = { imap: { host: "imaps.example.com", port: 993, security: "tls" }, smtp: null };
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, body), captured));

    const result = await client.discover("ann@example.com");

    expect(result).toEqual(body);
    expect(captured.url).toBe("/api/discover?email=ann%40example.com");
    expect(captured.init?.method).toBe("GET");
  });
});

describe("HttpApiClient.readDraft", () => {
  it("sends the row's Message-ID, and no query without one", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, {}), captured));

    await client.readDraft(7, "a+b@example.test");
    expect(captured.url).toBe("/api/drafts/7?messageId=a%2Bb%40example.test");

    const bare: Captured = {};
    await new HttpApiClient("", fakeFetch(jsonResponse(200, {}), bare)).readDraft(7);
    expect(bare.url).toBe("/api/drafts/7");
  });
});

describe("HttpApiClient.session", () => {
  it("GETs /api/session and parses the user and settings", async () => {
    const captured: Captured = {};
    const body = {
      user: { id: 42, username: "ann@example.com" },
      settings: {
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
      },
      smtpCredentialsSet: false,
      smtpPasswordSet: false,
    };
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, body), captured));

    const result = await client.session();

    expect(result).toEqual(body);
    expect(captured.url).toBe("/api/session");
    expect(captured.init?.method).toBe("GET");
  });

  it("rejects with the §14.1 signed_out envelope", async () => {
    const captured: Captured = {};
    const body = { error: { code: "signed_out", message: "You're signed out." } };
    const client = new HttpApiClient("", fakeFetch(jsonResponse(401, body), captured));

    await expect(client.session()).rejects.toEqual({
      status: 401,
      code: "signed_out",
      message: "You're signed out.",
    } satisfies ApiError);
  });
});

describe("HttpApiClient.threads", () => {
  it("carries the search query as an encoded q parameter", async () => {
    const captured: Captured = {};
    const body = { total: 0, items: [], searching: true, query: "from:ann has:attachment" };
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, body), captured));

    const result = await client.threads({ view: "search", q: "from:ann has:attachment" });

    expect(result.searching).toBe(true);
    // URLSearchParams encodes the space as '+' and the colons as %3A; the server
    // decodes both back to the typed query.
    const params = new URLSearchParams({ view: "search", q: "from:ann has:attachment" });
    expect(captured.url).toBe(`/api/threads?${params.toString()}`);
  });

  it("omits q for a non-search view", async () => {
    const captured: Captured = {};
    const client = new HttpApiClient("", fakeFetch(jsonResponse(200, { total: 0, items: [] }), captured));

    await client.threads({ view: "inbox", page: 1 });

    expect(captured.url).toBe("/api/threads?view=inbox&page=1");
  });
});
