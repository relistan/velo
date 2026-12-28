// Reply/forward seeding for the compose window (026, SPEC §12.2, §12.4). This
// mirrors internal/compose's Reply/Forward builders so the SPA opens a window
// with the same recipients, subject and threading headers the server would
// derive. It does not build the quote HTML (that is quote.ts, seeded from the
// fetched body); it decides who, what subject, and the threading ids.
import type { DetailMessage, DraftAddress, Participant } from "../app/api/types";
import { isSelf, type SelfAddresses } from "../app/identity";
import type { ComposeSeed } from "./state";

function toDraftAddress(p: Participant): DraftAddress {
  return { name: p.name, addr: p.addr };
}

/** replySubject prefixes "Re:" unless already reply-led. */
export function replySubject(subject: string): string {
  if (subject === "") {
    return "Re:";
  }

  if (leadingPrefix(subject).kind === "reply") {
    return subject;
  }

  return `Re: ${subject}`;
}

/** forwardSubject prefixes "Fwd:" unless already forward-led. */
export function forwardSubject(subject: string): string {
  if (subject === "") {
    return "Fwd:";
  }

  if (leadingPrefix(subject).kind === "forward") {
    return subject;
  }

  return `Fwd: ${subject}`;
}

/** leadingPrefix finds the first bare "Re:"/"Fwd:" token, skipping a [tag]. */
function leadingPrefix(subject: string): { kind: "reply" | "forward" | "none" } {
  let rest = subject.trim();

  const tag = /^\[[^\]]*\]\s*/.exec(rest);
  if (tag !== null) {
    rest = rest.slice(tag[0].length);
  }

  if (/^re\s*:/i.test(rest)) {
    return { kind: "reply" };
  }

  if (/^fwd?\s*:/i.test(rest)) {
    return { kind: "forward" };
  }

  return { kind: "none" };
}

/** primaryRecipient is the reply's To: ReplyTo else From, redirected off the user. */
function primaryRecipient(m: DetailMessage, self: SelfAddresses): Participant {
  const replyTo = m.replyTo !== "" ? { name: "", addr: m.replyTo } : undefined;
  let primary = replyTo ?? m.from;

  if (isSelf(primary.addr, self)) {
    // A Reply-To naming the user must not drop someone else's message's sender.
    const first = [m.from, ...m.to, ...m.cc].find((p) => p.addr !== "" && !isSelf(p.addr, self));
    if (first !== undefined) {
      primary = first;
    }
  }

  return primary;
}

/** replyCc is the original's To+Cc minus the user and the primary recipient. */
function replyCc(m: DetailMessage, self: SelfAddresses, primary: Participant): DraftAddress[] {
  const seen = new Set<string>([primary.addr.toLowerCase()]);
  const out: DraftAddress[] = [];

  for (const p of [...m.to, ...m.cc]) {
    if (p.addr === "" || isSelf(p.addr, self)) {
      continue;
    }

    const key = p.addr.toLowerCase();
    if (seen.has(key)) {
      continue;
    }

    seen.add(key);
    out.push(toDraftAddress(p));
  }

  return out;
}

/** replyReferences is the parent's References plus its Message-ID, newest 20. */
function replyReferences(m: DetailMessage): string[] {
  const all = [...(m.references ?? [])];
  if ((m.messageId ?? "") !== "") {
    all.push(m.messageId!);
  }

  // Dedupe keeping first-seen order, then trim to the newest 20.
  const seen = new Set<string>();
  const out: string[] = [];
  for (const id of all) {
    if (id === "" || seen.has(id)) {
      continue;
    }
    seen.add(id);
    out.push(id);
  }

  return out.slice(-20);
}

/** seedReply builds the reply / reply-all seed for one message (self is the user). */
export function seedReply(m: DetailMessage, self: SelfAddresses, all: boolean): ComposeSeed {
  const primary = primaryRecipient(m, self);

  return {
    mode: all ? "reply_all" : "reply",
    to: [toDraftAddress(primary)],
    cc: all ? replyCc(m, self, primary) : [],
    subject: replySubject(m.subject),
    inReplyTo: m.messageId ?? "",
    references: replyReferences(m),
  };
}

/** seedForward builds the forward seed for one message (no recipients). */
export function seedForward(m: DetailMessage): ComposeSeed {
  return {
    mode: "forward",
    subject: forwardSubject(m.subject),
    forwardedFrom: m.messageId ?? "",
  };
}
