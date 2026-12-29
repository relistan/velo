import type {
  CacheStatus,
  ActionRequest,
  ActionResponse,
  ApiClient,
  ApiError,
  ContactsResponse,
  DiscoverResponse,
  DraftIdentity,
  DraftSaveRequest,
  DraftSaveResponse,
  ParsedDraft,
  FolderCreateRequest,
  FolderMutationResponse,
  FolderRenameRequest,
  FoldersResponse,
  SendResponse,
  SettingsPatch,
  SettingsSummary,
  SendUndoResponse,
  SignInRequest,
  SignInResponse,
  ThreadDetail,
  ThreadDetailQuery,
  ThreadsQuery,
  ThreadsResponse,
  SessionResponse,
  UploadResponse,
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
    if (query.q !== undefined) {
      // URLSearchParams percent-encodes the Gmail syntax (: " ( ) space), so a
      // query never breaks the request line (030).
      params.set("q", query.q);
    }

    const response = await this.request(`/api/threads?${params.toString()}`, { method: "GET" });

    return (await this.readBody(response)) as ThreadsResponse;
  }

  async thread(key: string, query: ThreadDetailQuery): Promise<ThreadDetail> {
    const params = new URLSearchParams({ view: query.view });
    if (query.folder !== undefined) {
      params.set("folder", String(query.folder));
    }

    if (query.prefetch === true) {
      params.set("prefetch", "1");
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

  async messageHTML(messageId: number): Promise<string> {
    // The body endpoint returns the frame document with a stable marker on the
    // body; return its inner HTML (the sanitized fragment) for quoting.
    const response = await this.request(this.partURLBase(messageId), { method: "GET" });
    const text = await response.text();

    if (!response.ok) {
      return "";
    }

    const doc = new DOMParser().parseFromString(text, "text/html");
    const body = doc.body;

    return body === null ? "" : body.innerHTML;
  }

  /** partURLBase is the message-html endpoint path (kept off partURL's call log). */
  private partURLBase(messageId: number): string {
    return `/api/messages/${encodeURIComponent(String(messageId))}/html`;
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

  async contacts(q: string): Promise<ContactsResponse> {
    const response = await this.request(`/api/contacts?q=${encodeURIComponent(q)}`, { method: "GET" });

    return (await this.readBody(response)) as ContactsResponse;
  }

  async saveDraft(key: string, req: DraftSaveRequest): Promise<DraftSaveResponse> {
    const response = await this.request(`/api/drafts/${encodeURIComponent(key)}`, {
      method: "PUT",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(req),
    });

    return (await this.readBody(response)) as DraftSaveResponse;
  }

  async sendDraft(key: string, req: DraftSaveRequest): Promise<SendResponse> {
    const response = await this.request(`/api/drafts/${encodeURIComponent(key)}/send`, {
      method: "POST",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(req),
    });

    return (await this.readBody(response)) as SendResponse;
  }

  async undoSend(id: string): Promise<SendUndoResponse> {
    const response = await this.request(`/api/sends/${encodeURIComponent(id)}/undo`, {
      method: "POST",
      headers: { "X-Velo": "1" },
    });

    return (await this.readBody(response)) as SendUndoResponse;
  }

  async deleteDraft(key: string, identity: DraftIdentity): Promise<void> {
    const response = await this.request(`/api/drafts/${encodeURIComponent(key)}`, {
      method: "DELETE",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(identity),
    });

    // A successful discard is 204 No Content; readBody tolerates an empty body.
    await this.readBody(response);
  }

  async readDraft(id: number, messageId?: string): Promise<ParsedDraft> {
    const query = messageId === undefined ? "" : `?messageId=${encodeURIComponent(messageId)}`;
    const response = await this.request(`/api/drafts/${encodeURIComponent(String(id))}${query}`, { method: "GET" });

    return (await this.readBody(response)) as ParsedDraft;
  }

  async upload(file: File): Promise<UploadResponse> {
    const form = new FormData();
    form.append("file", file);

    // The browser sets the multipart Content-Type (with its boundary); only the
    // CSRF header is added here.
    const response = await this.request("/api/uploads", {
      method: "POST",
      headers: { "X-Velo": "1" },
      body: form,
    });

    return (await this.readBody(response)) as UploadResponse;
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

  async settings(): Promise<SettingsSummary> {
    const response = await this.request("/api/settings", { method: "GET" });

    return (await this.readBody(response)) as SettingsSummary;
  }

  async patchSettings(patch: SettingsPatch): Promise<SettingsSummary> {
    const response = await this.request("/api/settings", {
      method: "PATCH",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      body: JSON.stringify(patch),
    });

    return (await this.readBody(response)) as SettingsSummary;
  }

  async signOut(others: boolean): Promise<void> {
    const path = others ? "/api/session?others=1" : "/api/session";
    const response = await this.request(path, { method: "DELETE", headers: { "X-Velo": "1" } });

    await this.readBody(response);
  }

  async cacheStatus(): Promise<CacheStatus> {
    const response = await this.request("/api/cache", { method: "GET" });

    return (await this.readBody(response)) as CacheStatus;
  }

  async clearCache(): Promise<void> {
    const response = await this.request("/api/cache", { method: "DELETE", headers: { "X-Velo": "1" } });

    await this.readBody(response);
  }

  async setSMTPCredentials(username: string, password: string | null): Promise<void> {
    const response = await this.request("/api/smtp_credentials", {
      method: "PUT",
      headers: { "Content-Type": "application/json", "X-Velo": "1" },
      // An omitted password keeps the one the server holds (velo-bf4).
      body: JSON.stringify(password === null ? { username } : { username, password }),
    });

    await this.readBody(response);
  }

  async clearSMTPCredentials(): Promise<void> {
    const response = await this.request("/api/smtp_credentials", {
      method: "DELETE",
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
