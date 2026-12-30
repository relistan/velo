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
  readonly smtp_username?: string;
  readonly smtp_password?: string;
  readonly servers?: SignInServers;
}

/** The signed-in user summary the server returns. */
export interface UserSummary {
  readonly id: number;
  readonly username: string;
}

/** One folder's cache coverage: `total` is the server's count at the last sync. */
export interface CacheFolderStatus {
  readonly id: number;
  readonly name: string;
  readonly role: string | null;
  readonly cached: number;
  readonly total: number;
  readonly complete: boolean;
}

/** The GET /api/cache answer. Sizes are bytes; dates are RFC 3339. */
export interface CacheStatus {
  readonly cachedMessages: number;
  readonly serverMessages: number;
  readonly unread: number;
  readonly conversations: number;
  readonly contacts: number;
  readonly mailBytes: number;
  readonly bodies: number;
  readonly bodyBytes: number;
  readonly bodyLimitBytes: number;
  readonly attachments: number;
  readonly attachmentBytes: number;
  readonly diskBytes: number;
  readonly oldest?: string;
  readonly newest?: string;
  readonly folders: readonly CacheFolderStatus[];
}

/** One user's settings, the whole `store.Settings` read-only (014, plan §2.1). */
export interface SettingsSummary {
  readonly signature: string;
  readonly senderName: string;
  /**
   * The address mail is sent as, or "" to send as the sign-in username (SPEC
   * §5.6). Needed when the relay authorizes a different identity than the login.
   */
  readonly senderAddress: string;
  readonly conversationView: boolean;
  readonly density: "default" | "comfortable" | "compact";
  readonly pageSize: number;
  readonly undoSendSeconds: number;
  readonly images: "ask" | "always";
  readonly theme: "system" | "light" | "dark";
  readonly shortcuts: boolean;
}

/** The GET /api/session answer: the current user plus their settings (014). */
export interface SessionResponse {
  readonly user: UserSummary;
  readonly settings: SettingsSummary;
  /**
   * Whether this session holds a separate SMTP login or password (025, SPEC
   * §5.6). False means sending uses the IMAP credentials; Settings shows the
   * "clear" action only when this is true.
   */
  readonly smtpCredentialsSet: boolean;
  /**
   * Whether this session holds a separate SMTP password (a login alone leaves it
   * false). Settings shows a locked "a password is saved" field from it; the
   * password itself, and its length, never come from the server (velo-bf4).
   */
  readonly smtpPasswordSet: boolean;
  /**
   * The session's separate SMTP login, absent when sending uses the IMAP
   * username (SPEC §5.6). It is not a secret, so Settings pre-fills it.
   */
  readonly smtpUsername?: string;
  /**
   * Whether this session's separate SMTP credentials are also stored for the
   * user, so other browsers and fresh sign-ins get them (SPEC §5.6). False with
   * credentials set means they apply to this browser only, because the key in the
   * user's mailbox was unavailable. Absent is "unknown" (an older server).
   */
  readonly smtpRoaming?: boolean;
}

/**
 * SettingsPatch is the PARTIAL PATCH /api/settings body (031, SPEC §14.2). Every
 * field is optional; an omitted field is untouched. The server echoes the saved
 * `SettingsSummary` back.
 */
export interface SettingsPatch {
  readonly signature?: string;
  readonly senderName?: string;
  readonly senderAddress?: string;
  readonly conversationView?: boolean;
  readonly density?: SettingsSummary["density"];
  readonly pageSize?: number;
  readonly undoSendSeconds?: number;
  readonly images?: SettingsSummary["images"];
  readonly theme?: SettingsSummary["theme"];
  readonly shortcuts?: boolean;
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

/** One autocomplete result (026, SPEC §12.5). */
export interface Contact {
  readonly name: string;
  readonly addr: string;
}

/** The GET /api/contacts answer: up to ten ranked matches. */
export interface ContactsResponse {
  readonly contacts: Contact[];
}

/** One recipient on the wire (026, matches the server draft address). */
export interface DraftAddress {
  readonly name: string;
  readonly addr: string;
}

/** One attachment reference: an upload id with its displayed name and type. */
export interface DraftAttachment {
  readonly uploadId: string;
  readonly name: string;
  readonly type: string;
  readonly size?: number;
}

/** The compose body (026, matches the server draftBodyJSON). */
export interface DraftBody {
  readonly html: string;
  readonly text?: string;
  readonly plain?: boolean;
}

/** The server copy a save supersedes or a discard targets (024). */
export interface DraftIdentity {
  readonly uid: number;
  readonly uidValidity: number;
  readonly messageId: string;
}

/** The PUT /api/drafts/{key} body (026, matches the server draftSaveRequest). */
export interface DraftSaveRequest {
  readonly messageId?: string;
  readonly replace?: DraftIdentity;
  readonly to: DraftAddress[];
  readonly cc: DraftAddress[];
  readonly bcc: DraftAddress[];
  readonly subject: string;
  readonly body: DraftBody;
  readonly inReplyTo?: string;
  readonly references?: string[];
  readonly forwardedFrom?: string;
  readonly attachments: DraftAttachment[];
  readonly full: boolean;
}

/** The identity the next save must send (024). */
export interface DraftSaveResponse {
  readonly draft: {
    readonly uid: number;
    readonly uidValidity: number;
    readonly messageId: string;
    readonly omittedAttachments: boolean;
    readonly duplicate: boolean;
  };
}

/** One attachment on a parsed draft, as an in-place part ref (024). */
export interface ParsedDraftAttachment {
  readonly part: string;
  readonly name: string;
  readonly type: string;
  readonly size: number;
  /** uploadId is the stable upload reference for a reopened draft (037 B3). */
  readonly uploadId?: string;
}

/** The GET /api/drafts/{id} answer: compose state plus the copy to supersede. */
export interface ParsedDraft {
  readonly uid: number;
  readonly uidValidity: number;
  readonly messageId: string;
  readonly to: DraftAddress[];
  readonly cc: DraftAddress[];
  readonly bcc: DraftAddress[];
  readonly subject: string;
  readonly body: DraftBody;
  readonly inReplyTo: string;
  readonly references: string[];
  readonly forwardedFrom: string;
  readonly attachments: ParsedDraftAttachment[];
  /** pendingAttachments were omitted by a size-gated autosave (037 B4). */
  readonly pendingAttachments?: readonly ParsedDraftAttachment[];
}

/** The POST /api/drafts/{key}/send answer (025, SPEC §12.3). */
export interface SendResponse {
  readonly send_id: string;
  readonly deadline: string;
}

/** The POST /api/sends/{id}/undo answer: the draft to reopen (027). */
export interface SendUndoResponse {
  readonly message_id: string;
  readonly uid: number;
  readonly uidValidity: number;
}

/** The POST /api/uploads answer (024). */
export interface UploadResponse {
  readonly upload_id: string;
  readonly name: string;
  readonly size: number;
  readonly type: string;
}

/** The one interface the rest of the app depends on. */
export interface ApiClient {
  signIn(req: SignInRequest): Promise<SignInResponse>;
  session(): Promise<SessionResponse>;
  discover(email: string): Promise<DiscoverResponse>;
  folders(): Promise<FoldersResponse>;
  threads(view: ThreadsQuery): Promise<ThreadsResponse>;
  /** The conversation detail for key under the current view/folder (018). */
  thread(key: string, query: ThreadDetailQuery): Promise<ThreadDetail>;
  createFolder(req: FolderCreateRequest): Promise<FolderMutationResponse>;
  renameFolder(id: number, req: FolderRenameRequest): Promise<FolderMutationResponse>;
  deleteFolder(id: number, force: boolean): Promise<void>;
  /** Always display remote images from this sender (SPEC.md §13.3, 016). */
  addSenderImages(addr: string): Promise<void>;
  /** Stop always displaying remote images from this sender (SPEC.md §13.3). */
  removeSenderImages(addr: string): Promise<void>;
  /** The attachment part URL for one cached part (017, SPEC.md §13.5). */
  partURL(messageId: number, part: string): string;
  /** The raw-message URL, with ?download=1 for the .eml (017). */
  rawURL(messageId: number, download: boolean): string;
  /**
   * Fetch a message's sanitized body fragment for quoting (026). It reads the
   * existing body-iframe document and returns the inner HTML of its body, so the
   * compose editor seeds a quote from trusted-rendered content, never raw sender
   * HTML. An error document (or a failed load) yields the empty string.
   */
  messageHTML(messageId: number): Promise<string>;
  /** Autocomplete recipients from the user's contacts (026, SPEC §12.5). */
  contacts(q: string): Promise<ContactsResponse>;
  /** Save a draft (026): PUT /api/drafts/{key}; full=true on close/send. */
  saveDraft(key: string, req: DraftSaveRequest): Promise<DraftSaveResponse>;
  /** Send a draft (026): POST /api/drafts/{key}/send. */
  sendDraft(key: string, req: DraftSaveRequest): Promise<SendResponse>;
  /** Undo an armed send before its deadline (027): POST /api/sends/{id}/undo. */
  undoSend(id: string): Promise<SendUndoResponse>;
  /** Delete a saved draft (026): DELETE /api/drafts/{key} with its identity. */
  deleteDraft(key: string, identity: DraftIdentity): Promise<void>;
  /** Parse a stored draft back into compose state (024): GET /api/drafts/{id}. */
  readDraft(id: number, messageId?: string): Promise<ParsedDraft>;
  /** Upload one attachment file (026): POST /api/uploads. */
  upload(file: File): Promise<UploadResponse>;
  /** Plan and execute a mailbox action, returning the minted action id (021). */
  performAction(req: ActionRequest): Promise<ActionResponse>;
  /** Undo a previously applied action within its 30 s window (021). */
  undoAction(id: string): Promise<void>;
  /** GET /api/settings: the current user's settings (031, SPEC §14.2). */
  settings(): Promise<SettingsSummary>;
  /** PATCH /api/settings: change some settings, echo the saved settings (031). */
  patchSettings(patch: SettingsPatch): Promise<SettingsSummary>;
  /**
   * DELETE /api/session: sign out this session, or with `others` sign out every
   * other session of the user (031, SPEC §5.5).
   */
  signOut(others: boolean): Promise<void>;
  /** GET /api/cache: what Velo holds of this user's mail (SPEC §14.2). */
  cacheStatus(): Promise<CacheStatus>;
  /** DELETE /api/cache: clear Velo's copy of this user's mail (031, SPEC §9.5). */
  clearCache(): Promise<void>;
  /**
   * PUT /api/smtp_credentials: replace this session's separate sending login and
   * password (031, SPEC §5.6). A blank field means "same as sign-in"; at least
   * one must be set. A `null` password is the "keep the saved password" mode: the
   * field is omitted from the body and only the login changes (velo-bf4).
   */
  setSMTPCredentials(username: string, password: string | null): Promise<void>;
  /** DELETE /api/smtp_credentials: clear it, returning to "same as IMAP" (031). */
  clearSMTPCredentials(): Promise<void>;
}

/** The §8.4 action vocabulary (SPEC §8.4). */
export type ActionKind =
  | "archive"
  | "delete"
  | "delete_forever"
  | "empty_trash"
  | "empty_junk"
  | "not_spam"
  | "star"
  | "unstar"
  | "mark_read"
  | "mark_unread"
  | "move";

/** The POST /api/actions body (021, SPEC §8.4). */
export interface ActionRequest {
  readonly op: ActionKind;
  readonly threads?: readonly string[];
  readonly messages?: readonly number[];
  readonly view: ViewKind;
  readonly folder?: number;
  readonly target?: string;
}

/** The POST /api/actions answer: the minted action id and whether Undo applies. */
export interface ActionResponse {
  readonly action_id: string;
  readonly undoable: boolean;
}

/** One cached folder (SPEC.md §14.2, 013). */
export interface FolderSummary {
  readonly id: number;
  readonly name: string;
  readonly parentId: number | null;
  readonly role: string | null;
  readonly total: number;
  readonly unread: number;
}

/** The GET /api/folders answer: every folder plus the tree delimiter. */
export interface FoldersResponse {
  readonly folders: FolderSummary[];
  readonly delim: string;
}

/** One conversation participant. */
export interface Participant {
  readonly name: string;
  readonly addr: string;
}

/** One folder chip on a conversation row. */
export interface ThreadFolderChip {
  readonly id: number;
  readonly name: string;
  readonly role: string | null;
}

/** One conversation row (conversation view on). */
export interface ThreadSummary {
  readonly key: string;
  readonly subject: string;
  readonly participants: Participant[];
  readonly messageCount: number;
  readonly snippet: string;
  readonly date: string;
  readonly folders: ThreadFolderChip[];
  readonly unread: boolean;
  readonly starred: boolean;
  readonly hasAttachment: boolean;
}

/** One message row (conversation view off). */
export interface MessageSummary {
  readonly id: number;
  readonly threadKey: string;
  /**
   * messageId is the draft's Message-ID, present only on a Drafts row. It is the
   * identity a save returns and survives re-saves, unlike the row id (velo-r6u).
   */
  readonly messageId?: string;
  readonly from: Participant;
  readonly subject: string;
  readonly snippet: string;
  readonly date: string;
  readonly folder: ThreadFolderChip;
  readonly unread: boolean;
  readonly starred: boolean;
  readonly hasAttachment: boolean;
}

/**
 * The role/folder view vocabulary (SPEC.md §8.3), plus `search` for a query
 * scoped by `q` (029/030, SPEC §11.2).
 */
export type ViewKind = "inbox" | "starred" | "sent" | "drafts" | "spam" | "trash" | "all" | "folder" | "search";

/** A thread-list query (SPEC.md §8.3, §14.2). */
export interface ThreadsQuery {
  readonly view: ViewKind;
  readonly folder?: number;
  readonly page?: number;
  readonly size?: number;
  /** q is the Gmail-syntax search text, present only with view=search (030). */
  readonly q?: string;
}

/** The detail request's view/folder, mirroring the list (018, plan §2.2). */
export interface ThreadDetailQuery {
  readonly view: ViewKind;
  readonly folder?: number;
  /**
   * prefetch marks a non-mutating hover read (034, SPEC §15.1 P6): the server
   * answers the conversation but skips mark-read-on-open.
   */
  readonly prefetch?: boolean;
}

/** The GET /api/threads answer: total plus one page of items. */
export interface ThreadsResponse {
  readonly total: number;
  readonly items: (ThreadSummary | MessageSummary)[];
  /**
   * searching is present only while a server-side pass for `q` runs (029): the
   * SPA shows "Searching older mail…" until it ends or a deadline passes (030).
   */
  readonly searching?: boolean;
  /** query echoes the search text the pass was submitted for (029). */
  readonly query?: string;
}

/** One part listing on a detail message (018, SPEC §13.5). */
export interface DetailPart {
  readonly part: string;
  readonly filename: string;
  readonly contentType: string;
  readonly size: number;
  readonly contentId: string;
  readonly inline: boolean;
}

/** One de-duplicated conversation member, oldest-first (018, plan §2.1). */
export interface DetailMessage {
  readonly id: number;
  readonly from: Participant;
  readonly to: Participant[];
  readonly cc: Participant[];
  readonly replyTo: string;
  /** The original Message-ID and threading headers for reply/forward (026). */
  readonly messageId?: string;
  readonly inReplyTo?: string;
  readonly references?: string[];
  readonly subject: string;
  readonly snippet: string;
  readonly date: string;
  readonly folders: ThreadFolderChip[];
  readonly unread: boolean;
  readonly starred: boolean;
  readonly hasAttachment: boolean;
  readonly parts: DetailPart[];
}

/** The GET /api/threads/{key} answer: one conversation (018, plan §2.1). */
export interface ThreadDetail {
  readonly key: string;
  readonly subject: string;
  readonly folders: ThreadFolderChip[];
  readonly messages: DetailMessage[];
  readonly unread: boolean;
  readonly starred: boolean;
  readonly hasAttachment: boolean;
}

/** The POST /api/folders body. */
export interface FolderCreateRequest {
  readonly name: string;
  readonly parent?: string;
}

/** The PATCH /api/folders/{id} body. */
export interface FolderRenameRequest {
  readonly name: string;
  readonly parent?: string;
}

/** The create/rename reply: the affected folder. */
export interface FolderMutationResponse {
  readonly folder: FolderSummary;
}

/** The DELETE /api/folders/{id} refusal code when the folder holds messages. */
export const folderNotEmptyCode = "folder_not_empty";

