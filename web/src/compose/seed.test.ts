import { describe, expect, it } from "vitest";
import type { DetailMessage } from "../app/api/types";
import { forwardSubject, replySubject, seedForward, seedReply } from "./seed";

// Reply/forward seeding (026, plan §3, SPEC §12.2): the SPA derives the same
// recipients, subject and threading headers internal/compose's Reply/Forward do.

function addr(local: string): string {
  return `${local}@${"example.test"}`;
}

const mine = new Set([addr("me")]);

function message(overrides: Partial<DetailMessage> = {}): DetailMessage {
  return {
    id: 1,
    from: { name: "Ann", addr: addr("ann") },
    to: [{ name: "Me", addr: addr("me") }],
    cc: [{ name: "Cy", addr: addr("cy") }],
    replyTo: "",
    messageId: "<m1@test>",
    inReplyTo: "",
    references: ["<m0@test>"],
    subject: "Hello",
    snippet: "s",
    date: "2024-03-04T14:14:00Z",
    folders: [],
    unread: false,
    starred: false,
    hasAttachment: false,
    parts: [],
    ...overrides,
  };
}

describe("replySubject / forwardSubject", () => {
  it("prefixes only when not already prefixed", () => {
    expect(replySubject("Hello")).toBe("Re: Hello");
    expect(replySubject("Re: Hello")).toBe("Re: Hello");
    expect(replySubject("Fwd: Hello")).toBe("Re: Fwd: Hello");
    expect(replySubject("")).toBe("Re:");
    expect(forwardSubject("Hello")).toBe("Fwd: Hello");
    expect(forwardSubject("Fwd: Hello")).toBe("Fwd: Hello");
    expect(forwardSubject("[tag] Re: X")).toBe("Fwd: [tag] Re: X");
  });
});

describe("seedReply", () => {
  it("replies to the sender with Re: and threading headers", () => {
    const seed = seedReply(message(), mine, false);

    expect(seed.mode).toBe("reply");
    expect(seed.to).toEqual([{ name: "Ann", addr: addr("ann") }]);
    expect(seed.cc).toEqual([]);
    expect(seed.subject).toBe("Re: Hello");
    expect(seed.inReplyTo).toBe("<m1@test>");
    expect(seed.references).toEqual(["<m0@test>", "<m1@test>"]);
  });

  it("prefers Reply-To over From", () => {
    const seed = seedReply(message({ replyTo: addr("list") }), mine, false);
    expect(seed.to).toEqual([{ name: "", addr: addr("list") }]);
  });

  it("reply-all fills Cc with To+Cc minus the user and the primary", () => {
    const seed = seedReply(message(), mine, true);

    expect(seed.mode).toBe("reply_all");
    expect(seed.to).toEqual([{ name: "Ann", addr: addr("ann") }]);
    // Me is subtracted; Cy remains.
    expect(seed.cc).toEqual([{ name: "Cy", addr: addr("cy") }]);
  });

  it("replies to the sender when their Reply-To names the user", () => {
    const seed = seedReply(message({ replyTo: addr("me") }), mine, true);

    expect(seed.to).toEqual([{ name: "Ann", addr: addr("ann") }]);
    expect(seed.cc).toEqual([{ name: "Cy", addr: addr("cy") }]);
  });

  it("redirects a reply to the user's own message off the user", () => {
    const seed = seedReply(
      message({ from: { name: "Me", addr: addr("me") }, to: [{ name: "Ann", addr: addr("ann") }] }),
      mine,
      false,
    );
    expect(seed.to).toEqual([{ name: "Ann", addr: addr("ann") }]);
  });
});

describe("seedForward", () => {
  it("sets Fwd:, no recipients, and the forwarded Message-ID", () => {
    const seed = seedForward(message());

    expect(seed.mode).toBe("forward");
    expect(seed.to).toBeUndefined();
    expect(seed.subject).toBe("Fwd: Hello");
    expect(seed.forwardedFrom).toBe("<m1@test>");
  });

  it("reply-all excludes the sending address as well as the sign-in username", () => {
    const original = message({
      to: [
        { name: "Me", addr: addr("me") },
        { name: "Alias", addr: "Alias@Example.test" },
        { name: "Di", addr: addr("di") },
      ],
    });

    const seed = seedReply(original, new Set([addr("me"), addr("alias")]), true);

    expect(seed.to).toEqual([{ name: "Ann", addr: addr("ann") }]);
    expect(seed.cc).toEqual([
      { name: "Di", addr: addr("di") },
      { name: "Cy", addr: addr("cy") },
    ]);
  });

  it("replies to the original recipients of a message sent from the sending address", () => {
    const original = message({
      from: { name: "Me", addr: addr("alias") },
      to: [
        { name: "Me", addr: addr("me") },
        { name: "Ann", addr: addr("ann") },
      ],
    });

    const seed = seedReply(original, new Set([addr("me"), addr("alias")]), true);

    expect(seed.to).toEqual([{ name: "Ann", addr: addr("ann") }]);
    expect(seed.cc).toEqual([{ name: "Cy", addr: addr("cy") }]);
  });
});
