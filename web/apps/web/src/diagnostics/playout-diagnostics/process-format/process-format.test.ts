import { describe, expect, it } from "vitest";
import { formatTime, tone } from "./process-format";

describe("process format", () => {
  it("shows a dash for a time that is not recorded", () => {
    expect(formatTime()).toBe("—");
    expect(formatTime(0)).toBe("—");
    expect(formatTime(1_780_000_000_000)).toMatch(/2026/);
  });

  it("maps each run status to a dot tone", () => {
    expect(tone("failed")).toBe("error");
    expect(tone("running")).toBe("warn");
    expect(tone("succeeded")).toBe("ok");
    expect(tone("cancelled")).toBe("off");
    expect(tone("interrupted")).toBe("off");
  });
});
