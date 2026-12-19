import { describe, expect, it } from "vitest";
import { avatarFor, avatarInitials, avatarTone } from "./avatar";

describe("avatar helpers", () => {
  it("derives initials from the first and last display-name words", () => {
    expect(avatarInitials("Ann Lee")).toBe("AL");
    expect(avatarInitials("Mary-Jane Watson")).toBe("MW");
    expect(avatarInitials("Ann Marie Lee")).toBe("AL");
    expect(avatarInitials("GitHub")).toBe("G");
    expect(avatarInitials("")).toBe("?");
  });

  it("falls back to the first address local-part character when no name is present", () => {
    expect(avatarInitials("", "ann.lee@example.test")).toBe("A");
    expect(avatarInitials("   ", "github@example.test")).toBe("G");
    expect(avatarInitials("", "")).toBe("?");
  });

  it("pins a sender to one of the five tones regardless of case or padding", () => {
    const first = avatarTone("Ann Lee <Ann@Example.Test>");
    expect(first).toBeGreaterThanOrEqual(1);
    expect(first).toBeLessThanOrEqual(5);
    expect(avatarTone("  ann lee <ANN@example.test> ")).toBe(first);
  });

  it("returns initials and a matching tone from the sender address", () => {
    expect(avatarFor("Priya Shah", "priya@example.test")).toEqual({
      initials: "PS",
      tone: avatarTone("priya@example.test"),
    });
  });

  it("handles empty input without throwing", () => {
    expect(avatarFor("", "")).toEqual({ initials: "?", tone: avatarTone("") });
  });
});
