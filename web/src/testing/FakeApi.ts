import type {
  CacheStatus,
  ActionRequest,
  ActionResponse,
  ApiClient,
  ApiError,
  Contact,
  ContactsResponse,
  DiscoverResponse,
  DraftIdentity,
  DraftSaveRequest,
  DraftSaveResponse,
  ParsedDraft,
  FolderCreateRequest,
  FolderMutationResponse,
  FolderRenameRequest,
  FolderSummary,
  FoldersResponse,
  SessionResponse,
  SignInRequest,
  SignInResponse,
  SendResponse,
  SendUndoResponse,
  SettingsPatch,
  SettingsSummary,
  ThreadDetail,
  ThreadDetailQuery,
  ThreadsQuery,
  ThreadsResponse,
  UploadResponse,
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
  | { readonly kind: "session" }
  | { readonly kind: "discover"; readonly email: string }
  | { readonly kind: "folders" }
  | { readonly kind: "threads"; readonly query: ThreadsQuery }
  | { readonly kind: "thread"; readonly key: string; readonly query: ThreadDetailQuery }
  | { readonly kind: "createFolder"; readonly request: FolderCreateRequest }
  | { readonly kind: "renameFolder"; readonly id: number; readonly request: FolderRenameRequest }
  | { readonly kind: "deleteFolder"; readonly id: number; readonly force: boolean }
  | { readonly kind: "addSenderImages"; readonly addr: string }
  | { readonly kind: "removeSenderImages"; readonly addr: string }
  | { readonly kind: "partURL"; readonly messageId: number; readonly part: string }
  | { readonly kind: "messageHTML"; readonly messageId: number }
  | { readonly kind: "rawURL"; readonly messageId: number; readonly download: boolean }
  | { readonly kind: "performAction"; readonly request: ActionRequest }
  | { readonly kind: "undoAction"; readonly id: string }
  | { readonly kind: "contacts"; readonly q: string }
  | { readonly kind: "saveDraft"; readonly key: string; readonly request: DraftSaveRequest }
  | { readonly kind: "sendDraft"; readonly key: string; readonly request: DraftSaveRequest }
  | { readonly kind: "undoSend"; readonly id: string }
  | { readonly kind: "deleteDraft"; readonly key: string; readonly identity: DraftIdentity }
  | { readonly kind: "readDraft"; readonly id: number; readonly messageId?: string }
  | { readonly kind: "upload"; readonly name: string }
  | { readonly kind: "settings" }
  | { readonly kind: "patchSettings"; readonly patch: SettingsPatch }
  | { readonly kind: "signOut"; readonly others: boolean }
  | { readonly kind: "cacheStatus" }
  | { readonly kind: "clearCache" }
  | { readonly kind: "setSMTPCredentials"; readonly username: string; readonly password: string | null }
  | { readonly kind: "clearSMTPCredentials" };

// Literal strings the server sends, copied from SPEC.md §5.1 / §14.1 so a test
// asserting them is asserting the contract, not the fake's convenience.
export const fakeMessages = {
  wrongCredentials: "Wrong username or password",
  rateLimited: "Too many sign-in attempts. Please wait a few minutes and try again.",
  capabilities:
    "This server is missing features Vélo needs to keep your mail safe (MOVE or UIDPLUS).",
  customServersDisabled: "This Vélo does not allow custom mail servers.",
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

/** goldenUsername is the mail login the session golden carries. */
const goldenUsername = "[REDACTED_EMAIL]";

/** defaultSession mirrors the server's session.golden shape and values. */
const defaultSession: SessionResponse = {
  user: { id: goldenUserID, username: goldenUsername },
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
  smtpRoaming: false,
};

/** FakeApi is a scriptable, call-recording ApiClient. */
export class FakeApi implements ApiClient {
  readonly calls: RecordedCall[] = [];

  private scenario: SignInScenario = "success";
  private domains = new Map<string, FakeDomainAnswer>();

  /** The scripted session answer (default: the golden shape). */
  private sessionData: SessionResponse = defaultSession;
  /** The next session failure (null: succeed). */
  private sessionError: ApiError | null = null;

  /** The scripted settings answer, initialized from the default session (031). */
  private settingsData: SettingsSummary = defaultSession.settings;
  private cacheStatusAnswers: (CacheStatus | ApiError)[] = [];
  /** The next PATCH /api/settings failure (null: succeed) (031). */
  private settingsError: ApiError | null = null;

  /** The scripted folders answer (default: empty list). */
  private folderData: FoldersResponse = { folders: [], delim: "/" };
  /** The scripted threads answer keyed by view and folder. */
  private threadData = new Map<string, ThreadsResponse>();
  /** The scripted detail answer keyed by thread key. */
  private detailData = new Map<string, ThreadDetail>();
  /** The next detail failure (null: succeed). */
  private detailError: ApiError | null = null;
  /** A gate holding thread-detail reads open until releaseThreadDetail (velo-3xm). */
  private detailGate: Promise<void> | null = null;
  private releaseDetailGate: (() => void) | null = null;
  /** The next folder-mutation failure (null: succeed). */
  private folderError: ApiError | null = null;
  /** The next action failure (null: succeed); undo uses the same hook. */
  private actionError: ApiError | null = null;
  /** An optional gate that holds performAction calls for concurrency tests. */
  private actionGate: Promise<void> | null = null;
  private releaseActionGate: (() => void) | null = null;
  private actionHoldCount = 0;
  /** The scripted action reply; defaults to a fixed undoable id. */
  private actionReply: ActionResponse = { action_id: "action-1", undoable: true };

  /** The scripted contacts table (a simple prefix filter reproduces the server). */
  private contactData: Contact[] = [];
  /** The next contacts failure (null: succeed). */
  private contactsError: ApiError | null = null;
  /** The next draft-save failure (null: succeed). */
  private draftSaveError: ApiError | null = null;
  /** The next send failure (null: succeed). */
  private sendError: ApiError | null = null;
  /** The next undo-send failure (null: succeed). */
  private undoSendError: ApiError | null = null;
  /** Scripted draft-save reply flags, consumed one per save (027). */
  private draftSaveReplies: { omittedAttachments: boolean; duplicate: boolean }[] = [];
  /** The next discard failure (null: succeed). */
  private deleteDraftError: ApiError | null = null;
  /** An optional gate that holds deleteDraft calls for optimistic-discard tests. */
  private deleteDraftGate: Promise<void> | null = null;
  private releaseDeleteDraftGate: (() => void) | null = null;
  /** An optional gate that holds saveDraft calls in flight (velo-zo7). */
  private saveDraftGate: Promise<void> | null = null;
  private releaseSaveDraftGate: (() => void) | null = null;
  /** The scripted parsed-draft answer keyed by message row id (024). */
  private parsedDraftData = new Map<number, ParsedDraft>();
  /** The next upload failure (null: succeed). */
  private uploadError: ApiError | null = null;
  /** A counter so successive saves/sends get distinct identities. */
  private draftSeq = 0;
  /** A counter so successive sends get distinct ids, as the server mints one. */
  private sendSeq = 0;
  /**
   * sendCopies maps a send id to the draft copy the send appended, so undo
   * returns the identity the server's send job minted (027 B3, mirroring the
   * real worker) and a test can script a `send{failed}` event carrying it.
   */
  private sendCopies = new Map<string, SendUndoResponse>();
  /** Scripted body fragments keyed by message id (026 quoting). */
  private messageHTMLData = new Map<number, string>();
  private messageHTMLGate: Promise<void> | null = null;
  private releaseMessageHTMLGate: (() => void) | null = null;
  private messageHTMLError: ApiError | null = null;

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

  /** onSession scripts the GET /api/session answer. */
  onSession(answer: SessionResponse): this {
    this.sessionData = answer;
    this.settingsData = answer.settings;
    return this;
  }

  /** onSessionError scripts the next GET /api/session failure (401/503). */
  onSessionError(error: ApiError | null): this {
    this.sessionError = error;
    return this;
  }

  /** sessionCalls returns how many times GET /api/session was requested. */
  sessionCalls(): number {
    return this.calls.filter((c) => c.kind === "session").length;
  }

  async session(): Promise<SessionResponse> {
    this.calls.push({ kind: "session" });

    if (this.sessionError !== null) {
      throw this.sessionError;
    }

    return this.sessionData;
  }

  async discover(email: string): Promise<DiscoverResponse> {
    this.calls.push({ kind: "discover", email });

    const domain = email.slice(email.lastIndexOf("@") + 1).toLowerCase();
    const answer = this.domains.get(domain);

    return answer ?? { imap: null, smtp: null };
  }

  /** onFolders scripts the GET /api/folders answer. */
  onFolders(answer: FoldersResponse): this {
    this.folderData = answer;
    return this;
  }

  /**
   * onThreads scripts the GET /api/threads answer for a view. A search view is
   * keyed by its query, so `search:<q>` seeds one query's answer (030).
   */
  onThreads(view: string, answer: ThreadsResponse): this {
    this.threadData.set(view, answer);
    return this;
  }

  /** onThreadDetail scripts the GET /api/threads/{key} answer for a key. */
  onThreadDetail(key: string, answer: ThreadDetail): this {
    this.detailData.set(key, answer);
    return this;
  }

  /** onThreadDetailError scripts the next detail failure (404/503). */
  onThreadDetailError(error: ApiError | null): this {
    this.detailError = error;
    return this;
  }

  /**
   * holdThreadDetail makes every following detail read wait until
   * releaseThreadDetail, so a test can show the loading state while the server
   * is "working" and then let the answer land.
   */
  holdThreadDetail(): this {
    this.detailGate = new Promise<void>((resolve) => {
      this.releaseDetailGate = resolve;
    });
    return this;
  }

  /** releaseThreadDetail lets every held detail read proceed. */
  releaseThreadDetail(): void {
    this.releaseDetailGate?.();
    this.detailGate = null;
    this.releaseDetailGate = null;
  }

  /** threadCalls returns the recorded detail requests. */
  threadCalls(): { key: string; query: ThreadDetailQuery }[] {
    return this.calls
      .filter((c): c is { kind: "thread"; key: string; query: ThreadDetailQuery } => c.kind === "thread")
      .map((c) => ({ key: c.key, query: c.query }));
  }

  /** readDraftCalls returns the cache row ids a draft parse-back requested (037). */
  readDraftCalls(): number[] {
    return this.calls
      .filter((c): c is { kind: "readDraft"; id: number } => c.kind === "readDraft")
      .map((c) => c.id);
  }

  /** onFolderError scripts the next folder-mutation failure. */
  onFolderError(error: ApiError | null): this {
    this.folderError = error;
    return this;
  }

  async folders(): Promise<FoldersResponse> {
    this.calls.push({ kind: "folders" });
    return this.folderData;
  }

  async threads(query: ThreadsQuery): Promise<ThreadsResponse> {
    this.calls.push({ kind: "threads", query });

    // A folder view is keyed by id and a search by its query; the rest by view.
    // The search key mirrors the server's `query` echo so two searches never
    // share an answer (030 plan §4).
    const key =
      query.view === "folder"
        ? `folder:${query.folder ?? ""}`
        : query.view === "search"
          ? `search:${query.q ?? ""}`
          : query.view;

    return this.threadData.get(key) ?? { total: 0, items: [] };
  }

  async thread(key: string, query: ThreadDetailQuery): Promise<ThreadDetail> {
    this.calls.push({ kind: "thread", key, query });

    if (this.detailGate !== null) {
      await this.detailGate;
    }

    // A prefetch read (034) is non-mutating on the server; the fake only records
    // the flag on the call and answers from the same scripted detail.
    if (this.detailError !== null) {
      throw this.detailError;
    }

    const found = this.detailData.get(key);
    if (found === undefined) {
      throw { status: 404, code: "not_found", message: "That conversation does not exist." } satisfies ApiError;
    }

    return found;
  }

  async createFolder(request: FolderCreateRequest): Promise<FolderMutationResponse> {
    this.calls.push({ kind: "createFolder", request });

    if (this.folderError !== null) {
      const error = this.folderError;
      this.folderError = null;
      throw error;
    }

    return { folder: this.mutatedFolder(request.name) };
  }

  async renameFolder(id: number, request: FolderRenameRequest): Promise<FolderMutationResponse> {
    this.calls.push({ kind: "renameFolder", id, request });

    if (this.folderError !== null) {
      const error = this.folderError;
      this.folderError = null;
      throw error;
    }

    return { folder: this.mutatedFolder(request.name) };
  }

  async deleteFolder(id: number, force: boolean): Promise<void> {
    this.calls.push({ kind: "deleteFolder", id, force });

    if (this.folderError !== null) {
      const error = this.folderError;
      this.folderError = null;
      throw error;
    }
  }

  async addSenderImages(addr: string): Promise<void> {
    this.calls.push({ kind: "addSenderImages", addr });
  }

  async removeSenderImages(addr: string): Promise<void> {
    this.calls.push({ kind: "removeSenderImages", addr });
  }

  partURL(messageId: number, part: string): string {
    this.calls.push({ kind: "partURL", messageId, part });
    return `/api/messages/${encodeURIComponent(String(messageId))}/parts/${encodeURIComponent(part)}`;
  }

  rawURL(messageId: number, download: boolean): string {
    this.calls.push({ kind: "rawURL", messageId, download });
    const base = `/api/messages/${encodeURIComponent(String(messageId))}/raw`;
    return download ? `${base}?download=1` : base;
  }

  /** onMessageHTML scripts the sanitized body fragment returned for an id. */
  onMessageHTML(messageId: number, html: string): this {
    this.messageHTMLData.set(messageId, html);
    return this;
  }

  /** holdMessageHTML keeps quote fetches open until releaseMessageHTML. */
  holdMessageHTML(): this {
    this.messageHTMLGate = new Promise<void>((resolve) => {
      this.releaseMessageHTMLGate = resolve;
    });
    return this;
  }

  releaseMessageHTML(): void {
    this.releaseMessageHTMLGate?.();
  }

  /** onMessageHTMLError scripts the quote fetch to fail. */
  onMessageHTMLError(error: ApiError | null): this {
    this.messageHTMLError = error;
    return this;
  }

  async messageHTML(messageId: number): Promise<string> {
    this.calls.push({ kind: "messageHTML", messageId });
    await this.messageHTMLGate;
    if (this.messageHTMLError !== null) {
      throw this.messageHTMLError;
    }

    return this.messageHTMLData.get(messageId) ?? "";
  }

  /** onActionReply scripts the action reply (id and undoability). */
  onActionReply(reply: ActionResponse): this {
    this.actionReply = reply;
    return this;
  }

  /** onActionError scripts the next action/undo failure. */
  onActionError(error: ApiError | null): this {
    this.actionError = error;
    return this;
  }

  /** holdActions makes every following performAction wait for releaseActions. */
  holdActions(): this {
    this.actionGate = new Promise<void>((resolve) => {
      this.releaseActionGate = resolve;
    });
    return this;
  }

  /** releaseActions releases every performAction held by holdActions. */
  releaseActions(): void {
    this.releaseActionGate?.();
    this.actionGate = null;
    this.releaseActionGate = null;
  }

  /** heldActionCount is how many performAction calls wait on the gate. */
  get heldActionCount(): number {
    return this.actionHoldCount;
  }

  async performAction(request: ActionRequest): Promise<ActionResponse> {
    this.calls.push({ kind: "performAction", request });

    if (this.actionGate !== null) {
      this.actionHoldCount++;
      try {
        await this.actionGate;
      } finally {
        this.actionHoldCount--;
      }
    }

    if (this.actionError !== null) {
      throw this.actionError;
    }

    return this.actionReply;
  }

  async undoAction(id: string): Promise<void> {
    this.calls.push({ kind: "undoAction", id });

    if (this.actionError !== null) {
      throw this.actionError;
    }
  }

  /** actionCalls returns the recorded action requests. */
  actionCalls(): ActionRequest[] {
    return this.calls
      .filter((c): c is { kind: "performAction"; request: ActionRequest } => c.kind === "performAction")
      .map((c) => c.request);
  }

  /** undoCalls returns the recorded undo ids. */
  undoCalls(): string[] {
    return this.calls.filter((c): c is { kind: "undoAction"; id: string } => c.kind === "undoAction").map((c) => c.id);
  }

  /** onContacts scripts the contacts table (a prefix filter picks matches). */
  onContacts(contacts: Contact[]): this {
    this.contactData = contacts;
    return this;
  }

  /** onContactsError scripts the next contacts failure (401/503). */
  onContactsError(error: ApiError | null): this {
    this.contactsError = error;
    return this;
  }

  /** onDraftSaveError scripts the next save failure (413/502/…). */
  onDraftSaveError(error: ApiError | null): this {
    this.draftSaveError = error;
    return this;
  }

  /** onSendError scripts the next send failure (502 refusal). */
  onSendError(error: ApiError | null): this {
    this.sendError = error;
    return this;
  }

  /** onUndoSendError scripts the next undo-send failure (404 after the deadline). */
  onUndoSendError(error: ApiError | null): this {
    this.undoSendError = error;
    return this;
  }

  /**
   * onDraftSaveReply scripts one draft-save reply's flags; calls are consumed in
   * order, so a test can make an autosave omit attachments then a full save
   * clear them (027, plan-review note 6).
   */
  onDraftSaveReply(reply: { omittedAttachments?: boolean; duplicate?: boolean }): this {
    this.draftSaveReplies.push({
      omittedAttachments: reply.omittedAttachments ?? false,
      duplicate: reply.duplicate ?? false,
    });
    return this;
  }

  /** onDeleteDraftError scripts the next discard failure. */
  onDeleteDraftError(error: ApiError | null): this {
    this.deleteDraftError = error;
    return this;
  }

  /** holdDeleteDrafts makes every following deleteDraft wait for releaseDeleteDrafts. */
  holdDeleteDrafts(): this {
    this.deleteDraftGate = new Promise<void>((resolve) => {
      this.releaseDeleteDraftGate = resolve;
    });
    return this;
  }

  /** releaseDeleteDrafts releases every deleteDraft held by holdDeleteDrafts. */
  releaseDeleteDrafts(): void {
    this.releaseDeleteDraftGate?.();
    this.deleteDraftGate = null;
    this.releaseDeleteDraftGate = null;
  }

  /**
   * holdSaveDrafts makes every following saveDraft wait, in flight, for
   * releaseSaveDrafts. The request is recorded at once; the identity (and any
   * scripted failure) is produced only on release (velo-zo7).
   */
  holdSaveDrafts(): this {
    this.saveDraftGate = new Promise<void>((resolve) => {
      this.releaseSaveDraftGate = resolve;
    });
    return this;
  }

  /** releaseSaveDrafts releases every saveDraft held by holdSaveDrafts. */
  releaseSaveDrafts(): void {
    this.releaseSaveDraftGate?.();
    this.saveDraftGate = null;
    this.releaseSaveDraftGate = null;
  }

  /** onParsedDraft scripts GET /api/drafts/{id}: compose state and its copy. */
  onParsedDraft(id: number, parsed: ParsedDraft): this {
    this.parsedDraftData.set(id, parsed);
    return this;
  }

  /** onUploadError scripts the next upload failure (413/503). */
  onUploadError(error: ApiError | null): this {
    this.uploadError = error;
    return this;
  }

  /** contactCalls returns the recorded query strings. */
  contactCalls(): string[] {
    return this.calls.filter((c): c is { kind: "contacts"; q: string } => c.kind === "contacts").map((c) => c.q);
  }

  /** saveDraftCalls returns the recorded draft saves. */
  saveDraftCalls(): { key: string; request: DraftSaveRequest }[] {
    return this.calls
      .filter((c): c is { kind: "saveDraft"; key: string; request: DraftSaveRequest } => c.kind === "saveDraft")
      .map((c) => ({ key: c.key, request: c.request }));
  }

  /** sendDraftCalls returns the recorded sends. */
  sendDraftCalls(): { key: string; request: DraftSaveRequest }[] {
    return this.calls
      .filter((c): c is { kind: "sendDraft"; key: string; request: DraftSaveRequest } => c.kind === "sendDraft")
      .map((c) => ({ key: c.key, request: c.request }));
  }

  /** undoSendCalls returns the recorded undo-send ids. */
  undoSendCalls(): string[] {
    return this.calls.filter((c): c is { kind: "undoSend"; id: string } => c.kind === "undoSend").map((c) => c.id);
  }

  /**
   * sendDraftCopy returns the draft copy a send appended, the identity the undo
   * reply and a `send{failed}` event carry (027 B3). Undefined before the send.
   */
  sendDraftCopy(sendID: string): SendUndoResponse | undefined {
    return this.sendCopies.get(sendID);
  }

  /** deleteDraftCalls returns the recorded discards. */
  deleteDraftCalls(): { key: string; identity: DraftIdentity }[] {
    return this.calls
      .filter((c): c is { kind: "deleteDraft"; key: string; identity: DraftIdentity } => c.kind === "deleteDraft")
      .map((c) => ({ key: c.key, identity: c.identity }));
  }

  /** uploadCalls returns the recorded upload filenames. */
  uploadCalls(): string[] {
    return this.calls.filter((c): c is { kind: "upload"; name: string } => c.kind === "upload").map((c) => c.name);
  }

  async contacts(q: string): Promise<ContactsResponse> {
    this.calls.push({ kind: "contacts", q });

    if (this.contactsError !== null) {
      throw this.contactsError;
    }

    const needle = q.trim().toLowerCase();
    if (needle === "") {
      return { contacts: [] };
    }

    const matches = this.contactData
      .filter((c) => c.addr.toLowerCase().startsWith(needle) || c.name.toLowerCase().startsWith(needle))
      .slice(0, 10);

    return { contacts: matches };
  }

  async saveDraft(key: string, request: DraftSaveRequest): Promise<DraftSaveResponse> {
    this.calls.push({ kind: "saveDraft", key, request });

    if (this.saveDraftGate !== null) {
      await this.saveDraftGate;
    }

    if (this.draftSaveError !== null) {
      throw this.draftSaveError;
    }

    return this.draftIdentityResponse(request.messageId);
  }

  async sendDraft(key: string, request: DraftSaveRequest): Promise<SendResponse> {
    this.calls.push({ kind: "sendDraft", key, request });

    if (this.sendError !== null) {
      throw this.sendError;
    }

    // Each send mints its own id and appends its own draft copy, as the worker
    // does: the copy is a fresh identity, distinct from the pre-send save's
    // (027 B3). Undo and a failure event both return this copy's identity.
    const sendID = `send-${++this.sendSeq}`;
    this.draftSeq++;
    this.sendCopies.set(sendID, {
      message_id: `draft-${this.draftSeq}@example.test`,
      uid: this.draftSeq,
      uidValidity: 44,
    });

    return { send_id: sendID, deadline: "2023-11-14T22:13:25Z" };
  }

  async undoSend(id: string): Promise<SendUndoResponse> {
    this.calls.push({ kind: "undoSend", id });

    if (this.undoSendError !== null) {
      throw this.undoSendError;
    }

    // Return the copy the send appended, exactly as the worker's undo does.
    const copy = this.sendCopies.get(id);
    if (copy !== undefined) {
      return copy;
    }

    this.draftSeq++;

    return { message_id: `draft-${this.draftSeq}@example.test`, uid: this.draftSeq, uidValidity: 44 };
  }

  async deleteDraft(key: string, identity: DraftIdentity): Promise<void> {
    this.calls.push({ kind: "deleteDraft", key, identity });

    if (this.deleteDraftGate !== null) {
      await this.deleteDraftGate;
    }

    if (this.deleteDraftError !== null) {
      throw this.deleteDraftError;
    }
  }

  async readDraft(id: number, messageId?: string): Promise<ParsedDraft> {
    this.calls.push({ kind: "readDraft", id, ...(messageId === undefined ? {} : { messageId }) });

    const parsed = this.parsedDraftData.get(id);
    if (parsed === undefined) {
      throw { status: 404, code: "not_found", message: "That draft does not exist." } satisfies ApiError;
    }

    return parsed;
  }

  async upload(file: File): Promise<UploadResponse> {
    this.calls.push({ kind: "upload", name: file.name });

    if (this.uploadError !== null) {
      throw this.uploadError;
    }

    this.draftSeq++;

    return {
      upload_id: `upload-${this.draftSeq}`,
      name: file.name,
      size: file.size,
      type: file.type === "" ? "application/octet-stream" : file.type,
    };
  }

  /** onSettings scripts the GET /api/settings answer (defaults to the session's). */
  onSettings(answer: SettingsSummary): this {
    this.settingsData = answer;
    return this;
  }

  /** onSettingsError scripts the next PATCH /api/settings failure (031). */
  onSettingsError(error: ApiError | null): this {
    this.settingsError = error;
    return this;
  }

  /** settingsCalls returns the recorded PATCH bodies (031). */
  settingsPatches(): SettingsPatch[] {
    return this.calls
      .filter((c): c is { kind: "patchSettings"; patch: SettingsPatch } => c.kind === "patchSettings")
      .map((c) => c.patch);
  }

  async settings(): Promise<SettingsSummary> {
    this.calls.push({ kind: "settings" });

    return this.settingsData;
  }

  async patchSettings(patch: SettingsPatch): Promise<SettingsSummary> {
    this.calls.push({ kind: "patchSettings", patch });

    if (this.settingsError !== null) {
      throw this.settingsError;
    }

    this.settingsData = { ...this.settingsData, ...patch };

    return this.settingsData;
  }

  async signOut(others: boolean): Promise<void> {
    this.calls.push({ kind: "signOut", others });
  }

  async cacheStatus(): Promise<CacheStatus> {
    this.calls.push({ kind: "cacheStatus" });
    const next = this.cacheStatusAnswers.length > 1 ? this.cacheStatusAnswers.shift() : this.cacheStatusAnswers[0];
    if (next === undefined) {
      throw new Error("FakeApi: no cache status scripted");
    }

    if (next instanceof Error || "code" in next) {
      throw next;
    }

    return next;
  }

  /** onCacheStatus scripts GET /api/cache answers in order; the last repeats. */
  onCacheStatus(...answers: (CacheStatus | ApiError)[]): this {
    this.cacheStatusAnswers = answers;
    return this;
  }

  async clearCache(): Promise<void> {
    this.calls.push({ kind: "clearCache" });
  }

  async setSMTPCredentials(username: string, password: string | null): Promise<void> {
    this.calls.push({ kind: "setSMTPCredentials", username, password });
    // A null password keeps the saved one; any string replaces it, and a blank
    // string drops it, as the server does (velo-bf4).
    const { smtpUsername: _previous, ...rest } = this.sessionData;
    const passwordSet = password === null ? rest.smtpPasswordSet : password.trim() !== "";
    this.sessionData = {
      ...rest,
      smtpCredentialsSet: username !== "" || passwordSet,
      smtpPasswordSet: passwordSet,
      ...(username !== "" && { smtpUsername: username }),
    };
  }

  async clearSMTPCredentials(): Promise<void> {
    this.calls.push({ kind: "clearSMTPCredentials" });
    const { smtpUsername: _cleared, ...rest } = this.sessionData;
    this.sessionData = { ...rest, smtpCredentialsSet: false, smtpPasswordSet: false };
  }

  /**
   * draftIdentityResponse mints a fresh UID, mirroring the server's shape. The
   * Message-ID is the request's when it names one (the server reuses it across
   * saves, SPEC §12.1) and a minted one on a draft's first save.
   */
  private draftIdentityResponse(messageId?: string): DraftSaveResponse {
    this.draftSeq++;

    const scripted = this.draftSaveReplies.shift();

    return {
      draft: {
        uid: this.draftSeq,
        uidValidity: 44,
        messageId: messageId ?? `draft-${this.draftSeq}@example.test`,
        omittedAttachments: scripted?.omittedAttachments ?? false,
        duplicate: scripted?.duplicate ?? false,
      },
    };
  }

  /** senderCalls returns the recorded sender-allowlist calls. */
  senderCalls(): { kind: "add" | "remove"; addr: string }[] {
    const out: { kind: "add" | "remove"; addr: string }[] = [];
    for (const c of this.calls) {
      if (c.kind === "addSenderImages") {
        out.push({ kind: "add", addr: c.addr });
      } else if (c.kind === "removeSenderImages") {
        out.push({ kind: "remove", addr: c.addr });
      }
    }

    return out;
  }

  /** mutatedFolder builds a folder-summary reply for a create/rename. */
  private mutatedFolder(name: string): FolderSummary {
    return { id: 1, name, parentId: null, role: null, total: 0, unread: 0 };
  }

  // folderCalls returns the recorded folder-mutation calls.
  folderCalls(): RecordedCall[] {
    return this.calls.filter(
      (c) =>
        c.kind === "createFolder" ||
        c.kind === "renameFolder" ||
        c.kind === "deleteFolder",
    );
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
