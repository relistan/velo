// The compose window's state and behaviour (026, SPEC §12.1, §12.2, §15.5). One
// instance per window, created by the caller; every signal is per-instance so
// two tests or two windows share nothing (TESTING §4.1). It owns the recipients,
// subject, body, plain toggle, attachments and the save/send calls, and it mints
// a draft key from the injected random source (TESTING §3.4).
//
// Save and send reuse the existing server contract: PUT /api/drafts/{key} and
// POST /api/drafts/{key}/send with the full compose body. From is server-filled,
// so this module never sets it (P4). A save/send refusal keeps the window and
// its content intact and surfaces the server's safe message (P1, P2).

import { signal, type Signal } from "@preact/signals";
import type { ApiClient, ApiError, DraftAddress, DraftAttachment, DraftSaveRequest } from "../app/api/types";
import { hexToken, type RandomSource } from "../app/random";
import { strings } from "../app/strings";

/** RecipientField is one of the three recipient rows. */
export type RecipientField = "to" | "cc" | "bcc";

/** ComposeMode is how the window was opened. */
export type ComposeMode = "new" | "reply" | "reply_all" | "forward";

/** ComposeSeed is the pre-filled content a reply/forward/open starts with. */
export interface ComposeSeed {
  readonly mode: ComposeMode;
  readonly to?: readonly DraftAddress[];
  readonly cc?: readonly DraftAddress[];
  readonly subject?: string;
  /** body is the editor HTML (quote/forward block plus any typed text). */
  readonly body?: string;
  /** messageId is the id the draft reuses across saves (open from Drafts). */
  readonly messageId?: string;
  readonly inReplyTo?: string;
  readonly references?: readonly string[];
  readonly forwardedFrom?: string;
}

/** ComposeDeps are the injected dependencies one compose store needs. */
export interface ComposeDeps {
  readonly api: ApiClient;
  readonly random: RandomSource;
  /** signature is the session's signature, inserted below the body (§15.5). */
  readonly signature?: string;
}

/** ComposeStore is one compose window's state and behaviour. */
export interface ComposeStore {
  readonly draftKey: string;
  readonly mode: ComposeMode;
  readonly to: Signal<DraftAddress[]>;
  readonly cc: Signal<DraftAddress[]>;
  readonly bcc: Signal<DraftAddress[]>;
  readonly subject: Signal<string>;
  readonly html: Signal<string>;
  readonly plain: Signal<boolean>;
  readonly attachments: Signal<DraftAttachment[]>;
  readonly open: Signal<boolean>;
  readonly minimized: Signal<boolean>;
  readonly fullscreen: Signal<boolean>;
  readonly showCc: Signal<boolean>;
  readonly showBcc: Signal<boolean>;
  readonly sending: Signal<boolean>;
  readonly error: Signal<string | null>;
  /** title is the window title: "New Message" or the subject. */
  readonly title: Signal<string>;
  /** setBody records the editor's current HTML. */
  setBody(html: string): void;
  /**
   * seedQuote fills the body with an empty typed line, the signature below it,
   * and the quote/forward block last, so the signature sits above the quote
   * (§15.5). Used by reply/forward once the sanitized original is fetched.
   */
  seedQuote(quoteHtml: string): void;
  /** addRecipient parses and appends a typed address to a field. */
  addRecipient(field: RecipientField, raw: string): boolean;
  /** removeRecipient drops a bare address from a field. */
  removeRecipient(field: RecipientField, addr: string): void;
  /** togglePlain flips plain-text mode (which disables formatting). */
  togglePlain(): void;
  /** addAttachment uploads a file and records its upload id. */
  addAttachment(file: File): Promise<void>;
  /** removeAttachment drops an uploaded attachment by id. */
  removeAttachment(uploadId: string): void;
  /** save persists the draft; full is true on close/minimize/attachment change. */
  save(full: boolean): Promise<boolean>;
  /** send full-saves and sends, returning whether the send was accepted. */
  send(): Promise<boolean>;
  /** discard deletes the server draft (if saved) and closes, returning success. */
  discard(): Promise<boolean>;
  /** minimize keeps the window open but collapses it, saving a full draft. */
  minimize(): Promise<void>;
  /** toggleFullscreen expands or restores the docked window. */
  toggleFullscreen(): void;
  /** close full-saves and closes the window. */
  close(): Promise<void>;
}

/** parseAddress parses "Name <a@b>" or a bare "a@b" into a DraftAddress. */
export function parseAddress(raw: string): DraftAddress | null {
  const text = raw.trim();
  if (text === "") {
    return null;
  }

  // "Name <addr>" form.
  const angled = /^(.*)<([^<>\s]+@[^<>\s]+)>$/.exec(text);
  if (angled !== null) {
    const name = (angled[1] ?? "").trim().replace(/^"|"$/g, "");
    const addr = angled[2] ?? "";
    if (!isEmail(addr)) {
      return null;
    }

    return { name, addr };
  }

  if (!isEmail(text)) {
    return null;
  }

  return { name: "", addr: text };
}

/** isEmail is a conservative address check (one @, a non-empty local and domain). */
export function isEmail(s: string): boolean {
  const at = s.indexOf("@");
  if (at <= 0 || at !== s.lastIndexOf("@") || at === s.length - 1) {
    return false;
  }

  if (/\s/.test(s)) {
    return false;
  }

  const domain = s.slice(at + 1);

  return domain.includes(".");
}

/** fieldSignal returns the signal for a recipient field. */
function fieldSignal(store: ComposeStore, field: RecipientField): Signal<DraftAddress[]> {
  switch (field) {
    case "to":
      return store.to;
    case "cc":
      return store.cc;
    case "bcc":
      return store.bcc;
  }
}

/** createComposeStore builds one compose window's state (026). */
export function createComposeStore(seed: ComposeSeed, deps: ComposeDeps): ComposeStore {
  const draftKey = hexToken(deps.random, 16);
  const to = signal<DraftAddress[]>([...(seed.to ?? [])]);
  const cc = signal<DraftAddress[]>([...(seed.cc ?? [])]);
  const bcc = signal<DraftAddress[]>([]);
  const subject = signal<string>(seed.subject ?? "");
  const html = signal<string>(seed.body ?? "");
  const plain = signal<boolean>(false);
  const attachments = signal<DraftAttachment[]>([]);
  const open = signal<boolean>(true);
  const minimized = signal<boolean>(false);
  const fullscreen = signal<boolean>(false);
  const showCc = signal<boolean>((seed.cc ?? []).length > 0);
  const showBcc = signal<boolean>(false);
  const sending = signal<boolean>(false);
  const error = signal<string | null>(null);

  // The server returns an identity on the first save; later saves reuse its
  // Message-ID and supersede its copy (the client-held identity 024 designed).
  let messageId = seed.messageId ?? "";
  let replace: { uid: number; uidValidity: number; messageId: string } | undefined;
  const inReplyTo = seed.inReplyTo ?? "";
  const references = [...(seed.references ?? [])];
  const forwardedFrom = seed.forwardedFrom ?? "";

  const title = signal<string>("");

  // The signature block sits below the typed body and above any quote (§15.5).
  // It is seeded once so a new message opens with it in place.
  const signatureBlock = deps.signature !== undefined && deps.signature.trim() !== ""
    ? `<p>-- <br>${escapeSignature(deps.signature)}</p>`
    : "";

  if (seed.body === undefined) {
    // A new message (or an empty seed) starts with a typed line and its
    // signature below it.
    html.value = `<p></p>${signatureBlock}`;
  }

  const syncTitle = (): void => {
    title.value = subject.value.trim() === "" ? strings.compose.newMessage : subject.value;
  };

  syncTitle();

  // Track subject changes to keep the title live without a computed import.
  subject.subscribe(syncTitle);

  const store: ComposeStore = {
    draftKey,
    mode: seed.mode,
    to,
    cc,
    bcc,
    subject,
    html,
    plain,
    attachments,
    open,
    minimized,
    fullscreen,
    showCc,
    showBcc,
    sending,
    error,
    title,
    setBody: (value) => {
      html.value = value;
    },
    seedQuote: (quoteHtml) => {
      html.value = `<p></p>${signatureBlock}${quoteHtml}`;
    },
    addRecipient: (field, raw) => {
      const parsed = parseAddress(raw);
      if (parsed === null) {
        return false;
      }

      const target = fieldSignal(store, field);
      if (target.value.some((a) => a.addr.toLowerCase() === parsed.addr.toLowerCase())) {
        return true;
      }

      target.value = [...target.value, parsed];

      return true;
    },
    removeRecipient: (field, addr) => {
      const target = fieldSignal(store, field);
      target.value = target.value.filter((a) => a.addr !== addr);
    },
    togglePlain: () => {
      plain.value = !plain.value;
    },
    addAttachment: async (file) => {
      try {
        const res = await deps.api.upload(file);
        attachments.value = [
          ...attachments.value,
          { uploadId: res.upload_id, name: res.name, type: res.type },
        ];
        // An attachment change is a full save (SPEC §12.1); 027 owns the debounce.
        await store.save(true);
      } catch (err) {
        error.value = messageOf(err, strings.compose.uploadFailed);
      }
    },
    removeAttachment: (uploadId) => {
      attachments.value = attachments.value.filter((a) => a.uploadId !== uploadId);
      void store.save(true);
    },
    save: async (full) => {
      try {
        const res = await deps.api.saveDraft(draftKey, buildRequest(full));
        messageId = res.draft.messageId;
        replace = { uid: res.draft.uid, uidValidity: res.draft.uidValidity, messageId: res.draft.messageId };
        error.value = null;

        return true;
      } catch (err) {
        error.value = messageOf(err, strings.compose.saveFailed);

        return false;
      }
    },
    send: async () => {
      sending.value = true;
      error.value = null;

      try {
        await deps.api.sendDraft(draftKey, buildRequest(true));
        open.value = false;

        return true;
      } catch (err) {
        // A refusal keeps the window and its content intact (P1); the server's
        // safe message is shown inline, never a dial (P2).
        error.value = messageOf(err, strings.compose.sendFailed);

        return false;
      } finally {
        sending.value = false;
      }
    },
    discard: async () => {
      // DELETE /api/drafts/{key} targets the server copy this window saved. A
      // never-saved draft has no identity, so deleting is a local no-op.
      try {
        if (replace !== undefined) {
          await deps.api.deleteDraft(draftKey, replace);
        }

        open.value = false;

        return true;
      } catch (err) {
        error.value = messageOf(err, strings.compose.discardFailed);

        return false;
      }
    },
    minimize: async () => {
      await store.save(true);
      minimized.value = true;
    },
    toggleFullscreen: () => {
      fullscreen.value = !fullscreen.value;
    },
    close: async () => {
      await store.save(true);
      open.value = false;
    },
  };

  // buildRequest assembles the server's draftSaveRequest from current state.
  function buildRequest(full: boolean): DraftSaveRequest {
    return {
      ...(messageId !== "" ? { messageId } : {}),
      ...(replace !== undefined ? { replace } : {}),
      to: to.value,
      cc: cc.value,
      bcc: bcc.value,
      subject: subject.value,
      body: { html: html.value, plain: plain.value },
      ...(inReplyTo !== "" ? { inReplyTo } : {}),
      ...(references.length > 0 ? { references } : {}),
      ...(forwardedFrom !== "" ? { forwardedFrom } : {}),
      attachments: attachments.value,
      full,
    };
  }

  return store;
}

/** messageOf returns the server's §14.1 message, or a client fallback. */
function messageOf(err: unknown, fallback: string): string {
  const apiErr = err as Partial<ApiError>;

  return apiErr.message !== undefined && apiErr.message !== "" ? apiErr.message : fallback;
}

/** escapeSignature escapes a signature's text for insertion into editor HTML. */
function escapeSignature(s: string): string {
  return s
    .replace(/&/g, "&amp;")
    .replace(/</g, "&lt;")
    .replace(/>/g, "&gt;")
    .replace(/\n/g, "<br>");
}
