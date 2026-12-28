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

import { batch, signal, type Signal } from "@preact/signals";
import type {
  ApiClient,
  ApiError,
  DraftAddress,
  DraftAttachment,
  DraftSaveRequest,
  SendResponse,
} from "../app/api/types";
import type { Clock } from "../app/clock";
import { hexToken, type RandomSource } from "../app/random";
import { strings } from "../app/strings";
import { clampComposeSize, composeDefaultSize, type ComposeSize, type ComposeViewport } from "./resize";

/** autosaveDelay is the quiet period before an autosave fires (SPEC §12.1). */
export const autosaveDelay = 2_000;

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
  /** plain starts the window in plain-text mode (a reopened plain draft). */
  readonly plain?: boolean;
  /** attachments are the upload refs a reopened draft already carries. */
  readonly attachments?: readonly DraftAttachment[];
  /** omittedAttachments starts the size-gate badge on a reopened draft. */
  readonly omittedAttachments?: boolean;
  /** messageId is the id the draft reuses across saves (open from Drafts). */
  readonly messageId?: string;
  readonly inReplyTo?: string;
  readonly references?: readonly string[];
  readonly forwardedFrom?: string;
}

/** SeededQuote is a quote block and the body it was appended to. */
export interface SeededQuote {
  readonly before: string;
  readonly quote: string;
}

/** ComposeDeps are the injected dependencies one compose store needs. */
export interface ComposeDeps {
  readonly api: ApiClient;
  readonly random: RandomSource;
  /** clock drives the 2 s autosave debounce (TESTING §3.1, §12.4). */
  readonly clock: Clock;
  /** signature is the session's signature, inserted below the body (§15.5). */
  readonly signature?: string;
  /** onSendAccepted runs after a successful send, with the armed send id (027). */
  readonly onSendAccepted?: (res: SendResponse) => void;
  /** size is the session's remembered docked-window size (velo-ql7). */
  readonly size?: Partial<ComposeSize>;
  /** viewport bounds the window so a remembered size clamps on open. */
  readonly viewport?: ComposeViewport;
  /** onResize remembers a new docked-window size for the session. */
  readonly onResize?: (size: ComposeSize) => void;
  /**
   * onDiscardStart runs as a background delete of a saved server draft begins
   * (never for a draft with no server copy). It returns the settle callback the
   * delete's outcome is reported to, so the shell can hide the draft's list row
   * at once and put it back if the delete fails (velo-9fc). It is handed the
   * draft's Message-ID, which a Drafts row also carries (velo-r6u).
   */
  readonly onDiscardStart?: (messageId: string) => (ok: boolean) => void;
  /** onDiscardFailed reports a failed background draft delete (velo-e1m). */
  readonly onDiscardFailed?: (message: string) => void;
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
  /** seeded lets the editors add a late quote without rewriting what is typed. */
  readonly seeded: Signal<SeededQuote | null>;
  readonly attachments: Signal<DraftAttachment[]>;
  readonly open: Signal<boolean>;
  readonly minimized: Signal<boolean>;
  readonly fullscreen: Signal<boolean>;
  readonly showCc: Signal<boolean>;
  readonly showBcc: Signal<boolean>;
  readonly sending: Signal<boolean>;
  readonly error: Signal<string | null>;
  /** saving is true while a save is in flight (a quiet "Saving…" in the window). */
  readonly saving: Signal<boolean>;
  /** omittedAttachments mirrors the server's size-gate flag (SPEC §12.1). */
  readonly omittedAttachments: Signal<boolean>;
  /** attachmentNotice is the one-time size-gate warning; it clears once shown. */
  readonly attachmentNotice: Signal<boolean>;
  /** conflictNotice is shown after a save reports the draft changed elsewhere. */
  readonly conflictNotice: Signal<boolean>;
  /** size is the current docked window geometry; inline replies ignore it. */
  readonly size: Signal<ComposeSize>;
  /** title is the window title: "New Message" or the subject. */
  readonly title: Signal<string>;
  /** setBody records the editor's current HTML. */
  setBody(html: string): void;
  /**
   * seedQuote appends the quote/forward block to the body, below anything typed
   * and the signature (§15.5). Used by reply/forward once the sanitized
   * original is fetched.
   */
  seedQuote(quoteHtml: string): void;
  /** quotePending is true while a reply or forward still awaits its quote. */
  readonly quotePending: Signal<boolean>;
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
  /**
   * adoptIdentity adopts a server draft copy's identity as the one the next save
   * supersedes (027 B3). Undo Send reopens the copy the send appended, and a
   * failed-send recovery reopens the copy the refusal left; either way the store
   * must claim that copy or the next save appends a duplicate (SPEC §12.1).
   */
  adoptIdentity(identity: { messageId: string; uid: number; uidValidity: number }): void;
  /**
   * send full-saves and sends, returning the armed SendResponse on success or
   * null on a synchronous refusal (which keeps the window and its content).
   */
  send(): Promise<SendResponse | null>;
  /** cancelPendingAutosave cancels any pending autosave timer but keeps the
   * store re-activatable. Used when a newer window supersedes this one, which
   * may still be reopened by Undo Send or an Open-draft recovery (027). */
  cancelPendingAutosave(): void;
  /** dispose tears the store down permanently and cancels any pending timer. */
  dispose(): void;
  /** discard deletes the server draft (if saved) and closes, returning success. */
  discard(): Promise<boolean>;
  /** minimize keeps the window open but collapses it, saving a full draft. */
  minimize(): Promise<void>;
  /** toggleFullscreen expands or restores the docked window. */
  toggleFullscreen(): void;
  /** setSize stores a user resize and updates the session default. */
  setSize(size: ComposeSize): void;
  /** prepareDockedSize applies the remembered docked size after an inline pop-out. */
  prepareDockedSize(): void;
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
  const quotePending = signal(seed.mode !== "new");
  const plain = signal<boolean>(seed.plain === true);
  const quoted = signal<SeededQuote | null>(null);
  const attachments = signal<DraftAttachment[]>([...(seed.attachments ?? [])]);
  const open = signal<boolean>(true);
  const minimized = signal<boolean>(false);
  const fullscreen = signal<boolean>(false);
  const showCc = signal<boolean>((seed.cc ?? []).length > 0);
  const showBcc = signal<boolean>(false);
  const sending = signal<boolean>(false);
  const error = signal<string | null>(null);
  const saving = signal<boolean>(false);
  const omittedAttachments = signal<boolean>(seed.omittedAttachments === true);
  const attachmentNotice = signal<boolean>(false);
  const conflictNotice = signal<boolean>(false);
  const viewport: ComposeViewport = deps.viewport ?? { width: 1440, height: 900 };
  const initialSize = clampComposeSize(deps.size ?? composeDefaultSize, viewport);
  const size = signal<ComposeSize>(initialSize);

  // The server returns an identity on the first save; later saves reuse its
  // Message-ID and supersede its copy (the client-held identity 024 designed).
  let messageId = seed.messageId ?? "";
  let replace: { uid: number; uidValidity: number; messageId: string } | undefined;
  const inReplyTo = seed.inReplyTo ?? "";
  const references = [...(seed.references ?? [])];
  const forwardedFrom = seed.forwardedFrom ?? "";

  const title = signal<string>("");

  // saveSeq guards the identity a save writes back: a full save cancels the
  // pending timer but not a request already in flight, so the last reply to
  // arrive must not clobber a newer one (027 review note 1).
  let saveSeq = 0;

  // replaceSeq is the saveSeq of the save (or adoption) that set `replace`, so a
  // discard that outlives several saves keeps only the newest identity.
  let replaceSeq = 0;

  // discarded is set by discard() and never cleared: the window is gone, so no
  // later save, send or upload may run, and a save still in flight is only
  // waited for so its server copy can be deleted (velo-zo7).
  let discarded = false;
  let sent = false;

  // inFlight holds every save's request until it settles (a save never
  // rejects), so discard can wait for them without blocking the close.
  const inFlight = new Set<Promise<boolean>>();

  // The signature block sits below the typed body and above any quote (§15.5).
  // It is seeded once so a new message opens with it in place.
  const signatureBlock = deps.signature !== undefined && deps.signature.trim() !== ""
    ? `<div><br></div><div>-- <br>${escapeSignature(deps.signature)}</div>`
    : "";

  if (seed.body === undefined) {
    // A new message (or an empty seed) starts with a typed line and its
    // signature below it.
    html.value = `<div><br></div>${signatureBlock}`;
  }

  const syncTitle = (): void => {
    title.value = subject.value.trim() === "" ? strings.compose.newMessage : subject.value;
  };

  syncTitle();

  // The 2 s autosave debounce (SPEC §12.1). It goes through the injected clock,
  // never a global timer; a full save, close, send or dispose cancels it first
  // so two saves never race (TESTING §3.1, §12.4).
  let autosaveHandle: number | null = null;
  let disposed = false;

  const cancelAutosave = (): void => {
    if (autosaveHandle !== null) {
      deps.clock.clearTimeout(autosaveHandle);
      autosaveHandle = null;
    }
  };

  const scheduleAutosave = (): void => {
    if (disposed || !open.value) {
      return;
    }

    cancelAutosave();
    autosaveHandle = deps.clock.setTimeout(() => {
      autosaveHandle = null;
      if (!disposed && open.value) {
        void store.save(false);
      }
    }, autosaveDelay);
  };

  // Track subject changes to keep the title live and to schedule an autosave.
  // The first subscription call only initialises the title, so guard scheduling.
  let seeded = false;
  subject.subscribe(() => {
    syncTitle();
    if (seeded) {
      scheduleAutosave();
    }
  });
  seeded = true;

  // fileLateQuote gets a quote into the copy already saved. A reply closed or
  // replaced before its quote arrived has no autosave left, so it saves now.
  const fileLateQuote = (): void => {
    if (sending.value || sent) {
      return;
    }

    if (disposed || !open.value) {
      void store.save(true);
    } else {
      scheduleAutosave();
    }
  };

  const store: ComposeStore = {
    draftKey,
    mode: seed.mode,
    to,
    cc,
    bcc,
    subject,
    html,
    quotePending,
    plain,
    seeded: quoted,
    attachments,
    open,
    minimized,
    fullscreen,
    showCc,
    showBcc,
    sending,
    error,
    saving,
    omittedAttachments,
    attachmentNotice,
    conflictNotice,
    size,
    title,
    setBody: (value) => {
      html.value = value;
      scheduleAutosave();
    },
    seedQuote: (quoteHtml) => {
      // One commit, so the editor holds the quote before anything places the caret.
      batch(() => {
        quoted.value = { before: html.value, quote: quoteHtml };
        html.value += quoteHtml;
        quotePending.value = false;
      });
      // A copy saved before now lacks the quote. A save in flight must finish
      // first: until it returns there is no identity to replace, so a second
      // save would append a second draft.
      if (saveSeq === 0) {
        return;
      }

      if (inFlight.size === 0) {
        fileLateQuote();
      } else {
        void Promise.all([...inFlight]).then(fileLateQuote);
      }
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
      if (discarded) {
        return;
      }

      try {
        const res = await deps.api.upload(file);
        attachments.value = [
          ...attachments.value,
          { uploadId: res.upload_id, name: res.name, type: res.type, size: res.size },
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
    save: (full) => {
      // A discarded window never saves again: the delete is already queued or
      // waiting on an in-flight save, and a late save would resurrect the draft
      // (velo-zo7).
      if (discarded) {
        return Promise.resolve(false);
      }

      const run = runSave(full);
      inFlight.add(run);
      void run.then(() => inFlight.delete(run));

      return run;
    },
    send: async () => {
      if (discarded) {
        return null;
      }

      // A send is a full save: cancel the pending autosave first.
      cancelAutosave();
      sending.value = true;
      error.value = null;

      try {
        const res = await deps.api.sendDraft(draftKey, buildRequest(true));
        sent = true;
        open.value = false;
        deps.onSendAccepted?.(res);

        return res;
      } catch (err) {
        // A refusal keeps the window and its content intact (P1); the server's
        // safe message is shown inline, never a dial (P2).
        error.value = messageOf(err, strings.compose.sendFailed);
        // The send cancelled any autosave still owed to a late quote.
        if (quoted.value !== null && saveSeq > 0) {
          scheduleAutosave();
        }

        return null;
      } finally {
        sending.value = false;
      }
    },
    discard: async () => {
      // The window closes immediately (velo-e1m); the server delete continues
      // in the background and reports a failure through the shell's toast path.
      if (discarded) {
        return true;
      }

      discarded = true;
      open.value = false;
      cancelAutosave();

      // A save still in flight will create or replace a server copy the user has
      // already discarded. Wait for it (never blocking the close), then delete
      // whichever identity is newest by then; a save that fails leaves the
      // identity it started from, and none at all means nothing to delete
      // (velo-zo7).
      if (inFlight.size === 0) {
        deleteInBackground(replace);

        return true;
      }

      void Promise.all([...inFlight]).then(() => deleteInBackground(replace));

      return true;
    },
    minimize: async () => {
      if (discarded) {
        return;
      }

      await store.save(true);
      minimized.value = true;
    },
    toggleFullscreen: () => {
      fullscreen.value = !fullscreen.value;
    },
    setSize: (next) => {
      const clamped = clampComposeSize(next, viewport);
      size.value = clamped;
      deps.onResize?.(clamped);
    },
    close: async () => {
      if (discarded) {
        return;
      }

      cancelAutosave();
      await store.save(true);
      open.value = false;
    },
    cancelPendingAutosave: () => {
      cancelAutosave();
    },
    adoptIdentity: (identity) => {
      // Adopt a live server copy as the one the next save supersedes (027 B3):
      // Undo Send and a failed-send recovery each reopen the copy the send
      // appended, so the next save must replace it, not orphan it and append a
      // duplicate. Any reply already in flight is stale after this, so bump the
      // sequence to keep it from clobbering the adopted identity.
      sent = false;
      replaceSeq = ++saveSeq;
      messageId = identity.messageId;
      replace = { uid: identity.uid, uidValidity: identity.uidValidity, messageId: identity.messageId };
      // Any save in flight is now stale and will not touch `saving`; clear it so a
      // quiet "Saving…" cannot stick after the adopt.
      saving.value = false;
      // The reopened copy is the server's draft, not one changed elsewhere, so a
      // stale conflict notice from before the send is no longer true.
      conflictNotice.value = false;
    },
    dispose: () => {
      // Permanent teardown (shell unmount): scheduleAutosave stays a no-op. A
      // window merely superseded by a newer one is only cancelled, never
      // disposed, so Undo Send can reopen it and keep autosaving (027 B1).
      disposed = true;
      cancelAutosave();
    },
    prepareDockedSize: () => {
      // The inline reply auto-sizes; when it pops out it takes the session's
      // remembered docked size (velo-ql7). The store's original viewport bounds
      // it so a smaller viewport never receives an oversized window.
      size.value = clampComposeSize(deps.size ?? composeDefaultSize, viewport);
      deps.onResize?.(size.value);
    },
  };

  // deleteInBackground starts the server delete of a discarded draft's copy and
  // reports its outcome. Nothing is hidden or deleted without an identity.
  function deleteInBackground(identity: { uid: number; uidValidity: number; messageId: string } | undefined): void {
    if (identity === undefined) {
      return;
    }

    const settle = deps.onDiscardStart?.(identity.messageId);
    deps.api.deleteDraft(draftKey, identity).then(
      () => settle?.(true),
      (err: unknown) => {
        // Roll the list back before the toast, so the row is already
        // visible when the failure is announced.
        settle?.(false);
        deps.onDiscardFailed?.(messageOf(err, strings.compose.discardFailed));
      },
    );
  }

  // runSave is one save request. It never rejects: a failure is a false result.
  async function runSave(full: boolean): Promise<boolean> {
    // A full save always cancels the pending autosave first: one save never
    // races another (SPEC §12.1).
    if (full) {
      cancelAutosave();
    }

    // Requests may still overlap (an autosave already in flight when a full
    // save starts), so only the newest reply applies its identity or flags.
    const seq = ++saveSeq;
    saving.value = true;

    try {
      const res = await deps.api.saveDraft(draftKey, buildRequest(full));

      if (discarded) {
        // The window is gone, so the reply changes no UI state. Its identity is
        // kept (newest save wins) only so the discard can delete that copy.
        if (seq > replaceSeq) {
          replaceSeq = seq;
          messageId = res.draft.messageId;
          replace = { uid: res.draft.uid, uidValidity: res.draft.uidValidity, messageId: res.draft.messageId };
        }

        return true;
      }

      if (seq !== saveSeq) {
        return true;
      }

      messageId = res.draft.messageId;
      replaceSeq = seq;
      replace = { uid: res.draft.uid, uidValidity: res.draft.uidValidity, messageId: res.draft.messageId };
      error.value = null;

      // Reflect the server's size-gate flag. The badge stays while the server
      // copy lacks attachments (a full save clears it); the notice shows once
      // (SPEC §12.1).
      const omitted = res.draft.omittedAttachments;
      omittedAttachments.value = omitted;
      if (omitted && !attachmentNotice.value) {
        attachmentNotice.value = true;
      }

      conflictNotice.value = res.draft.duplicate;

      return true;
    } catch (err) {
      if (seq === saveSeq && !discarded) {
        error.value = messageOf(err, strings.compose.saveFailed);
      }

      return false;
    } finally {
      if (seq === saveSeq) {
        saving.value = false;
      }
    }
  }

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
