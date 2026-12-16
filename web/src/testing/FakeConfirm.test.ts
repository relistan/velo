import { describe, expect, it } from "vitest";
import { FakeConfirm } from "./FakeConfirm";

// FakeConfirm is production-grade test infrastructure (TESTING §5.2, 031 review
// B1): it records every prompt and answers with the scripted value, so a test
// relying on it can trust both branches of a destructive action.

describe("FakeConfirm", () => {
  it("answers with the scripted value and records each prompt", () => {
    const confirm = new FakeConfirm(false);

    expect(confirm.fn("Delete everything?")).toBe(false);
    expect(confirm.count()).toBe(1);
    expect(confirm.messages()).toEqual(["Delete everything?"]);
  });

  it("changes its answer when setAnswer is called", () => {
    const confirm = new FakeConfirm(true);
    expect(confirm.fn("Sure?")).toBe(true);

    confirm.setAnswer(false);
    expect(confirm.fn("Sure?")).toBe(false);
    expect(confirm.count()).toBe(2);
  });
});
