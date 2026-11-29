import { renderUi } from "@loomarr/test-support";
import { screen } from "@testing-library/react";
import { describe, expect, it } from "vitest";
import { CoverageCard } from "./coverage-card";

describe("CoverageCard", () => {
  it("says it is checking while coverage loads", () => {
    renderUi(<CoverageCard coverage={undefined} placeLabel={undefined} isLoading hasError={false} />);
    expect(screen.getByText("Checking saved coverage…")).toBeInTheDocument();
  });

  it("says the settings are unchanged when the check fails", () => {
    renderUi(<CoverageCard coverage={undefined} placeLabel={undefined} isLoading={false} hasError />);
    expect(screen.getByText(/Your existing channel settings are unchanged/)).toBeInTheDocument();
  });

  it("explains an install with no filler configured", () => {
    renderUi(<CoverageCard coverage={undefined} placeLabel={undefined} isLoading={false} hasError={false} />);
    expect(screen.getByText(/Coverage becomes available/)).toBeInTheDocument();
  });
});
