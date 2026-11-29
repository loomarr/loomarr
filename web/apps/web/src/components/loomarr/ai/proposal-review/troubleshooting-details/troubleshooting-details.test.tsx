import type { Proposal } from "@loomarr/api/models/proposal";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { TroubleshootingDetails } from "./troubleshooting-details";

describe("TroubleshootingDetails", () => {
  it("lists each considered title with what happened to it", () => {
    renderUi(
      <TroubleshootingDetails
        proposal={
          {
            intent: { description: "action" },
            trace: {
              version: 1,
              surfacedTotal: 1,
              recordedTotal: 1,
              truncated: false,
              candidates: [
                {
                  key: "movie:tmdb:90000001",
                  name: "Lemon Tree Heist",
                  ownership: "library",
                  constraints: { request: true, era: true },
                  disposition: "alternate",
                  reason: "alternate",
                },
              ],
            },
          } as unknown as Proposal
        }
        assessment={undefined}
        assessmentPending={false}
        assessmentTimeZone={undefined}
      />,
    );
    expect(screen.getByText("Troubleshooting details")).toBeInTheDocument();
    expect(screen.getByText("Lemon Tree Heist")).toBeInTheDocument();
    expect(screen.getByText("Kept as a backup")).toBeInTheDocument();
  });
});
