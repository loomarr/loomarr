import type { Proposal } from "@loomarr/api/models/proposal";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { ReviewExplanation } from "./review-explanation";

// Only the fields the section reads.
const proposal = { intent: { description: "action" } } as Proposal;

describe("ReviewExplanation", () => {
  it("says it is updating while the assessment is pending", () => {
    renderUi(
      <ReviewExplanation
        proposal={proposal}
        status="draft"
        assessment={undefined}
        assessmentPending
        assessmentTimeZone={undefined}
      />,
    );
    expect(screen.getByText("Updating what's ready to play…")).toBeInTheDocument();
  });

  it("offers no troubleshooting when there is nothing to troubleshoot with", () => {
    renderUi(
      <ReviewExplanation
        proposal={proposal}
        status="draft"
        assessment={undefined}
        assessmentPending={false}
        assessmentTimeZone={undefined}
      />,
    );
    expect(screen.queryByText("Troubleshooting details")).not.toBeInTheDocument();
  });
});
