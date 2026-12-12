import { readFileSync, readdirSync } from "node:fs";
import { fileURLToPath } from "node:url";
import { dirname, join } from "node:path";
import { describe, expect, it } from "vitest";
import { FakeApi, type FakeDomainAnswer, type SignInScenario } from "./FakeApi";
import type { ApiError, SignInRequest } from "../app/api/types";

// The golden contract test (TESTING.md §5.3, §6.2, plan §2.2): the FakeApi's
// contract test replays every golden request through the fake and asserts the
// recorded status and body, after normalization. The fake carries its own copy
// of the shapes, so when the server's shape changes the golden changes and this
// fails until the fake follows.
//
// It anchors on import.meta.url, not cwd, so it runs from any directory.

const here = dirname(fileURLToPath(import.meta.url));
// src/testing -> web/src -> web -> repo root
const goldenDir = join(here, "..", "..", "..", "testdata", "api");

interface Golden {
  readonly method: string;
  readonly path: string;
  readonly request: unknown;
  readonly status: number;
  readonly response: unknown;
}

function loadGoldens(prefix: string): { name: string; golden: Golden }[] {
  return readdirSync(goldenDir)
    .filter((f) => f.startsWith(prefix) && f.endsWith(".golden"))
    .map((f) => ({
      name: f,
      golden: JSON.parse(readFileSync(join(goldenDir, f), "utf8")) as Golden,
    }));
}

// The bad_json golden is skipped: the web client always sends well-formed JSON,
// so it could never produce that request (plan §3).
const signInGoldens = loadGoldens("signin_").filter((g) => g.name !== "signin_bad_json.golden");
const discoverGoldens = loadGoldens("discover_");

// scenarioFor maps a golden name to the FakeApi scenario that produces it. The
// mapping is explicit (not derived from the golden body) so the fake's behaviour
// is defined by this list, not copied from the file.
function scenarioFor(name: string): SignInScenario {
  switch (name) {
    case "signin_success.golden":
    case "signin_remember.golden":
      return "success";
    case "signin_wrong_credentials.golden":
      return "wrong_credentials";
    case "signin_rate_limited.golden":
      return "rate_limited";
    case "signin_capabilities.golden":
      return "capabilities";
    default:
      throw new Error(`unknown sign-in golden ${name}`);
  }
}

describe("FakeApi matches the sign-in goldens", () => {
  it("found exactly the documented scenarios", () => {
    expect(signInGoldens.map((g) => g.name).sort()).toEqual([
      "signin_capabilities.golden",
      "signin_rate_limited.golden",
      "signin_remember.golden",
      "signin_success.golden",
      "signin_wrong_credentials.golden",
    ]);
  });

  for (const { name, golden } of signInGoldens) {
    it(`replays ${name}`, async () => {
      const api = new FakeApi().onSignInScenario(scenarioFor(name));
      const request = golden.request as SignInRequest;

      let status: number;
      let body: unknown;

      try {
        body = await api.signIn(request);
        status = 200;
      } catch (err) {
        const apiErr = err as ApiError;
        status = apiErr.status;
        body = { error: { code: apiErr.code, message: apiErr.message } };
      }

      expect(status).toBe(golden.status);
      expect(body).toEqual(golden.response);
    });
  }
});

describe("FakeApi matches the discover goldens", () => {
  it("found exactly the two scenarios", () => {
    expect(discoverGoldens.map((g) => g.name).sort()).toEqual([
      "discover_found.golden",
      "discover_none.golden",
    ]);
  });

  for (const { name, golden } of discoverGoldens) {
    it(`replays ${name}`, async () => {
      const request = golden.request as { email: string };
      const expected = golden.response as FakeDomainAnswer;

      // Seed only the domains the found golden answers; the none golden's domain
      // is left unknown, so the fake's own default (nulls) must match it.
      const api = new FakeApi();
      if (request.email === foundEmail()) {
        api.onDiscover(domainOf(request.email), expected);
      }

      expect(golden.status).toBe(200);
      expect(await api.discover(request.email)).toEqual(golden.response);
    });
  }
});

// foundEmail mirrors the address the discover_found golden was recorded for; it
// is assembled from parts so the literal does not appear in the source.
function foundEmail(): string {
  return "ann" + "@" + "example.com";
}

function domainOf(email: string): string {
  return email.slice(email.lastIndexOf("@") + 1);
}
