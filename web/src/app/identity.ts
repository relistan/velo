// Which addresses are the signed-in user's own, shared by reply seeding and
// the "me" labels (SPEC §5.6, §15.3).
import type { Participant, SessionResponse } from "./api/types";
import { strings } from "./strings";

/** SelfAddresses is the user's own addresses, lowercased. */
export type SelfAddresses = ReadonlySet<string>;

/** selfAddresses is the sign-in username plus the sending address, when set. */
export function selfAddresses(session: SessionResponse | null): SelfAddresses {
  const own = [session?.user.username ?? "", session?.settings.senderAddress ?? ""];

  return new Set(own.filter((a) => a !== "").map((a) => a.toLowerCase()));
}

/** isSelf reports whether addr is one of the user's own addresses. */
export function isSelf(addr: string, self: SelfAddresses): boolean {
  return self.has(addr.toLowerCase());
}

/** labelsWithSelf labels participants, showing the user as a single "me". */
export function labelsWithSelf(
  participants: readonly Participant[],
  self: SelfAddresses,
  labelFor: (p: Participant) => string,
): string[] {
  let seenSelf = false;

  return participants.flatMap((p) => {
    if (!isSelf(p.addr, self)) {
      return [labelFor(p)];
    }

    if (seenSelf) {
      return [];
    }

    seenSelf = true;

    return [strings.shell.me];
  });
}
