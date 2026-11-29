import { describe, expect, it } from "vitest";
import { availabilitySummary, catalogDecision, requestDetails } from "./review-copy";

describe("review copy", () => {
  it("summarises what is ready and what will be added", () => {
    expect(availabilitySummary(0, 0, 0)).toBe("No titles selected");
    expect(availabilitySummary(1, 1, 0)).toBe("1 title · all in your library");
    expect(availabilitySummary(2, 0, 2)).toBe("2 titles · 2 will be added");
    expect(availabilitySummary(3, 1, 2)).toBe("3 titles · 1 in your library · 2 will be added");
  });

  it("explains a candidate's fate, falling back for unknown reasons", () => {
    expect(catalogDecision("selected", "")).toBe("Included in the original suggestions");
    expect(catalogDecision("alternate", "")).toBe("Kept as a backup");
    expect(catalogDecision("dropped", "never")).toBe("Excluded by your preferences");
    expect(catalogDecision("dropped", "new_reason")).toBe("Not included in the suggestions");
  });

  it("lists only the request fields that were set", () => {
    expect(requestDetails({ description: "x" })).toEqual([]);
    expect(requestDetails({ description: "x", era: "1990s", mustExclude: ["a", "b"] })).toEqual([
      ["Era", "1990s"],
      ["Must exclude", "a, b"],
    ]);
  });
});
