import { describe, expect, it } from "vitest";
import { durationRaw, durationSeconds } from "./duration-values";

describe("duration values", () => {
  it("reads a Go duration string as seconds, and anything unreadable as zero", () => {
    expect(durationSeconds("1h30m")).toBe(5400);
    expect(durationSeconds("500ms")).toBe(0.5);
    expect(durationSeconds("soon")).toBe(0);
  });

  it("writes seconds to millisecond precision", () => {
    expect(durationRaw(90)).toBe("90s");
    expect(durationRaw(1.23456)).toBe("1.235s");
  });
});
