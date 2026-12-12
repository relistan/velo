import type {
  ApiClient,
  ApiError,
  DiscoverResponse,
  SignInRequest,
  SignInResponse,
} from "./types";

// The fetch shape the client needs, so a test can supply a fake without touching
// the global (TESTING.md §10 replaces fetch with a failing stub in every test).
export type FetchFn = (input: string, init?: RequestInit) => Promise<Response>;

// The real API client (plan §2.2): the one file allowed to call fetch, guarded
// by the ESLint override in eslint.config.js. It sends the X-Velo header on
// POST (client half of §5.3), never puts a credential in a URL, and rejects with
// an ApiError built from the §14.1 envelope.
export class HttpApiClient implements ApiClient {
  private readonly baseUrl: string;
  private readonly fetchFn: FetchFn;

  constructor(baseUrl = "", fetchFn: FetchFn = (input, init) => fetch(input, init)) {
    this.baseUrl = baseUrl;
    this.fetchFn = fetchFn;
  }

  async signIn(req: SignInRequest): Promise<SignInResponse> {
    const response = await this.request("/api/session", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(req),
    });

    return (await this.readBody(response)) as SignInResponse;
  }

  async discover(email: string): Promise<DiscoverResponse> {
    // The email goes in the query string (it is not a credential); the request
    // is a plain GET, so no X-Velo header is needed.
    const path = `/api/discover?email=${encodeURIComponent(email)}`;
    const response = await this.request(path, { method: "GET" });

    return (await this.readBody(response)) as DiscoverResponse;
  }

  private async request(path: string, init: RequestInit): Promise<Response> {
    try {
      return await this.fetchFn(this.baseUrl + path, { credentials: "same-origin", ...init });
    } catch {
      // A transport failure (offline, DNS, aborted) has no server envelope; the
      // caller shows the one client-invented "can't reach Velo" message. status 0
      // marks "no response". It carries no detail, so a credential cannot leak.
      throw { status: 0, code: "network", message: "" } satisfies ApiError;
    }
  }

  private async readBody(response: Response): Promise<unknown> {
    const text = await response.text();
    const body: unknown = text === "" ? null : JSON.parse(text);

    if (!response.ok) {
      const envelope = body as { error?: { code?: string; message?: string } } | null;
      throw {
        status: response.status,
        code: envelope?.error?.code ?? "unknown",
        message: envelope?.error?.message ?? "",
      } satisfies ApiError;
    }

    return body;
  }
}
