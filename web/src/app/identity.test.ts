import { describe, expect, it } from "vitest";
import type { SessionResponse } from "./api/types";
import { isSelf, labelsWithSelf, selfAddresses } from "./identity";
import { strings } from "./strings";

function address(local: string): string {
  return `${local}@example.test`;
}

function session(senderAddress: string): SessionResponse {
  return {
    user: { id: 42, username: address("me") },
    settings: {
      signature: "",
      senderName: "",
      senderAddress,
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
  };
}

describe("selfAddresses", () => {
  it("is the sign-in username alone when no sending address is set", () => {
    const self = selfAddresses(session(""));

    expect(isSelf(address("me"), self)).toBe(true);
    expect(isSelf(address("alias"), self)).toBe(false);
    expect(isSelf("", self)).toBe(false);
  });

  it("also holds the sending address, ignoring case", () => {
    const self = selfAddresses(session("Alias@Example.test"));

    expect(isSelf("ME@example.test", self)).toBe(true);
    expect(isSelf(address("alias"), self)).toBe(true);
    expect(isSelf(address("ann"), self)).toBe(false);
  });

  it("is empty without a session", () => {
    expect(selfAddresses(null).size).toBe(0);
  });
});

describe("labelsWithSelf", () => {
  it("shows both of the user's addresses as one \"me\"", () => {
    const participants = [
      { name: "Me", addr: address("me") },
      { name: "Ann", addr: address("ann") },
      { name: "Alias", addr: address("alias") },
    ];

    expect(labelsWithSelf(participants, selfAddresses(session(address("alias"))), (p) => p.name)).toEqual([
      strings.shell.me,
      "Ann",
    ]);
    expect(labelsWithSelf(participants, selfAddresses(session("")), (p) => p.name)).toEqual([
      strings.shell.me,
      "Ann",
      "Alias",
    ]);
  });
});
