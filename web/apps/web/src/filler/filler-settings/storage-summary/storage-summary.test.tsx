import type { FillerStorageStatusDTO } from "@loomarr/api/models/fillerStorageStatusDTO";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { StorageSummary } from "./storage-summary";

const GIB = 1024 ** 3;

const storage = (over: Partial<FillerStorageStatusDTO> = {}): FillerStorageStatusDTO => ({
  automatic: true,
  state: "healthy",
  totalBytes: 500 * GIB,
  freeBytes: 200 * GIB,
  managedBytes: 2 * GIB,
  reservedBytes: 0,
  filesystemReservedBytes: 0,
  softBudgetBytes: 20 * GIB,
  hardReserveBytes: 10 * GIB,
  availableBytes: 18 * GIB,
  ...over,
});

describe("StorageSummary", () => {
  it("says the drive is being checked until its reading arrives", () => {
    renderUi(<StorageSummary />);
    expect(screen.getByText("Checking this drive…")).toBeVisible();
    expect(screen.queryByRole("status")).not.toBeInTheDocument();
  });

  it("states the allowance, what is used and what stays free", () => {
    renderUi(<StorageSummary storage={storage({ automatic: false, softBudgetBytes: 50 * GIB })} />);
    const summary = screen.getByRole("status");
    expect(summary).toHaveTextContent("Custom 50.0 GB allowance");
    expect(summary).toHaveTextContent("2.0 GB used · 18.0 GB available to Loomarr.");
    expect(summary).toHaveTextContent("keeps at least 10.0 GB free for this device");
  });

  // Only the library's own limit is answered by raising the allowance; the other pauses are about the
  // drive or one download, where a larger allowance changes nothing.
  it.each([
    ["library_limit", /library reached its allowance/, true],
    ["host_reserve", /drive is running low/, false],
    ["capacity_unavailable", /cannot safely check this folder's available space/, false],
    ["estimate_unknown", /could not be sized safely/, false],
  ] as const)("explains a %s pause", (pausedBy, message, raisable) => {
    renderUi(<StorageSummary storage={storage({ state: "paused", pausedBy })} />);
    expect(screen.getByRole("status")).toHaveTextContent(message);
    expect(screen.queryAllByRole("button", { name: "Raise allowance" })).toHaveLength(raisable ? 1 : 0);
  });
});
