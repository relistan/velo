// Avatar helpers are pure presentation: initials only, with a stable tone per
// sender. The tone never depends on render order, so a row keeps its colour
// after sorting, paging or a reload (SPEC.md §15.3, P4: no remote avatar loads).

export type AvatarTone = 1 | 2 | 3 | 4 | 5;

export interface AvatarIdentity {
  readonly initials: string;
  readonly tone: AvatarTone;
}

const toneCount = 5;

/** toneForIndex maps a remainder to a concrete tone without unchecked indexing. */
function toneForIndex(index: number): AvatarTone {
  switch (index) {
    case 1:
      return 2;
    case 2:
      return 3;
    case 3:
      return 4;
    case 4:
      return 5;
    default:
      return 1;
  }
}

/**
 * avatarTone hashes a sender address (case-insensitively) into one of the five
 * stable tone pairs. An empty string still lands on a tone, never undefined.
 */
export function avatarTone(seed: string): AvatarTone {
  let hash = 0;
  for (const char of seed.trim().toLowerCase()) {
    const codePoint = char.codePointAt(0);
    if (codePoint === undefined) {
      continue;
    }

    hash = (hash * 31 + codePoint) >>> 0;
  }

  return toneForIndex(hash % toneCount);
}

/**
 * avatarInitials takes the first letter of the first and last words of a
 * display name, or the first letter of the local part when no name is present.
 */
export function avatarInitials(name: string, addr = ""): string {
  const displayName = name.trim();
  if (displayName !== "") {
    const words = displayName.split(/\s+/).filter((word) => word !== "");
    const first = words[0] ?? "";
    const last = words[words.length - 1] ?? first;
    if (words.length > 1 && first !== "" && last !== "") {
      return `${first.charAt(0)}${last.charAt(0)}`.toUpperCase();
    }

    return first !== "" ? first.charAt(0).toUpperCase() : "?";
  }

  const local = addr.trim().split("@")[0] ?? "";
  return local !== "" ? local.charAt(0).toUpperCase() : "?";
}

/**
 * avatarFor derives both the initials and the tone from a sender's name and
 * address. The address is the stable identity when present.
 */
export function avatarFor(name: string, addr = ""): AvatarIdentity {
  const address = addr.trim();
  return { initials: avatarInitials(name, addr), tone: avatarTone(address !== "" ? address : name) };
}
