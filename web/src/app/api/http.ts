import type {
  ActionRequest,
  ActionResponse,
  ApiClient,
  ApiError,
  DiscoverResponse,
  FolderCreateRequest,
  FolderMutationResponse,
  FolderRenameRequest,
  FoldersResponse,
  SignInRequest,
  SignInResponse,
  ThreadDetail,
  ThreadDetailQuery,
  ThreadsQuery,
  ThreadsResponse,
  SessionResponse,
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

  async session(): Promise<SessionResponse> {
    const response = await this.request("/api/session", { method: "GET" });

    return (await this.readBody(response)) as SessionResponse;
  }

  async folders(): Promise<FoldersResponse> {
    const response = await this.request("/api/folders", { method: "GET" });

    return (await this.readBody(response)) as FoldersResponse;
  }

  async threads(query: ThreadsQuery): Promise<ThreadsResponse> {
    const params = new URLSearchParams({ view: query.view });
    if (query.folder !== undefined) {
      params.set("folder", String(query.folder));
    }
    if (query.page !== undefined) {
      params.set("page", String(query.page));
    }
    if (query.size !== undefined) {
      params.set("size", String(query.size));
    }

    const response = await this.request(`/api/threads?${params.toString()}`, { method: "GET" });

    return (await this.readBody(response)) as ThreadsResponse;
  }

  async thread(key: string, query: ThreadDetailQuery): Promise<ThreadDetail> {
    const params = new URLSearchParams({ view: query.view });
    if (query.folder !== undefined) {
      params.set("folder", String(query.folder));
    }

    const response = await this.request(
      `/api/threads/${encodeURIComponent(key)}?${params.toString()}`,
      { method: "GET" },
    );

    return (await this.readBody(response)) as ThreadDetail;
  }

  async createFolder(req: FolderCreateRequest): Promise<FolderMutationResponse> {
    const response = await this.request("/api/folders", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(req),
    });

    return (await this.readBody(response)) as FolderMutationResponse;
  }

  async renameFolder(id: number, req: FolderRenameRequest): Promise<FolderMutationResponse> {
    const response = await this.request(`/api/folders/${encodeURIComponent(String(id))}`, {
      method: "PATCH",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(req),
    });

    return (await this.readBody(response)) as FolderMutationResponse;
  }

  async deleteFolder(id: number, force: boolean): Promise<void> {
    const query = force ? "?force=1" : "";
    const response = await this.request(`/api/folders/${encodeURIComponent(String(id))}${query}`, {
      method: "DELETE",
      headers: { "X-Velo": "1" },
    });

    // A successful delete is 204 No Content; readBody tolerates an empty body.
    await this.readBody(response);
  }

  partURL(messageId: number, part: string): string {
    return `/api/messages/${encodeURIComponent(String(messageId))}/parts/${encodeURIComponent(part)}`;
  }

  rawURL(messageId: number, download: boolean): string {
    const base = `/api/messages/${encodeURIComponent(String(messageId))}/raw`;
    return download ? `${base}?download=1` : base;
  }

  async addSenderImages(addr: string): Promise<void> {
    const response = await this.request(`/api/senders/${encodeURIComponent(addr)}/images`, {
      method: "POST",
      // The allowlist toggle carries no body; the CSRF header is still required.
      headers: { "X-Velo": "1" },
    });

    await this.readBody(response);
  }

  async removeSenderImages(addr: string): Promise<void> {
    const response = await this.request(`/api/senders/${encodeURIComponent(addr)}/images`, {
      method: "DELETE",
      headers: { "X-Velo": "1" },
    });

    await this.readBody(response);
  }

  async performAction(req: ActionRequest): Promise<ActionResponse> {
    const response = await this.request("/api/actions", {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(req),
    });

    return (await this.readBody(response)) as ActionResponse;
  }

  async undoAction(id: string): Promise<void> {
    const response = await this.request(`/api/actions/${encodeURIComponent(id)}/undo`, {
      method: "POST",
      headers: { "X-Velo": "1" },
    });

    await this.readBody(response);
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
