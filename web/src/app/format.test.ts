import { describe, expect, it } from "vitest";
import { formatCount, formatListDate } from "./format";

// Date/number formatting takes the clock, locale and time zone explicitly
// (014, TESTING §3.1/§5.1), so these tests pass en-US/UTC and never depend on the
// machine's TZ or language.
const now = new Date("2024-03-04T15:30:00Z");
const inputs = { now, locale: "en-US", timeZone: "UTC" };

describe("formatListDate", () => {
  it("shows the time for a message today", () => {
    expect(formatListDate("2024-03-04T14:14:00Z", inputs)).toBe("2:14 PM");
  });

  it("shows month and day for a message this year", () => {
    expect(formatListDate("2024-03-01T09:00:00Z", inputs)).toBe("Mar 1");
  });

  it("shows a numeric date for a message before this year", () => {
    expect(formatListDate("2022-03-04T09:00:00Z", inputs)).toBe("3/4/22");
  });

  it("renders an invalid date as empty", () => {
    expect(formatListDate("not a date", inputs)).toBe("");
  });

  it("respects the injected time zone", () => {
    // The message and "now" fall on different UTC days but the same Tokyo day,
    // so with the Tokyo zone it renders as a time (today) rather than a date.
    const justAfterMidnightUTC = new Date("2024-03-04T00:15:00Z");
    const latePreviousDayUTC = "2024-03-03T23:30:00Z";

    expect(
      formatListDate(latePreviousDayUTC, { now: justAfterMidnightUTC, locale: "en-US", timeZone: "UTC" }),
    ).toBe("Mar 3");
    expect(
      formatListDate(latePreviousDayUTC, {
        now: justAfterMidnightUTC,
        locale: "en-US",
        timeZone: "Asia/Tokyo",
      }),
    ).toBe("8:30 AM");
  });
});

describe("formatCount", () => {
  it("groups thousands in the given locale", () => {
    expect(formatCount(2345, "en-US")).toBe("2,345");
    expect(formatCount(0, "en-US")).toBe("0");
  });
});
