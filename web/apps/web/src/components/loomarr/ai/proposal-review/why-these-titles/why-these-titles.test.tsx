import type { Proposal } from "@loomarr/api/models/proposal";
import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { WhyTheseTitles } from "./why-these-titles";

// Only the fields the section reads; an unscored draft is one that has no scores at all.
const proposal = { intent: { description: "action" } } as Proposal;

describe("WhyTheseTitles", () => {
  it("says there is nothing to check for a hand-picked channel", () => {
    renderUi(<WhyTheseTitles proposal={{ ...proposal, manual: true }} status="draft" />);
    expect(screen.getByText(/You picked every title/)).toBeInTheDocument();
  });

  it("says an edited list needs the reader's own check", () => {
    renderUi(<WhyTheseTitles proposal={proposal} status="partially-edited" />);
    expect(screen.getByText(/You changed the title list/)).toBeInTheDocument();
  });

  it("says an unscored draft could not be checked", () => {
    renderUi(<WhyTheseTitles proposal={proposal} status="draft" />);
    expect(screen.getByText(/couldn't check this saved draft/)).toBeInTheDocument();
  });
});
