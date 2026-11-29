import type { CoverageDTO } from "@loomarr/api/models/coverageDTO";
import { describe, expect, it } from "vitest";
import { poolSummary } from "./pool-summary";

const coverage = (total: number, country: string) =>
  ({ total, geography: { country, place: "" } }) as CoverageDTO;

describe("poolSummary", () => {
  it("says nothing before coverage loads", () => {
    expect(poolSummary(undefined, "Denver")).toBeUndefined();
  });

  it("counts the fit alone when there is no location boundary", () => {
    expect(poolSummary(coverage(1, ""), undefined)).toBe("1 fits this channel");
    expect(poolSummary(coverage(4, ""), undefined)).toBe("4 fit this channel");
  });

  it("names the place, falling back to the country code", () => {
    expect(poolSummary(coverage(4, "US"), "Denver, CO")).toBe(
      "Denver, CO commercials only · 4 fit this channel",
    );
    expect(poolSummary(coverage(4, "US"), undefined)).toBe("US commercials only · 4 fit this channel");
  });
});
