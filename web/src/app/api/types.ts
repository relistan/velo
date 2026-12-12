// The API seam (plan §2.2): one narrow interface mirrored by the HTTP client and
// the test FakeApi. The rest of the app sees only ApiClient, injected through
// AppContext, so tests never monkey-patch globals (TESTING.md §4.5).

/** One user-supplied mail server (SPEC.md §5.1). */
export interface ServerEndpoint {
  readonly host: string;
  readonly port: number;
  /** Only "tls" or "starttls": never "none" (SPEC.md §4). */
  readonly security: "tls" | "starttls";
}

/** The optional custom-servers block of the sign-in body. */
export interface SignInServers {
  readonly imap?: ServerEndpoint;
  readonly smtp?: ServerEndpoint;
}

/** The POST /api/session body (SPEC.md §5.1). */
export interface SignInRequest {
  readonly username: string;
  readonly password: string;
  readonly remember: boolean;
  readonly smtp_password?: string;
  readonly servers?: SignInServers;
}

/** The signed-in user summary the server returns. */
export interface UserSummary {
  readonly id: number;
  readonly username: string;
}

/** A successful sign-in response. */
export interface SignInResponse {
  readonly user: UserSummary;
}

/** One resolved server from GET /api/discover (SPEC.md §14.2). */
export interface DiscoveredEndpoint {
  readonly host: string;
  readonly port: number;
  readonly security: "tls" | "starttls";
}

/** The GET /api/discover answer: either endpoint may be null. */
export interface DiscoverResponse {
  readonly imap: DiscoveredEndpoint | null;
  readonly smtp: DiscoveredEndpoint | null;
}

/** A parsed §14.1 error envelope. */
export interface ApiError {
  readonly status: number;
  readonly code: string;
  readonly message: string;
}

/** The one interface the rest of the app depends on. */
export interface ApiClient {
  signIn(req: SignInRequest): Promise<SignInResponse>;
  discover(email: string): Promise<DiscoverResponse>;
}
