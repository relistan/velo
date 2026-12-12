import type {
  ApiClient,
  ApiError,
  DiscoverResponse,
  SignInRequest,
  SignInResponse,
} from "../app/api/types";

// FakeApi stands in for the real API client in the unit tier (TESTING.md §5.1,
// §5.2). It carries its *own* copy of the wire shapes and user-facing strings,
// written from SPEC.md — never generated from the golden files — so the golden
// contract test has something to catch when the server's shape drifts (plan
// §2.2).
//
// It records every request so a test can prove a credential appears in exactly
// one POST body and nowhere else, and it can hold a request open (the hold hook)
// so an in-flight submit cannot be doubled.

/** One recorded call, with the request it saw. */
export type RecordedCall =
  | { readonly kind: "signIn"; readonly request: SignInRequest }
  | { readonly kind: "discover"; readonly email: string };

// Literal strings the server sends, copied from SPEC.md §5.1 / §14.1 so a test
// asserting them is asserting the contract, not the fake's convenience.
export const fakeMessages = {
  wrongCredentials: "Wrong username or password",
  rateLimited: "Too many sign-in attempts. Please wait a few minutes and try again.",
  capabilities:
    "This server is missing features Velo needs to keep your mail safe (MOVE or UIDPLUS).",
  customServersDisabled: "This Velo does not allow custom mail servers.",
} as const;

/** The sign-in scenario a test scripts; the fake derives status and body from it. */
export type SignInScenario =
  | "success"
  | "wrong_credentials"
  | "rate_limited"
  | "capabilities"
  | "custom_servers_disabled";

/** A discovered endpoint held in the fake's domain table. */
export interface FakeDomainAnswer {
  readonly imap: { readonly host: string; readonly port: number; readonly security: "tls" | "starttls" } | null;
  readonly smtp: { readonly host: string; readonly port: number; readonly security: "tls" | "starttls" } | null;
}

/** The default user id the server assigns in the goldens. */
const goldenUserID = 42;

/** FakeApi is a scriptable, call-recording ApiClient. */
export class FakeApi implements ApiClient {
  readonly calls: RecordedCall[] = [];

  private scenario: SignInScenario = "success";
  private domains = new Map<string, FakeDomainAnswer>();

  /** A promise a test can await to know a request has been made and is held. */
  private holdGate: Promise<void> | null = null;
  private releaseHold: (() => void) | null = null;
  private heldCount = 0;

  /** onSignInScenario scripts the next sign-in outcome by name. */
  onSignInScenario(scenario: SignInScenario): this {
    this.scenario = scenario;
    return this;
  }

  /** onDiscover installs a domain's SRV answer (nulls for an unknown domain). */
  onDiscover(domain: string, answer: FakeDomainAnswer): this {
    this.domains.set(domain.toLowerCase(), answer);
    return this;
  }

  /** hold makes the next sign-in wait until release() is called. */
  hold(): this {
    this.holdGate = new Promise<void>((resolve) => {
      this.releaseHold = resolve;
    });
    return this;
  }

  /** release lets a held sign-in proceed. */
  release(): void {
    this.releaseHold?.();
    this.holdGate = null;
    this.releaseHold = null;
  }

  /** isHeld reports whether a request is currently waiting on the hold gate. */
  get isHeld(): boolean {
    return this.heldCount > 0;
  }

  /** signInCalls returns the recorded sign-in requests. */
  signInCalls(): SignInRequest[] {
    return this.calls
      .filter((c): c is { kind: "signIn"; request: SignInRequest } => c.kind === "signIn")
      .map((c) => c.request);
  }

  /** discoverCalls returns the recorded discover emails. */
  discoverCalls(): string[] {
    return this.calls
      .filter((c): c is { kind: "discover"; email: string } => c.kind === "discover")
      .map((c) => c.email);
  }

  async signIn(request: SignInRequest): Promise<SignInResponse> {
    this.calls.push({ kind: "signIn", request });

    if (this.holdGate !== null) {
      this.heldCount++;
      try {
        await this.holdGate;
      } finally {
        this.heldCount--;
      }
    }

    const error = this.signInError(request);
    if (error !== null) {
      throw error;
    }

    return { user: { id: goldenUserID, username: request.username } };
  }

  async discover(email: string): Promise<DiscoverResponse> {
    this.calls.push({ kind: "discover", email });

    const domain = email.slice(email.lastIndexOf("@") + 1).toLowerCase();
    const answer = this.domains.get(domain);

    return answer ?? { imap: null, smtp: null };
  }

  // signInError models the failure the scenario produces, using the fake's own
  // copy of the §14.1 codes and messages.
  private signInError(request: SignInRequest): ApiError | null {
    switch (this.scenario) {
      case "success":
        return null;
      case "wrong_credentials":
        return { status: 401, code: "invalid_credentials", message: fakeMessages.wrongCredentials };
      case "rate_limited":
        return { status: 429, code: "rate_limited", message: fakeMessages.rateLimited };
      case "capabilities":
        return { status: 502, code: "capabilities", message: fakeMessages.capabilities };
      case "custom_servers_disabled":
        return request.servers !== undefined && request.servers !== null
          ? { status: 400, code: "custom_servers_disabled", message: fakeMessages.customServersDisabled }
          : null;
    }
  }
}
