// Reply/forward seeding for the compose window (026, SPEC §12.2, §12.4). This
// mirrors internal/compose's Reply/Forward builders so the SPA opens a window
// with the same recipients, subject and threading headers the server would
// derive. It does not build the quote HTML (that is quote.ts, seeded from the
// fetched body); it decides who, what subject, and the threading ids.
import type { DetailMessage, DraftAddress, Participant } from "../app/api/types";
import type { ComposeSeed } from "./state";

/** meAddress is the signed-in user's own address, used to subtract them. */
function toDraftAddress(p: Participant): DraftAddress {
  return { name: p.name, addr: p.addr };
}

/** sameAddr compares two addresses case-insensitively (mail is case-insensitive). */
function sameAddr(a: string, b: string): boolean {
  return a.toLowerCase() === b.toLowerCase();
}

/** isMe reports whether p is the user's own address. */
function isMe(p: Participant, me: string): boolean {
  return p.addr !== "" && sameAddr(p.addr, me);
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
function primaryRecipient(m: DetailMessage, me: string): Participant {
  const replyTo = m.replyTo !== "" ? { name: "", addr: m.replyTo } : undefined;
  let primary = replyTo ?? m.from;

  if (isMe(primary, me)) {
    const first = [...m.to, ...m.cc].find((p) => p.addr !== "" && !isMe(p, me));
    if (first !== undefined) {
      primary = first;
    }
  }

  return primary;
}

/** replyCc is the original's To+Cc minus the user and the primary recipient. */
function replyCc(m: DetailMessage, me: string, primary: Participant): DraftAddress[] {
  const seen = new Set<string>([primary.addr.toLowerCase()]);
  const out: DraftAddress[] = [];

  for (const p of [...m.to, ...m.cc]) {
    if (p.addr === "" || isMe(p, me)) {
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

/** seedReply builds the reply / reply-all seed for one message (me is the user). */
export function seedReply(m: DetailMessage, me: string, all: boolean): ComposeSeed {
  const primary = primaryRecipient(m, me);

  return {
    mode: all ? "reply_all" : "reply",
    to: [toDraftAddress(primary)],
    cc: all ? replyCc(m, me, primary) : [],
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
